package queue

import (
	"fmt"
	"math/rand"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Veridian — gate de throttle par classe de provider destinataire, appelé par
// worker.go:processEntry AVANT MarkAsProcessing (même position que le check
// circuit breaker, pour ne pas consommer d'attempt sur un simple skip).
//
// Design skip-and-reschedule (et non Wait bloquant) :
//   - une classe saturée (ex. gmail à 0.5/min) ne bloque pas le worker — les
//     entrées des autres classes du batch continuent de partir (pas de
//     head-of-line blocking sur un batch mixte) ;
//   - l'entrée skippée est re-planifiée via SetNextRetry SANS incrémenter les
//     attempts (pattern circuit breaker existant) ;
//   - le throttle émetteur existant (IntegrationRateLimiter, Wait bloquant)
//     reste appliqué par-dessus, inchangé — les deux étages composent.
//
// Résolution de la config (du plus spécifique au plus général) :
//  1. débits du broadcast (copiés dans le payload à l'enqueue depuis
//     broadcast.metadata["veridian_provider_class_rates"]) ;
//  2. débits de l'INFRA d'envoi (intégration EmailProvider, R2) — une IP en
//     warm-up porte ses propres débits, indépendants du workspace ;
//  3. défauts du workspace (settings, lus en live — pas de staleness) ;
//  4. rien → no-op strict, comportement upstream inchangé.
//
// Résolution de la classe : tag contact posé en amont (payload, option B du
// contrat provider_class), sinon classification locale par suffixe de domaine
// (option A, fonction pure, zéro I/O).

// veridianMaxProviderClassRetryDelay borne le report d'une entrée throttlée.
// Pour les cadences très lentes (warm-up 7/jour → un token toutes les ~3h25),
// re-checker périodiquement permet de prendre en compte un changement de
// config sans attendre le prochain token théorique.
const veridianMaxProviderClassRetryDelay = 5 * time.Minute

// veridianResolveProviderClassRates fusionne la config des trois niveaux de la
// cascade (du plus spécifique au plus général) : payload broadcast → infra
// (EmailProvider) → workspace. Le premier niveau non vide gagne (pas de merge
// par classe entre niveaux : un override infra REMPLACE le workspace, comme un
// override broadcast remplace l'infra). provider peut être nil (cas legacy /
// intégration sans config Veridian) → on saute simplement ce niveau.
func veridianResolveProviderClassRates(workspace *domain.Workspace, provider *domain.EmailProvider, entry *domain.EmailQueueEntry) map[string]float64 {
	return veridianPolicyMergeRates(workspace, veridianResolveProviderClassRatesRaw(workspace, provider, entry)) // L3
}

func veridianResolveProviderClassRatesRaw(workspace *domain.Workspace, provider *domain.EmailProvider, entry *domain.EmailQueueEntry) map[string]float64 {
	if rates := entry.Payload.VeridianProviderClassRates; len(rates) > 0 {
		return rates
	}
	if provider != nil && len(provider.VeridianProviderClassRates) > 0 {
		return provider.VeridianProviderClassRates
	}
	if workspace != nil && len(workspace.Settings.VeridianProviderClassRates) > 0 {
		return workspace.Settings.VeridianProviderClassRates
	}
	return nil
}

// veridianProviderClassGate décide si l'entrée doit être reportée pour cause
// de throttle par classe destinataire. Retourne (délai, true) si l'entrée doit
// être re-planifiée, (0, false) si elle peut partir maintenant (un token a
// alors été consommé) ou si aucun throttle classe ne s'applique. provider est
// l'infra d'envoi (intégration EmailProvider) déjà en main du worker au call-site.
func (w *EmailQueueWorker) veridianProviderClassGate(workspace *domain.Workspace, provider *domain.EmailProvider, entry *domain.EmailQueueEntry) (time.Duration, bool) {
	v := w.veridianProviderClassGateVerdict(workspace, provider, entry, true)
	return v.Delay, v.Blocked()
}

// veridianProviderClassGateVerdict est la variante structurée de la porte (fiche 62).
// consume=true : comportement historique, un jeton est consommé quand l'entrée passe.
// consume=false (« peek ») : même verdict SANS consommer de jeton ni amorcer le
// limiter ; sert à expliquer le débit d'une entrée qu'une autre porte bloque déjà
// (consommer un jeton pour un envoi qui n'aura pas lieu priverait une autre entrée).
func (w *EmailQueueWorker) veridianProviderClassGateVerdict(workspace *domain.Workspace, provider *domain.EmailProvider, entry *domain.EmailQueueEntry, consume bool) veridianGateVerdict {
	rates := veridianResolveProviderClassRates(workspace, provider, entry)
	// 19/10 : une table vide n'est plus un no-op, la classe reçoit son débit par
	// défaut serveur (veridianRateForClass), sauf dans le TestMain historique.
	if len(rates) == 0 && !veridianClassDefaultsEnabled {
		return veridianPassVerdict(domain.VeridianGateClassRate, nil, nil, "", "no class rate configured")
	}

	// Classe du destinataire : tag amont (payload) sinon classification par MX
	// RÉEL (suffixe connu = sans lookup ; inconnu = MX caché best-effort).
	class := w.veridianClassifyRecipient(entry)

	// Fusible de réputation proportionné (07/10) : le débit de ce couple (domaine
	// émetteur, classe) est divisé par le facteur de ralentissement (1, 2 ou 4).
	// Lot 2 : calcul partagé avec EffectivePlan (veridianEffectiveClassRate).
	ratePerMinute := veridianEffectiveClassRate(rates, class, w.veridianSlowdownFactor(workspace, entry, class))
	if ratePerMinute <= 0 {
		// Classe sans débit configuré = non throttlée (seul l'étage émetteur
		// s'applique). Permet de ne contraindre que gmail/microsoft et de
		// laisser filer le corporate.
		return veridianPassVerdict(domain.VeridianGateClassRate, nil, nil, "", "class="+class+" not throttled")
	}

	// Veridian fork (correctif 2026-10-05) — AMORÇAGE DURABLE : ce limiter est
	// en mémoire pure et perd son état à chaque redémarrage du worker. Sans
	// amorçage, le premier appel pour une clé {intégration, classe} après un
	// redémarrage reçoit TOUJOURS le jeton de burst, même si un envoi pour
	// cette même clé a eu lieu, durablement, il y a quelques secondes — un
	// redémarrage proche de l'ouverture de la fenêtre d'envoi (8h) peut ainsi
	// regranter un jeton gratuit par classe à chaque restart, multipliant le
	// débit observé dans l'heure qui suit (incident robertbrunon 05/10 : 181
	// envois entre 8h et 9h pour un débit nominal combiné d'environ 54/h).
	// recentlySent interroge la source de vérité DÉJÀ utilisée par le cap
	// journalier (message_history) pour cette même clé — aucune nouvelle
	// requête, aucun nouveau champ. Cf. AllowSeeded.
	senderDomain := veridianEmailDomain(entry.Payload.FromAddress)
	recentlySent := func() bool {
		if senderDomain == "" || w.messageHistoryRepo == nil {
			return false
		}
		workspaceID := ""
		if workspace != nil {
			workspaceID = workspace.ID
		}
		interval := time.Duration(60.0 / ratePerMinute * float64(time.Second))
		since := time.Now().Add(-interval)
		count, err := w.messageHistoryRepo.CountSentSinceForClassAndSenderDomain(w.ctx, workspaceID, class, senderDomain, since)
		return err == nil && count > 0
	}
	// 02/12/2026 : l'instant d'envoi d'une classe était le rafraîchissement exact du jeton (1 envoi / 37,0 min pour
	// security_gateway, 0,027/min) : la dispersion ne touchait que les re-contrôles. Désormais, après chaque envoi
	// de la classe, le suivant ne part pas avant intervalle × facteur (facteur tiré dans ±pct). Le seau se remplit à
	// (1 - pct) × intervalle : c'est la retenue qui gouverne, le seau ne bloque plus jamais avant elle.
	pct := veridianResolveJitterPct(workspace, provider, entry)
	bucketRate := ratePerMinute
	if pct > 0 {
		bucketRate = ratePerMinute / (1 - pct)
	}
	key := providerClassKey(entry.IntegrationID, class)
	now := time.Now()
	if left, held := w.providerClassLimiter.HoldRemaining(key, now); held && pct > 0 {
		if left > veridianMaxProviderClassRetryDelay {
			left = veridianMaxProviderClassRetryDelay
		}
		if left < time.Second {
			left = time.Second
		}
		return veridianGateVerdict{
			Gate: domain.VeridianGateClassRate, Verdict: domain.VeridianVerdictBlock,
			Value: "dispersion", Limit: fmt.Sprintf("%.3g/min", ratePerMinute),
			Detail: "class=" + class + " (instant d'envoi dispersé)", Delay: left, Reason: domain.VeridianReasonClassRate,
		}
	}
	var allowed bool
	if consume {
		allowed = w.providerClassLimiter.AllowSeeded(entry.IntegrationID, class, bucketRate, recentlySent)
	} else {
		allowed = w.providerClassLimiter.PeekSeeded(entry.IntegrationID, class, bucketRate, recentlySent)
	}
	if allowed {
		if consume && pct > 0 {
			interval := time.Duration(60.0 / ratePerMinute * float64(time.Second))
			w.providerClassLimiter.SetHold(key, now.Add(time.Duration(float64(interval)*veridianJitterFactorFor(pct, rand.Float64))))
		}
		return veridianPassVerdict(domain.VeridianGateClassRate, "1 jeton", fmt.Sprintf("%.3g/min", ratePerMinute), "", "class="+class)
	}

	// Pas de token : estimer l'arrivée du prochain (60/rate secondes).
	delay := time.Duration(60.0 / ratePerMinute * float64(time.Second))

	// Veridian — JITTER TEMPOREL : disperser ce délai autour de sa valeur
	// nominale (±jitter_pct) AVANT le clamp, pour casser le rythme métronomique
	// (tell de machine cold). Le débit moyen reste piloté par le token-bucket
	// ci-dessus (Allow()), le jitter ne disperse que les re-checks. Le gate
	// applique LUI-MÊME le jitter (le worker n'en sait rien, diff worker.go = 0).
	// No-op strict si jitter résolu à 0. Cf. veridian_jitter.go.
	delay = veridianJitterDelay(workspace, provider, entry, delay)
	if delay > veridianMaxProviderClassRetryDelay {
		delay = veridianMaxProviderClassRetryDelay
	}
	if delay < time.Second {
		delay = time.Second
	}

	w.logger.WithFields(map[string]interface{}{
		"entry_id":       entry.ID,
		"integration_id": entry.IntegrationID,
		"provider_class": class,
		"rate_per_min":   ratePerMinute,
		"retry_in":       delay.String(),
	}).Debug("Provider class throttled (jittered), rescheduling without attempt increment")

	return veridianGateVerdict{
		Gate: domain.VeridianGateClassRate, Verdict: domain.VeridianVerdictBlock,
		Value: "0 jeton", Limit: fmt.Sprintf("%.3g/min", ratePerMinute),
		Detail: "class=" + class, Delay: delay, Reason: domain.VeridianReasonClassRate,
	}
}

// GetProviderClassStats expose les stats des limiters par classe
// (clé "integrationID|classe") à côté de GetStats (limiters émetteurs).
func (w *EmailQueueWorker) GetProviderClassStats() map[string]RateLimiterStats {
	return w.providerClassLimiter.GetStats()
}

// SetVeridianMXClassifier remplace le classifier MX du worker (DI pour les
// tests : injection d'un faux resolver sans DNS réel). En prod, le constructeur
// installe le classifier réseau par défaut — ne PAS appeler ce setter.
func (w *EmailQueueWorker) SetVeridianMXClassifier(c *domain.VeridianMXClassifier) {
	if c != nil {
		w.providerMXClassifier = c
	}
}

// veridianClassifyRecipient résout la classe de provider destinataire pour une
// entrée de queue, dans l'ordre de précédence du contrat cold :
//  1. tag posé en amont sur le payload (option B, custom_string_5 → résolu à
//     l'enqueue) : prime, ZÉRO I/O ;
//  2. classification par MX RÉEL (Lot 4) : suffixe connu → classe directe sans
//     lookup ; suffixe inconnu → MX caché (best-effort, timeout court, fallback
//     corporate_selfhost). Si le classifier MX est absent (worker construit hors
//     constructeur normal), on retombe sur la classification pure par suffixe
//     (domain.ClassifyProviderClass) — comportement pré-Lot-4, jamais de panic.
//
// Utilisé par les DEUX gates (throttle minute + cap journalier) pour une
// classification unique et cohérente du destinataire.
//
// Classe historique freemail_fr (22/10, fiche 69) : un tag posé par ODH avant la
// scission des FAI, ou une entrée de file figée à l'enqueue, porte encore
// freemail_fr. Elle est ré-éclatée ici (suffixe, puis MX en cache), jamais
// relâchée : si rien ne la rattache à un FAI, elle reste freemail_fr, bridée.
func (w *EmailQueueWorker) veridianClassifyRecipient(entry *domain.EmailQueueEntry) string {
	if class := entry.Payload.VeridianProviderClass; domain.IsValidProviderClass(class) {
		if class == domain.ProviderClassFreemailFR {
			return w.veridianRefineLegacyFreemail(entry)
		}
		return class
	}
	if w.providerMXClassifier != nil {
		return w.providerMXClassifier.ClassifyEmail(w.ctx, entry.ContactEmail)
	}
	// Repli suffixe seul : les domaines custom (Google Workspace, M365, OVH...) tombent
	// en « corporate » et échappent à leur vraie classe. Le constructeur de prod installe
	// toujours un classifieur MX ; ce chemin n'existe que si on l'a retiré. On le rend
	// VISIBLE (log d'erreur une fois, puis compteur) au lieu de dégrader en silence.
	w.mxFallbackCount.Add(1)
	w.mxFallbackWarnOnce.Do(func() {
		w.logger.Error("Veridian: no MX classifier on the worker, falling back to suffix-only recipient classification (custom domains hosted on Google/M365/OVH are misclassified)")
	})
	return domain.ClassifyProviderClass(entry.ContactEmail)
}

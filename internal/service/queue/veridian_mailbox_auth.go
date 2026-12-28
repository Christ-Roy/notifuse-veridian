package queue

import (
	"regexp"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/emailerror"
)

// Échec d'envoi qui vient de NOTRE côté (28/12/2026, fiche 123) : il n'use jamais l'essai d'une personne. Avant, tout échec
// comptait ; trois essais tiennent en quelques minutes, puis la personne sortait de sa séquence. Sur 90 jours : 693 personnes
// perdues sur un mot de passe refusé, 25 sur un nom de serveur introuvable.
//
//   - Mot de passe refusé (535) : la BOÎTE est RETENUE une heure. Elle se comporte comme un disjoncteur ouvert, pas comme une
//     pause d'opérateur : une relance attend SON expéditeur d'origine, un premier contact prend une autre boîte de la rotation.
//     Au bout d'une heure, un seul mail retente. Un réglage enregistré (nouveau mot de passe) la libère tout de suite.
//   - Serveur introuvable, connexion refusée ou expirée, TLS, accueil, expéditeur refusé : le mail se représente une minute après ;
//     le disjoncteur d'origine (5 échecs de suite) espace les tentatives.
//   - À partir du destinataire (RCPT TO, contenu) : le serveur parle de la personne ou du mail, l'essai compte, comme avant.
//
// La retenue vit en mémoire, chez le chef seul : après un redémarrage, un mail retente et retrouve le refus, sans perdre d'essai.
// Alerte : les lignes de journal ci-dessous et la tâche all-cron notifuse/boites-refusees (raison persistée sur la file).

const (
	veridianMailboxAuthHold = time.Hour
	// Le mail se représente vite : le choix de la boîte décide alors s'il en prend une autre ou s'il attend la sienne.
	veridianOurFailureRecheck = time.Minute
)

// Réponses 5xx d'AUTH (RFC 4954 : 530, 534, 535, 538 ; 535 est la seule vue ici) telles que smtp_service.go les rend, et le
// refus XOAUTH2 décodé. Un 454 (panne passagère du serveur) n'est pas un refus de la boîte.
var veridianAuthRefusalRe = regexp.MustCompile(`(?i)authentication failed with code: 53[0458]\b|XOAUTH2 authentication failed: |invalid_grant`)

// veridianIsMailboxAuthRefusal : le serveur a refusé l'identité de la boîte, avant tout destinataire.
func veridianIsMailboxAuthRefusal(err error, kind domain.EmailProviderKind) bool {
	return err != nil && kind == domain.EmailProviderKindSMTP && emailerror.IsBeforeAcceptance(err) &&
		veridianAuthRefusalRe.MatchString(err.Error())
}

// Les seules réponses d'avant acceptation qui portent sur le destinataire ou le message. « RCPT TO failed » et « DATA command
// failed » (coupure en plein échange) comptent aussi : une coupure provoquée par UN destinataire ne doit pas se rejouer sans fin.
var veridianRecipientPhaseRe = regexp.MustCompile(`RCPT TO (rejected|failed) |DATA (rejected|command failed)|message rejected with code`)

// veridianIsOurTransportFailure : l'échange a échoué avant que le serveur parle du destinataire.
func veridianIsOurTransportFailure(err error, kind domain.EmailProviderKind) bool {
	return err != nil && kind == domain.EmailProviderKindSMTP && emailerror.IsBeforeAcceptance(err) &&
		!veridianRecipientPhaseRe.MatchString(err.Error())
}

type veridianAuthHold struct {
	until   time.Time
	version time.Time // UpdatedAt de l'intégration au moment du refus
}

type veridianAuthHolds struct {
	mu sync.Mutex
	m  map[string]veridianAuthHold
}

// worker.go est gelé : même motif que wakeLadders, un registre par ouvrier.
var mailboxAuthHolds sync.Map // *EmailQueueWorker -> *veridianAuthHolds

func (w *EmailQueueWorker) veridianAuthHolds() *veridianAuthHolds {
	h, _ := mailboxAuthHolds.LoadOrStore(w, &veridianAuthHolds{m: map[string]veridianAuthHold{}})
	return h.(*veridianAuthHolds)
}

// hold retient la boîte ; rend vrai si elle ne l'était pas déjà.
func (h *veridianAuthHolds) hold(key string, version, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	prev, known := h.m[key]
	h.m[key] = veridianAuthHold{until: now.Add(veridianMailboxAuthHold), version: version}
	return !known || !prev.version.Equal(version)
}

// remaining : temps restant, 0 si la boîte est libre (délai passé, ou réglage enregistré depuis).
func (h *veridianAuthHolds) remaining(key string, version, now time.Time) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	held, ok := h.m[key]
	if !ok || !held.version.Equal(version) || !now.Before(held.until) {
		return 0
	}
	return held.until.Sub(now)
}

func veridianAuthHoldKey(workspaceID, integrationID string) string {
	return workspaceID + "|" + integrationID
}

// veridianMailboxHeld : combien de temps cette boîte est encore retenue (0 = libre).
func (w *EmailQueueWorker) veridianMailboxHeld(workspace *domain.Workspace, integrationID string) time.Duration {
	integration := workspace.GetIntegrationByID(integrationID)
	if integration == nil {
		return 0
	}
	return w.veridianAuthHolds().remaining(veridianAuthHoldKey(workspace.ID, integrationID), integration.UpdatedAt, time.Now())
}

// veridianHandleSendError : un échec de notre côté rend l'essai (et retient la boîte si c'est son mot de passe) ; tout le reste
// suit handleError.
func (w *EmailQueueWorker) veridianHandleSendError(workspace *domain.Workspace, entry *domain.EmailQueueEntry, sendErr error, classified *emailerror.ClassifiedError) {
	integration := workspace.GetIntegrationByID(entry.IntegrationID)
	if integration == nil || !veridianIsOurTransportFailure(sendErr, integration.EmailProvider.Kind) {
		w.handleError(workspace, entry, sendErr, classified)
		return
	}
	// Les valeurs du champ « event » sont stables : l'alerte et l'enquête les lisent.
	fields := map[string]interface{}{
		"event":          "send_transport_failed",
		"workspace_id":   workspace.ID,
		"integration_id": integration.ID,
		"entry_id":       entry.ID,
		"error":          sendErr.Error(),
	}
	reason, detail := domain.VeridianReasonSendError, "transport"
	if veridianIsMailboxAuthRefusal(sendErr, integration.EmailProvider.Kind) {
		reason, detail = domain.VeridianReasonMailboxAuthRefused, "535"
		fields["event"] = "mailbox_auth_refused"
		fields["first"] = w.veridianAuthHolds().hold(veridianAuthHoldKey(workspace.ID, integration.ID), integration.UpdatedAt, time.Now())
	}
	w.logger.WithFields(fields).Warn("Send failed on our side, before any recipient: no attempt used")
	w.veridianDeferEntry(workspace, entry, veridianDeferral{
		Reason:        reason,
		Detail:        detail,
		Profile:       integration.ID,
		Delay:         veridianOurFailureRecheck,
		RefundAttempt: true,
		LastError:     sendErr.Error(),
	}, nil, func() error {
		return w.queueRepo.SetNextRetryAndRefundAttempt(w.ctx, workspace.ID, entry.ID, time.Now().Add(veridianOurFailureRecheck))
	})
}

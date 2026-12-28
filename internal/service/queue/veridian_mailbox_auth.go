package queue

import (
	"regexp"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/emailerror"
)

// Refus de connexion d'une boîte d'envoi (28/12/2026, fiche 123). Mot de passe révoqué ou changé : le serveur répond 535.
// Ce refus concerne la BOÎTE, pas le destinataire. Avant, chaque mail y usait ses trois essais en quelques minutes, puis la
// personne sortait de sa séquence (ilumphotos, 28/12 : deux personnes perdues, vingt et une en route).
//
// Désormais : l'essai est rendu, rien n'est inscrit comme échec, et la boîte est RETENUE une heure. Une boîte retenue se
// comporte comme un disjoncteur ouvert, pas comme une pause d'opérateur : une relance attend SON expéditeur d'origine, un
// premier contact prend une autre boîte de la rotation. Au bout d'une heure, un seul mail retente ; s'il est refusé, la boîte
// repart pour une heure. Un réglage enregistré (nouveau mot de passe) la libère tout de suite.
//
// En mémoire, chez le chef seul : après un redémarrage, un mail retente et retrouve le refus, sans perdre d'essai.
// Alerte : la ligne de journal ci-dessous et la tâche all-cron notifuse/boites-refusees (raison persistée sur la file).

const (
	veridianMailboxAuthHold = time.Hour
	// Le mail refusé se représente vite : le choix de la boîte décide alors s'il en prend une autre ou s'il attend la sienne.
	veridianMailboxAuthRecheck = time.Minute
)

// Réponses 5xx d'AUTH (RFC 4954 : 530, 534, 535, 538 ; 535 est la seule vue ici) telles que smtp_service.go les rend, et le
// refus XOAUTH2 décodé. Un 454 (panne passagère du serveur) n'est pas un refus de la boîte.
var veridianAuthRefusalRe = regexp.MustCompile(`(?i)authentication failed with code: 53[0458]\b|XOAUTH2 authentication failed: |invalid_grant`)

// veridianIsMailboxAuthRefusal : le serveur a refusé l'identité de la boîte, avant tout destinataire.
func veridianIsMailboxAuthRefusal(err error, kind domain.EmailProviderKind) bool {
	return err != nil && kind == domain.EmailProviderKindSMTP && emailerror.IsBeforeAcceptance(err) &&
		veridianAuthRefusalRe.MatchString(err.Error())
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

// veridianHandleSendError : un refus de connexion retient la boîte et rend l'essai ; tout le reste suit handleError.
func (w *EmailQueueWorker) veridianHandleSendError(workspace *domain.Workspace, entry *domain.EmailQueueEntry, sendErr error, classified *emailerror.ClassifiedError) {
	integration := workspace.GetIntegrationByID(entry.IntegrationID)
	if integration == nil || !veridianIsMailboxAuthRefusal(sendErr, integration.EmailProvider.Kind) {
		w.handleError(workspace, entry, sendErr, classified)
		return
	}
	fresh := w.veridianAuthHolds().hold(veridianAuthHoldKey(workspace.ID, integration.ID), integration.UpdatedAt, time.Now())
	// Le champ « event » est stable : l'alerte Grafana et l'enquête le lisent.
	w.logger.WithFields(map[string]interface{}{
		"event":          "mailbox_auth_refused",
		"workspace_id":   workspace.ID,
		"integration_id": integration.ID,
		"entry_id":       entry.ID,
		"first":          fresh,
		"error":          sendErr.Error(),
	}).Warn("Sending mailbox refused by its server: mailbox held, no attempt used")
	w.veridianDeferEntry(workspace, entry, veridianDeferral{
		Reason:        domain.VeridianReasonMailboxAuthRefused,
		Detail:        "535",
		Profile:       integration.ID,
		Delay:         veridianMailboxAuthRecheck,
		RefundAttempt: true,
		LastError:     sendErr.Error(),
	}, nil, func() error {
		return w.queueRepo.SetNextRetryAndRefundAttempt(w.ctx, workspace.ID, entry.ID, time.Now().Add(veridianMailboxAuthRecheck))
	})
}

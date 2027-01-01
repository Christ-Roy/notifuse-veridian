package queue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

const automationGuardRetryDelay = time.Minute

// veridianAutomationSendAllowed is deliberately placed immediately before the
// provider call. Terminal business states delete the stale queue row without
// creating a false send/failure history. Read failures fail closed and retry.
func (w *EmailQueueWorker) veridianAutomationSendAllowed(workspace *domain.Workspace, entry *domain.EmailQueueEntry) bool {
	if entry.SourceType != domain.EmailQueueSourceAutomation {
		return true
	}
	if w.automationRepo == nil || w.contactListRepo == nil || w.contactReplyRepo == nil {
		w.retryAutomationGuard(workspace.ID, entry, fmt.Errorf("automation final guard is not configured"))
		return false
	}

	automation, err := w.automationRepo.GetByID(w.ctx, workspace.ID, entry.SourceID)
	if err != nil {
		var notFound *domain.ErrAutomationNotFound
		if errors.As(err, &notFound) {
			w.discardAutomationEntry(workspace.ID, entry, "automation_deleted")
			return false
		}
		w.retryAutomationGuard(workspace.ID, entry, fmt.Errorf("automation lookup: %w", err))
		return false
	}
	if automation.Status != domain.AutomationStatusLive {
		// Fiche 62 : une automation en pause ne perd PAS ses mails en vol. Supprimer la
		// ligne sans prevenir l'executeur laissait le contact parque en « sending » a
		// jamais (89 orphelins du 29/09). Le mail ne part pas, la ligne attend la
		// reprise (ResumeBySource / reactivation) et le contact reste gele, comme prevu.
		w.veridianDeferAutomationNotLive(workspace, entry)
		return false
	}

	email := strings.ToLower(strings.TrimSpace(entry.ContactEmail))
	// Bloque (fiche 132) : seul prédicat d'arrêt. En cas d'erreur, l'entrée attend : aucun envoi sur doute.
	replied, err := w.contactReplyRepo.Bloque(w.ctx, workspace.ID, email)
	if err != nil {
		w.retryAutomationGuard(workspace.ID, entry, fmt.Errorf("reply lookup: %w", err))
		return false
	}
	if replied {
		w.discardAutomationEntry(workspace.ID, entry, w.veridianBlockReason(workspace.ID, email))
		return false
	}
	// 24/12/2026 : rebond dur ou plainte connus dans l'espace, toutes listes (veridian_suppression_guard.go).
	if reason, err := w.veridianAddressSuppressed(workspace.ID, email); err != nil {
		w.retryAutomationGuard(workspace.ID, entry, fmt.Errorf("suppression lookup: %w", err))
		return false
	} else if reason != "" {
		w.discardAutomationEntry(workspace.ID, entry, reason)
		return false
	}
	// 23/12/2026 : avant une RELANCE, relever la boîte tout de suite (une réponse arrivée depuis la dernière relève
	// n'est pas encore connue), puis relire l'état de réponse. Voir veridian_reply_probe.go.
	arrived, err := w.veridianReplyArrivedBeforeFollowUp(workspace.ID, automation, entry)
	if err != nil {
		w.retryAutomationGuard(workspace.ID, entry, fmt.Errorf("reply lookup after probe: %w", err))
		return false
	}
	if arrived {
		w.discardAutomationEntry(workspace.ID, entry, w.veridianBlockReason(workspace.ID, email))
		return false
	}
	// VER-220 : un contact sorti de la séquence (rebond, réponse, sortie manuelle) après la mise en
	// file ne reçoit pas le mail déjà en attente. Seul un état terminal ÉTABLI bloque : une lecture
	// en échec laisse passer comme avant (jamais de ligne bloquée à vie sur une panne de lecture).
	if st, ended := veridianEnrollmentEnded(w.ctx, workspace.ID, entry.SourceID, entry.ContactEmail); ended {
		w.discardAutomationEntry(workspace.ID, entry, "contact_"+string(st))
		return false
	}

	listID := automation.ListID
	if listID == "" {
		listID = entry.Payload.ListID
	}
	if listID == "" {
		return true
	}
	contactList, err := w.contactListRepo.GetContactListByIDs(w.ctx, workspace.ID, email, listID)
	if err != nil {
		if _, notFound := err.(*domain.ErrContactListNotFound); notFound {
			w.discardAutomationEntry(workspace.ID, entry, "contact_not_on_list")
			return false
		}
		w.retryAutomationGuard(workspace.ID, entry, fmt.Errorf("list status lookup: %w", err))
		return false
	}
	if contactList.Status != domain.ContactListStatusActive {
		w.discardAutomationEntry(workspace.ID, entry, "list_status_"+string(contactList.Status))
		return false
	}

	return true
}

func (w *EmailQueueWorker) discardAutomationEntry(workspaceID string, entry *domain.EmailQueueEntry, reason string) {
	if reason == "automation_not_live" {
		// Jamais de suppression pour une pause (cf. veridianDeferAutomationNotLive).
		w.veridianDeferAutomationNotLive(&domain.Workspace{ID: workspaceID}, entry)
		return
	}
	if err := w.queueRepo.Delete(w.ctx, workspaceID, entry.ID); err != nil {
		w.logger.WithFields(map[string]interface{}{
			"entry_id": entry.ID,
			"reason":   reason,
			"error":    err.Error(),
		}).Error("Automation final guard blocked SMTP but failed to delete queue row")
		return
	}
	w.logger.WithFields(map[string]interface{}{
		"entry_id":      entry.ID,
		"automation_id": entry.SourceID,
		"recipient":     entry.ContactEmail,
		"reason":        reason,
	}).Info("Automation final guard blocked SMTP and discarded stale queue row")

	// Fiche 62 : la suppression de la ligne DOIT etre notifiee a l'executeur, sinon le
	// contact reste parque en « sending » sans entree en file (cause des 89 orphelins).
	// Echec definitif cote automation : le contact sort avec la raison.
	if w.onEmailFailed != nil {
		w.onEmailFailed(workspaceID, entry.SourceType, entry.SourceID, entry.ContactEmail, entry.MessageID, errors.New(reason), true)
	}
	w.veridianRecordTerminal(&domain.Workspace{ID: workspaceID}, entry, domain.VeridianOutcomeDiscarded, reason, "", entry.IntegrationID, nil)
}

// veridianAutomationNotLiveRetry : re-examen d'une ligne dont l'automation est en pause.
const veridianAutomationNotLiveRetry = 10 * time.Minute

// veridianDeferAutomationNotLive laisse la ligne en file, reportee, avec la raison.
func (w *EmailQueueWorker) veridianDeferAutomationNotLive(workspace *domain.Workspace, entry *domain.EmailQueueEntry) {
	w.veridianDeferEntry(workspace, entry, veridianDeferral{
		Reason:  domain.VeridianReasonAutomationPaused,
		Profile: entry.IntegrationID,
		Delay:   veridianAutomationNotLiveRetry,
	}, nil, func() error {
		return w.queueRepo.SetNextRetry(w.ctx, workspace.ID, entry.ID, time.Now().Add(veridianAutomationNotLiveRetry))
	})
}

func (w *EmailQueueWorker) retryAutomationGuard(workspaceID string, entry *domain.EmailQueueEntry, guardErr error) {
	nextRetry := time.Now().UTC().Add(automationGuardRetryDelay)
	if err := w.queueRepo.MarkAsFailed(w.ctx, workspaceID, entry.ID, guardErr.Error(), &nextRetry); err != nil {
		w.logger.WithFields(map[string]interface{}{
			"entry_id": entry.ID,
			"error":    err.Error(),
		}).Error("Automation final guard blocked SMTP but failed to schedule retry")
		return
	}
	w.logger.WithFields(map[string]interface{}{
		"entry_id": entry.ID,
		"error":    guardErr.Error(),
	}).Warn("Automation final guard failed closed; SMTP blocked and row scheduled for retry")
}

// EnrollmentReader lit l'inscription d'un contact à une séquence (le dépôt des automations).
type EnrollmentReader interface {
	GetContactAutomationByEmail(ctx context.Context, workspaceID, automationID, email string) (*domain.ContactAutomation, error)
}

type enrollmentReaderHolder struct{ r EnrollmentReader }

var enrollmentReader atomic.Pointer[enrollmentReaderHolder]

// SetVeridianEnrollmentReader branche (ou retire, avec nil) la lecture de l'inscription avant envoi.
func SetVeridianEnrollmentReader(r EnrollmentReader) {
	enrollmentReader.Store(&enrollmentReaderHolder{r: r})
}

// veridianEnrollmentEnded dit si l'inscription la plus récente du contact est terminée (sortie,
// terminée, en échec). Sans lecteur branché, ou si la lecture échoue : false.
func veridianEnrollmentEnded(ctx context.Context, workspaceID, automationID, email string) (domain.ContactAutomationStatus, bool) {
	h := enrollmentReader.Load()
	if h == nil || h.r == nil {
		return "", false
	}
	ca, err := h.r.GetContactAutomationByEmail(ctx, workspaceID, automationID, email)
	if err != nil || ca == nil {
		return "", false
	}
	switch ca.Status {
	case domain.ContactAutomationStatusExited, domain.ContactAutomationStatusCompleted, domain.ContactAutomationStatusFailed:
		return ca.Status, true
	}
	return "", false
}

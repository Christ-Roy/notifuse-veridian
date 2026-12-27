package queue

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Plafond du jour d'une séquence (fiche 122, 28/12/2026) : le parcours gratuit du Hub envoie 30 mails par jour (Robert, 25/12).
// Le réglage, le plan et la réservation vivent dans internal/veridian/seqcap ; ici, les deux points d'appel :
//   - au début du dépilage, une séquence déjà pleine est reportée avant de coûter un rendu ou un jeton de débit ;
//   - juste avant l'envoi, la place est prise de façon atomique : elle seule autorise, même avec plusieurs envois simultanés.
//
// Réglage illisible : l'envoi continue (fusible), car presque aucune séquence n'est concernée. Place illisible pour une séquence
// que l'on SAIT plafonnée : l'envoi attend.

// VeridianSequenceCap : l'état du jour d'une séquence. Applies = elle porte un plafond ET l'espace est au plan gratuit.
type VeridianSequenceCap struct {
	Applies         bool
	Reserved        bool
	AlreadyReserved bool
	Used            int
	Cap             int
}

// VeridianSequenceCapChecker : la règle et ses compteurs (module internal/veridian/seqcap).
type VeridianSequenceCapChecker interface {
	Today(ctx context.Context, workspaceID, automationID string, day domain.VeridianDay) (VeridianSequenceCap, error)
	Reserve(ctx context.Context, workspaceID, automationID, messageID string, day domain.VeridianDay) (VeridianSequenceCap, error)
}

type sequenceCapHolder struct{ c VeridianSequenceCapChecker }

var sequenceCapChecker atomic.Pointer[sequenceCapHolder]

// SetVeridianSequenceCapChecker branche (ou retire, avec nil) le plafond par séquence.
func SetVeridianSequenceCapChecker(c VeridianSequenceCapChecker) {
	if c == nil {
		sequenceCapChecker.Store(nil)
		return
	}
	sequenceCapChecker.Store(&sequenceCapHolder{c: c})
}

const veridianSequenceCapErrorRetry = 5 * time.Minute

func veridianSequenceCapFor(workspace *domain.Workspace, entry *domain.EmailQueueEntry) VeridianSequenceCapChecker {
	h := sequenceCapChecker.Load()
	if h == nil || h.c == nil || workspace == nil || entry == nil ||
		entry.SourceType != domain.EmailQueueSourceAutomation || entry.SourceID == "" {
		return nil
	}
	return h.c
}

func (w *EmailQueueWorker) veridianSequenceCapCtx() context.Context {
	if w.ctx == nil {
		return context.Background()
	}
	return w.ctx
}

func veridianSequenceCapDetail(s VeridianSequenceCap) string {
	return fmt.Sprintf("séquence du parcours gratuit : %d envois sur %d aujourd'hui", s.Used, s.Cap)
}

// veridianSequenceCapGate rend false si la séquence est déjà pleine aujourd'hui (l'entrée est reportée ici, rien n'est perdu).
func (w *EmailQueueWorker) veridianSequenceCapGate(workspace *domain.Workspace, entry *domain.EmailQueueEntry) bool {
	c := veridianSequenceCapFor(workspace, entry)
	if c == nil {
		return true
	}
	s, err := c.Today(w.veridianSequenceCapCtx(), workspace.ID, entry.SourceID, domain.VeridianDayFor(workspace, nil, veridianNow()))
	if err != nil {
		w.veridianSequenceCapWarn(workspace, entry, err)
		return true // la réservation, juste avant l'envoi, tranche
	}
	if !s.Applies || s.Used < s.Cap {
		return true
	}
	w.veridianDeferEntry(workspace, entry, veridianDeferral{
		Reason: domain.VeridianReasonCapacity, Detail: veridianSequenceCapDetail(s), Profile: entry.IntegrationID, Delay: veridianDailyCapRecheckInterval,
	}, nil, func() error {
		if w.queueRepo == nil {
			return errors.New("queue repository absent")
		}
		return w.queueRepo.SetNextRetry(w.ctx, workspace.ID, entry.ID, time.Now().Add(veridianDailyCapRecheckInterval))
	})
	return false
}

// veridianReserveSequenceCap prend la place du jour. (nil, true) : non concernée. (_, false) : reportée ici.
func (w *EmailQueueWorker) veridianReserveSequenceCap(workspace *domain.Workspace, entry *domain.EmailQueueEntry, sel *veridianSelectionResult) (*veridianDailyQuotaLease, bool) {
	c := veridianSequenceCapFor(workspace, entry)
	if c == nil {
		return nil, true
	}
	messageID := entry.MessageID
	if messageID == "" {
		messageID = entry.ID
	}
	s, err := c.Reserve(w.veridianSequenceCapCtx(), workspace.ID, entry.SourceID, messageID, domain.VeridianDayFor(workspace, nil, veridianNow()))
	if err != nil {
		w.veridianSequenceCapWarn(workspace, entry, err)
	}
	if !s.Applies {
		return nil, true
	}
	if err == nil && s.Reserved {
		return &veridianDailyQuotaLease{messageID: messageID, kind: domain.VeridianDailyQuotaKindSequence, created: !s.AlreadyReserved}, true
	}
	detail, delay := veridianSequenceCapDetail(s), veridianDailyCapRecheckInterval
	if err != nil {
		detail, delay = "plafond de la séquence illisible, nouvel essai", veridianSequenceCapErrorRetry
	}
	w.veridianDeferEntry(workspace, entry, veridianDeferral{
		Reason: domain.VeridianReasonQuotaDenied, Detail: detail, Profile: entry.IntegrationID, Delay: delay, RefundAttempt: true,
	}, sel, func() error {
		return w.queueRepo.SetNextRetryAndRefundAttempt(w.ctx, workspace.ID, entry.ID, time.Now().Add(delay))
	})
	return nil, false
}

func (w *EmailQueueWorker) veridianSequenceCapWarn(workspace *domain.Workspace, entry *domain.EmailQueueEntry, err error) {
	w.logger.WithFields(map[string]interface{}{
		"workspace_id": workspace.ID, "automation_id": entry.SourceID, "entry_id": entry.ID, "error": err.Error(),
	}).Warn("Plafond de la séquence illisible")
}

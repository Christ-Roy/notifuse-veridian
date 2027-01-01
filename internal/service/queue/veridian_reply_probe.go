package queue

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Relève juste avant une relance (23/12/2026).
//
// La garde finale relit déjà « a répondu » avant l'appel au fournisseur, mais une réponse arrivée dans la boîte n'est
// connue qu'à la relève suivante (toutes les 2 min). Relevé du 09/12 au 23/12 : 3 relances parties chez 3 prospects
// qui venaient de répondre (nkierikillian, animalsd), dans les minutes entre l'arrivée de la réponse et sa détection.
// Avant chaque RELANCE, la garde fait donc relever tout de suite les boîtes de l'espace (sauf celles relevées il y a
// moins de veridianReplyProbeMaxAge), puis relit l'état de réponse. Les consommateurs IMAP sont synchrones : une
// réponse vue pendant cette relève est enregistrée avant la relecture.
//
// Ne bloque jamais l'envoi : une relève en échec ou trop lente laisse partir la relance comme avant. Jamais pour un
// premier mail (aucune réponse possible à un mail pas encore parti) ni pour le transactionnel.

// VeridianReplyProbe relève à la demande les boîtes IMAP d'un espace (le relèveur IMAP).
type VeridianReplyProbe interface {
	PollWorkspaceNow(ctx context.Context, workspaceID string, maxAge time.Duration) error
}

const (
	// veridianReplyProbeMaxAge : une boîte relevée il y a moins que cela n'est pas relevée de nouveau. Borne le coût
	// d'une rafale de relances du même espace à une relève par boîte et par demi-minute.
	veridianReplyProbeMaxAge = 30 * time.Second
	// veridianReplyProbeTimeout : budget de la relève avant envoi ; au-delà, la relance part comme avant.
	veridianReplyProbeTimeout = 20 * time.Second
)

type replyProbeHolder struct{ p VeridianReplyProbe }

var replyProbe atomic.Pointer[replyProbeHolder]

// SetVeridianReplyProbe branche (ou retire, avec nil) la relève avant relance.
func SetVeridianReplyProbe(p VeridianReplyProbe) {
	replyProbe.Store(&replyProbeHolder{p: p})
}

// veridianReplyArrivedBeforeFollowUp relève les boîtes de l'espace si l'entrée est une relance, puis relit l'état de
// réponse du contact. Rend (true, nil) si une réponse est désormais connue. Une erreur de relecture est rendue (la
// garde la traite comme ses autres lectures : elle bloque et réessaie) ; une relève en échec ne l'est jamais.
func (w *EmailQueueWorker) veridianReplyArrivedBeforeFollowUp(workspaceID string, automation *domain.Automation, entry *domain.EmailQueueEntry) (bool, error) {
	h := replyProbe.Load()
	if h == nil || h.p == nil || w.contactReplyRepo == nil || !veridianEntryIsFollowUp(automation, entry) {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(w.ctx, veridianReplyProbeTimeout)
	defer cancel()
	start := time.Now()
	if err := h.p.PollWorkspaceNow(ctx, workspaceID, veridianReplyProbeMaxAge); err != nil {
		w.logger.WithFields(map[string]interface{}{
			"workspace_id": workspaceID, "entry_id": entry.ID, "error": err.Error(), "elapsed_ms": time.Since(start).Milliseconds(),
		}).Warn("Relève avant relance en échec : la relance part sur l'état de réponse déjà connu")
		return false, nil
	}
	email := strings.ToLower(strings.TrimSpace(entry.ContactEmail))
	// Bloque (fiche 132) : la relance ne part pas si le prédicat d'arrêt est levé pour elle.
	replied, err := w.contactReplyRepo.Bloque(w.ctx, workspaceID, email)
	if err != nil {
		return false, err
	}
	if replied {
		w.logger.WithFields(map[string]interface{}{
			"workspace_id": workspaceID, "entry_id": entry.ID, "automation_id": entry.SourceID,
			"elapsed_ms": time.Since(start).Milliseconds(),
		}).Info("Relance annulée : réponse du contact trouvée par la relève juste avant l'envoi")
	}
	return replied, nil
}

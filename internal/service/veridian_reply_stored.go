package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// RecordStoredReply traite une réponse humaine déjà rangée dans la boîte unifiée (internal/veridian/replystop) comme si le relèveur
// venait de la voir : signal « a répondu », chronologie, Hub, sortie des séquences. Pas de copie vers les adresses du profil : le mail
// est peut-être vieux de plusieurs semaines. Idempotent : une personne déjà signalée n'est pas retouchée.
func (s *VeridianReplyService) RecordStoredReply(ctx context.Context, workspaceID string, det domain.VeridianReplyDetection, at time.Time) error {
	det.ContactEmail = domain.VeridianNormalizeEmail(det.ContactEmail)
	already, err := s.replyRepo.HasReplied(ctx, workspaceID, det.ContactEmail)
	if err != nil {
		return fmt.Errorf("signal de réponse : %w", err)
	}
	if already {
		return nil
	}
	at = s.resolveRepliedAt(at)
	if err := s.replyRepo.MarkReplied(ctx, workspaceID, &domain.VeridianContactReply{
		ContactEmail: det.ContactEmail, RepliedAt: at, MatchType: det.MatchType, MatchedMessageID: det.MatchedMessageID, ReplyType: domain.VeridianReplyTypeHuman,
	}); err != nil {
		return err
	}
	s.createReplyTimelineEvent(ctx, workspaceID, det, at)
	s.veridianEmitReplied(ctx, workspaceID, det, at)
	s.exitActiveAutomations(ctx, workspaceID, det.ContactEmail)
	return nil
}

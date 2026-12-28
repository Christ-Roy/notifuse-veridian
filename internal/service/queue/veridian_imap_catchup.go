package queue

import (
	"context"
	"time"

	"github.com/Notifuse/notifuse/pkg/logger"
)

// Rattrapage d'une boîte restée injoignable (28/12/2026, fiche 123). La boîte d'un client a été refusée du 14/11 au 28/12. Avec une
// fenêtre fixe de 7 jours, les réponses reçues pendant la panne n'auraient jamais sorti personne de sa séquence : la relance
// repartait vers quelqu'un qui avait répondu.
//
// La fenêtre part du dernier message traité AVANT les 7 jours, pas du dernier tout court : le rattrapage avance par lots de
// maxIMAPMessagesPerPoll, et le premier lot traité aujourd'hui refermerait la fenêtre sur le reste. Pour une boîte relevée
// tous les jours, elle vaut environ 8 jours : rien ne change.

const (
	imapCatchUpMargin = 24 * time.Hour       // les dates IMAP sont au jour, et l'horloge du serveur n'est pas la nôtre
	imapCatchUpMax    = 120 * 24 * time.Hour // borne du travail
)

// veridianIMAPLastSeen : capacité du dépôt des UID vus (facultative : sans elle, la fenêtre fixe).
type veridianIMAPLastSeen interface {
	LastSeenBefore(ctx context.Context, workspaceID, integrationID string, before time.Time) (time.Time, error)
}

// veridianSearchSince rend le début de la recherche pour cette boîte. Une lecture ratée rend la fenêtre fixe, comme avant.
func (s *VeridianIMAPPollerService) veridianSearchSince(ctx context.Context, workspaceID, integrationID string, now time.Time, log logger.Logger) time.Time {
	fixed := now.Add(-s.lookbackWindow)
	repo, ok := s.uidSeenRepo.(veridianIMAPLastSeen)
	if !ok {
		return fixed
	}
	last, err := repo.LastSeenBefore(ctx, workspaceID, integrationID, fixed)
	if err != nil {
		log.WithField("error", err.Error()).Warn("VeridianIMAPPoller: last seen lookup failed, using the fixed window")
		return fixed
	}
	if last.IsZero() {
		return fixed // boîte neuve : jamais des années d'historique
	}
	since := last.Add(-imapCatchUpMargin)
	if oldest := now.Add(-imapCatchUpMax); since.Before(oldest) {
		return oldest
	}
	return since
}

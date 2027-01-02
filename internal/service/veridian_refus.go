package service

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/Notifuse/notifuse/internal/domain"
)

// VeridianGardienRefus garde les refus d'un contact qu'on efface et les rend s'il revient (fiche 136, internal/veridian/refus).
type VeridianGardienRefus interface {
	// Retenir garde les refus avant l'effacement. En erreur, l'effacement ne doit pas continuer.
	Retenir(ctx context.Context, workspaceID, email string) error
	// Inscription rend le statut qu'aurait cette personne dans la liste si sa fiche n'avait pas été effacée, "" sinon.
	Inscription(ctx context.Context, workspaceID, email, listID string) (domain.ContactListStatus, error)
}

type gardienRefus struct{ g VeridianGardienRefus }

var gardienDesRefus atomic.Pointer[gardienRefus]

// SetVeridianGardienRefus branche (ou retire, avec nil) le gardien.
func SetVeridianGardienRefus(g VeridianGardienRefus) {
	if g == nil {
		gardienDesRefus.Store(nil)
		return
	}
	gardienDesRefus.Store(&gardienRefus{g: g})
}

func veridianRetenirRefus(ctx context.Context, workspaceID, email string) error {
	h := gardienDesRefus.Load()
	if h == nil {
		return nil
	}
	if err := h.g.Retenir(ctx, workspaceID, email); err != nil {
		return fmt.Errorf("contact not deleted, its refusals could not be kept: %w", err)
	}
	return nil
}

// veridianRefusInscription : la ligne de liste d'une personne dont la fiche a été effacée après un refus. SubscribeToLists la traite alors
// comme si elle était restée : désinscrite, elle confirme par e-mail ; rebond ou plainte, rien.
func veridianRefusInscription(ctx context.Context, workspaceID, email, listID string) (*domain.ContactList, error) {
	h := gardienDesRefus.Load()
	if h == nil {
		return nil, nil
	}
	statut, err := h.g.Inscription(ctx, workspaceID, email, listID)
	if err != nil {
		return nil, fmt.Errorf("failed to check kept refusals: %w", err)
	}
	if statut == "" {
		return nil, nil
	}
	return &domain.ContactList{Email: email, ListID: listID, Status: statut}, nil
}

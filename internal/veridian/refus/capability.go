package refus

import (
	"context"
	"database/sql"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Connector : la base d'un espace.
type Connector interface {
	GetConnection(ctx context.Context, workspaceID string) (*sql.DB, error)
}

// Gardien branche ce paquet sur l'effacement et l'inscription d'un contact (service.VeridianGardienRefus). Câblé par internal/app.
type Gardien struct{ WS Connector }

func (g Gardien) Retenir(ctx context.Context, ws, email string) error {
	db, err := g.WS.GetConnection(ctx, ws)
	if err != nil {
		return err
	}
	return Retenir(ctx, db, email)
}

func (g Gardien) Inscription(ctx context.Context, ws, email, liste string) (domain.ContactListStatus, error) {
	db, err := g.WS.GetConnection(ctx, ws)
	if err != nil {
		return "", err
	}
	motif, err := Inscription(ctx, db, email, liste)
	switch motif {
	case Desinscrit:
		return domain.ContactListStatusUnsubscribed, err
	case Plainte:
		return domain.ContactListStatusComplained, err
	case Rebond:
		return domain.ContactListStatusBounced, err
	}
	return "", err
}

package refussociete

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Rythme du passage qui rend les refus : un espace neuf, ou une boîte d'envoi ajoutée, est servi au plus tard après ce délai. « Lancer » du parcours
// gratuit n'attend pas ce passage : il rend les refus lui-même, avant d'activer la boîte.
const Rythme = 5 * time.Minute

// Rendeur rend les refus gardés aux espaces d'une société revenue.
type Rendeur struct {
	Systeme *sql.DB
	Espaces domain.WorkspaceRepository
	Maison  []string
	Log     logger.Logger
}

// Espace sert un espace.
func (r *Rendeur) Espace(ctx context.Context, espace *domain.Workspace) error {
	base, err := r.Espaces.GetConnection(ctx, espace.ID)
	if err != nil {
		return err
	}
	n, err := Rendre(ctx, r.Systeme, base, espace, r.Maison)
	if n > 0 {
		r.Log.WithField("event", "refus_rendus").WithField("workspace_id", espace.ID).WithField("refus", n).Info("Refus d'un compte effacé rendus à l'espace de la même société")
	}
	return err
}

// Passer sert tous les espaces. Rien de gardé : une seule lecture.
func (r *Rendeur) Passer(ctx context.Context) error {
	var garde bool
	if err := r.Systeme.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM veridian_refus_societe)`).Scan(&garde); err != nil || !garde {
		return err
	}
	espaces, err := r.Espaces.List(ctx)
	if err != nil {
		return err
	}
	rates := 0
	var premiere error
	for _, e := range espaces {
		if err := r.Espace(ctx, e); err != nil {
			if rates++; premiere == nil {
				premiere = fmt.Errorf("%s : %w", e.ID, err)
			}
		}
	}
	if premiere != nil {
		return fmt.Errorf("%d espace(s) non servis, dont %w", rates, premiere)
	}
	return nil
}

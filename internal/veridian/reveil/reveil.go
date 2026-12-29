// Package reveil remet la base d'un espace supprimé au schéma courant AVANT qu'il redevienne actif (29/12/2026, fiche 81).
//
// Les espaces supprimés ne sont plus énumérés (workspaceRepository.List), donc les migrations du démarrage les sautent : dix bases de production
// en étaient restées aux numéros 72 à 96. Restauré, un tel espace tournait sur un vieux schéma jusqu'au redémarrage suivant. Toute écriture qui
// rend un espace actif passe par le dépôt des plans : c'est là que la mise à jour se fait. Si elle échoue, l'espace reste supprimé.
package reveil

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Migrate amène la base d'un espace au schéma courant. Sans effet sur une base à jour.
type Migrate func(ctx context.Context, workspaceID string) error

const budget = 2 * time.Minute

type provisionLocker interface {
	AcquireProvisionLock(context.Context, string) (func(context.Context) error, error)
}

type plans struct {
	domain.VeridianPlanRepository
	migrate Migrate
}

type lockingPlans struct {
	plans
	provisionLocker
}

// Wrap enrobe le dépôt des plans. Le verrou de provisionnement, que le service cherche par conversion de type, reste visible.
func Wrap(repo domain.VeridianPlanRepository, migrate Migrate) domain.VeridianPlanRepository {
	p := plans{VeridianPlanRepository: repo, migrate: migrate}
	if l, ok := repo.(provisionLocker); ok {
		return lockingPlans{plans: p, provisionLocker: l}
	}
	return p
}

// wake met la base à jour si l'espace est supprimé. Un espace inconnu ou déjà actif n'est pas concerné : le démarrage et la création s'en chargent.
func (p plans) wake(ctx context.Context, workspaceID string) error {
	plan, err := p.Get(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (plan == nil || plan.Status != domain.PlanStatusDeleted) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read plan before waking workspace: %w", err)
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), budget) // l'appelant peut raccrocher : la mise à jour va au bout
	defer stop()
	if err := p.migrate(ctx, workspaceID); err != nil {
		return fmt.Errorf("workspace %s stays deleted, its database could not be brought up to date: %w", workspaceID, err)
	}
	return nil
}

func (p plans) Restore(ctx context.Context, workspaceID, reason string) error {
	if err := p.wake(ctx, workspaceID); err != nil {
		return err
	}
	return p.VeridianPlanRepository.Restore(ctx, workspaceID, reason)
}

func (p plans) Resume(ctx context.Context, workspaceID string) error {
	if err := p.wake(ctx, workspaceID); err != nil {
		return err
	}
	return p.VeridianPlanRepository.Resume(ctx, workspaceID)
}

func (p plans) Upsert(ctx context.Context, plan *domain.VeridianPlan) error {
	if plan != nil && plan.WorkspaceID != "" && plan.Status != domain.PlanStatusDeleted {
		if err := p.wake(ctx, plan.WorkspaceID); err != nil {
			return err
		}
	}
	return p.VeridianPlanRepository.Upsert(ctx, plan)
}

package reveil

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// repo : un dépôt des plans d'un seul espace, qui écrit ce qu'on lui demande dans l'ordre.
type repo struct {
	domain.VeridianPlanRepository
	status domain.PlanStatus
	err    error
	steps  []string
}

func (r *repo) Get(context.Context, string) (*domain.VeridianPlan, error) {
	if r.err != nil {
		return nil, r.err
	}
	return &domain.VeridianPlan{WorkspaceID: "ws", Status: r.status}, nil
}
func (r *repo) Restore(context.Context, string, string) error {
	r.steps = append(r.steps, "restore")
	return nil
}
func (r *repo) Resume(context.Context, string) error { r.steps = append(r.steps, "resume"); return nil }
func (r *repo) Upsert(context.Context, *domain.VeridianPlan) error {
	r.steps = append(r.steps, "upsert")
	return nil
}

type lockingRepo struct{ *repo }

func (lockingRepo) AcquireProvisionLock(context.Context, string) (func(context.Context) error, error) {
	return func(context.Context) error { return errors.New("le vrai verrou") }, nil
}

var writes = map[string]func(domain.VeridianPlanRepository) error{
	"restore": func(r domain.VeridianPlanRepository) error { return r.Restore(context.Background(), "ws", "") },
	"resume":  func(r domain.VeridianPlanRepository) error { return r.Resume(context.Background(), "ws") },
	"upsert": func(r domain.VeridianPlanRepository) error {
		return r.Upsert(context.Background(), &domain.VeridianPlan{WorkspaceID: "ws", Status: domain.PlanStatusActive})
	},
}

// Les trois écritures qui rendent un espace actif : la base d'abord, le statut ensuite ; base en échec, l'espace reste supprimé.
func TestWrap_LaBaseAvantLeStatut(t *testing.T) {
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			r := &repo{status: domain.PlanStatusDeleted}
			require.NoError(t, write(Wrap(r, func(_ context.Context, ws string) error { r.steps = append(r.steps, "base "+ws); return nil })))
			require.Equal(t, []string{"base ws", name}, r.steps)

			r = &repo{status: domain.PlanStatusDeleted}
			require.ErrorContains(t, write(Wrap(r, func(context.Context, string) error { return errors.New("base injoignable") })), "base injoignable")
			require.Empty(t, r.steps)

			for _, s := range []domain.PlanStatus{domain.PlanStatusActive, domain.PlanStatusSuspended} {
				r = &repo{status: s}
				require.NoError(t, write(Wrap(r, func(context.Context, string) error { return errors.New("inutile ici") })))
				require.Equal(t, []string{name}, r.steps)
			}
			r = &repo{err: sql.ErrNoRows} // création : la base neuve a déjà tout
			require.NoError(t, write(Wrap(r, func(context.Context, string) error { return errors.New("inutile ici") })))
			r = &repo{err: errors.New("lecture coupée")}
			require.ErrorContains(t, write(Wrap(r, func(context.Context, string) error { return nil })), "lecture coupée")
			require.Empty(t, r.steps)
		})
	}
}

// Supprimer un espace déjà supprimé ne le réveille pas ; l'appelant qui raccroche n'interrompt pas la mise à jour.
func TestWrap_SuppressionEtAppelantParti(t *testing.T) {
	r := &repo{status: domain.PlanStatusDeleted}
	w := Wrap(r, func(ctx context.Context, _ string) error { r.steps = append(r.steps, "base"); return ctx.Err() })
	require.NoError(t, w.Upsert(context.Background(), &domain.VeridianPlan{WorkspaceID: "ws", Status: domain.PlanStatusDeleted}))
	require.Equal(t, []string{"upsert"}, r.steps)
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, w.Restore(gone, "ws", ""))
	require.Equal(t, []string{"upsert", "base", "restore"}, r.steps)
}

// Sans ce verrou visible, tout provisionnement échoue (« database provision lock is not configured »).
func TestWrap_GardeLeVerrouDeProvisionnement(t *testing.T) {
	_, ok := Wrap(&repo{}, nil).(provisionLocker)
	require.False(t, ok)
	l, ok := Wrap(lockingRepo{&repo{}}, nil).(provisionLocker)
	require.True(t, ok)
	release, err := l.AcquireProvisionLock(context.Background(), "ws")
	require.NoError(t, err)
	require.ErrorContains(t, release(context.Background()), "le vrai verrou")
}

// Une vraie base restée en arrière : les numéros sautés pendant la suppression sont joués, ceux déjà joués ne le sont pas deux fois.
func TestWrap_RattrapeUneBaseEnRetard(t *testing.T) {
	ctx := context.Background()
	db := testpg.System(t, func(*sql.DB) error { return nil })
	old, now := veridianmig.NewRegistry(), veridianmig.NewRegistry()
	first := veridianmig.Spec{Number: 98, Lot: "ArretAut", Name: "a", Workspace: []string{`CREATE TABLE IF NOT EXISTS a (id INT)`}}
	require.NoError(t, old.Register(first))
	require.NoError(t, now.Register(first))
	require.NoError(t, now.Register(veridianmig.Spec{Number: 105, Lot: "Lecture", Name: "b", Workspace: []string{`CREATE TABLE IF NOT EXISTS b (id INT)`}}))
	require.NoError(t, now.Register(veridianmig.Spec{Number: 106, Lot: "Lecture", Name: "c", Workspace: []string{`CREATE TABLE IF NOT EXISTS c (id INT)`}}))
	_, err := old.ApplyWorkspace(ctx, db, "ws")
	require.NoError(t, err)

	r := &repo{status: domain.PlanStatusDeleted}
	var played []int
	require.NoError(t, Wrap(r, func(ctx context.Context, ws string) (err error) {
		played, err = now.ApplyWorkspace(ctx, db, ws)
		return err
	}).Restore(ctx, "ws", ""))
	require.Equal(t, []int{105, 106}, played)
	var both bool
	require.NoError(t, db.QueryRow(`SELECT to_regclass('b') IS NOT NULL AND to_regclass('c') IS NOT NULL`).Scan(&both))
	require.True(t, both)
	require.Equal(t, []string{"restore"}, r.steps)
}

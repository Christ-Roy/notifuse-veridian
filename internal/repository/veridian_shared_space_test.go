package repository

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
)

// placement : un dépôt d'espaces qui sait dire où vit un espace. Toute autre méthode appelée fait paniquer le test.
type placement struct {
	domain.WorkspaceRepository
	shared bool
	err    error
}

func (p placement) VeridianIsShared(context.Context, string) (bool, error) { return p.shared, p.err }

// gestionnairePartage : le gestionnaire de connexions, côté base partagée.
type gestionnairePartage struct {
	*mockConnectionManager
	pret   error
	shared bool
	fermes []string
}

func (g *gestionnairePartage) VeridianSharedReady(context.Context, string) error { return g.pret }
func (g *gestionnairePartage) VeridianIsShared(context.Context, string) (bool, error) {
	return g.shared, nil
}
func (g *gestionnairePartage) CloseWorkspaceConnection(ws string) error {
	g.fermes = append(g.fermes, ws)
	return nil
}

func depotPartage(t *testing.T) (*workspaceRepository, sqlmock.Sqlmock, *gestionnairePartage) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	g := &gestionnairePartage{mockConnectionManager: newMockConnectionManager(db)}
	return NewWorkspaceRepository(db, &config.DatabaseConfig{Prefix: "notifuse"}, "secret", g).(*workspaceRepository), mock, g
}

func basePartagee(t *testing.T, neufs string) {
	t.Setenv("VERIDIAN_SHARED_DB", "notifuse_partagee")
	t.Setenv("VERIDIAN_SHARED_NEW", neufs)
}

func TestVeridianSharedBorn(t *testing.T) {
	ctx := context.Background()

	t.Run("réglage éteint : rien n'est fait, l'espace aura sa base", func(t *testing.T) {
		basePartagee(t, "")
		r, mock, _ := depotPartage(t)
		done, err := r.veridianSharedBorn(ctx, "neuf")
		require.NoError(t, err)
		require.False(t, done)
		require.NoError(t, mock.ExpectationsWereMet())
	})
	t.Run("allumé : une ligne de placement, aucune base créée", func(t *testing.T) {
		basePartagee(t, "on")
		r, mock, _ := depotPartage(t)
		mock.ExpectExec(`INSERT INTO veridian_espace_partage`).WithArgs("neuf").WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, r.CreateDatabase(ctx, "neuf"))
		require.NoError(t, mock.ExpectationsWereMet())
	})
	t.Run("liste : l'espace visé y naît, les autres ont leur base", func(t *testing.T) {
		basePartagee(t, "essai-prod,tst*")
		r, mock, _ := depotPartage(t)
		mock.ExpectExec(`INSERT INTO veridian_espace_partage`).WithArgs("essai-prod").WillReturnResult(sqlmock.NewResult(0, 1))
		done, err := r.veridianSharedBorn(ctx, "essai-prod")
		require.NoError(t, err)
		require.True(t, done)
		done, err = r.veridianSharedBorn(ctx, "client")
		require.NoError(t, err)
		require.False(t, done)
		require.NoError(t, mock.ExpectationsWereMet())
	})
	t.Run("base partagée pas prête : la création échoue, rien n'est placé", func(t *testing.T) {
		basePartagee(t, "on")
		r, mock, g := depotPartage(t)
		g.pret = errors.New("schéma absent")
		done, err := r.veridianSharedBorn(ctx, "neuf")
		require.ErrorIs(t, err, g.pret)
		require.True(t, done, "jamais de repli muet vers une base dédiée")
		require.NoError(t, mock.ExpectationsWereMet())
	})
	t.Run("identifiant encore en cours d'effacement : refusé", func(t *testing.T) {
		basePartagee(t, "on")
		r, mock, _ := depotPartage(t)
		mock.ExpectExec(`INSERT INTO veridian_espace_partage`).WillReturnResult(sqlmock.NewResult(0, 0))
		require.ErrorIs(t, r.CreateDatabase(ctx, "neuf"), sharedspace.ErrExists)
	})
	t.Run("gestionnaire sans base partagée : erreur, pas de repli", func(t *testing.T) {
		basePartagee(t, "on")
		r, _, g := depotPartage(t)
		r.connectionManager = g.mockConnectionManager
		done, err := r.veridianSharedBorn(ctx, "neuf")
		require.Error(t, err)
		require.True(t, done)
	})
}

func TestVeridianIsShared(t *testing.T) {
	r, _, g := depotPartage(t)
	g.shared = true
	oui, err := r.VeridianIsShared(context.Background(), "a")
	require.NoError(t, err)
	require.True(t, oui)
	r.connectionManager = g.mockConnectionManager // un gestionnaire qui ne connaît pas la base partagée
	oui, err = r.VeridianIsShared(context.Background(), "a")
	require.NoError(t, err)
	require.False(t, oui)
}

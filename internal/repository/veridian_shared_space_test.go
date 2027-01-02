package repository

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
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

func TestVeridianLeftBases(t *testing.T) {
	all := []string{"notifuse_system", "notifuse_partagee", "notifuse_ws_a_b", "notifuse_ws_a_b2", "notifuse_ws_a", "notifuse_archive_a_b_202701020500",
		"notifuse_archive_a_b_202701020500_2", "notifuse_archive_a_b2_202701020500", "notifuse_archive_a_202701020500", "notifuse_archive_a_b_divers"}
	require.Equal(t, []string{"notifuse_ws_a_b", "notifuse_archive_a_b_202701020500", "notifuse_archive_a_b_202701020500_2"}, veridianLeftBases(all, "notifuse", "a-b"))
	require.Equal(t, []string{"notifuse_ws_a", "notifuse_archive_a_202701020500"}, veridianLeftBases(all, "notifuse", "a"))
	require.Empty(t, veridianLeftBases(all, "notifuse", "inconnu"))
}

// Vraie base : un espace ramené puis supprimé ne laisse ni sa base, ni son archive ; le voisin garde les siennes.
func TestVeridianDelete_EspaceRamene_VraieBase(t *testing.T) {
	ctx := context.Background()
	basePartagee(t, "")
	db := testpg.System(t, func(db *sql.DB) error {
		if err := database.InitializeDatabase(db, ""); err != nil {
			return err
		}
		_, err := veridianmig.Default.ApplySystem(ctx, db)
		return err
	})
	siennes := []string{"notifuse_ws_ramenedel", "notifuse_archive_ramenedel_202701020500"}
	voisin := "notifuse_ws_ramenedel2"
	for _, n := range append(siennes, voisin) {
		_, err := db.Exec(`CREATE DATABASE ` + n)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = db.Exec(`DROP DATABASE IF EXISTS ` + n + ` WITH (FORCE)`) })
	}
	_, err := db.Exec(`INSERT INTO workspaces (id,name,created_at,updated_at) VALUES ('ramenedel','r',NOW(),NOW())`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO veridian_espace_residu (workspace_id, lignes) VALUES ('ramenedel', 3)`)
	require.NoError(t, err)
	g := &gestionnairePartage{mockConnectionManager: newMockConnectionManager(db)}
	r := NewWorkspaceRepository(db, &config.DatabaseConfig{Prefix: "notifuse"}, "secret", g)
	require.NoError(t, r.Delete(ctx, "ramenedel"))
	existe := func(n string) bool {
		var oui bool
		require.NoError(t, db.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, n).Scan(&oui))
		return oui
	}
	for _, n := range siennes {
		require.False(t, existe(n), n)
	}
	require.True(t, existe(voisin), "le voisin au nom proche garde sa base")
	var etat string
	require.NoError(t, db.QueryRow(`SELECT etat FROM veridian_espace_partage WHERE workspace_id = 'ramenedel'`).Scan(&etat))
	require.Equal(t, "efface", etat, "ses lignes partagées restent marquées pour le balayage")
}

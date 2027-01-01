package database

import (
	"context"
	"database/sql"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// Réglage retiré ou retour arrière : un espace de la base partagée n'obtient JAMAIS une base à lui, qui serait vide. Un espace dédié, lui, ouvre
// la sienne comme avant. Par la vraie porte, sur un vrai serveur.
func TestBasePartageeNonBranchee_AucuneBaseVide(t *testing.T) {
	t.Setenv(sharedDBEnv, "")
	u, err := url.Parse(testpg.DSN(t))
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	mdp, _ := u.User.Password()
	prefixe := "essai" + strconv.FormatInt(time.Now().UnixNano(), 36)
	system := testpg.System(t, func(db *sql.DB) error {
		_, err := db.Exec(`CREATE TABLE workspaces (id TEXT PRIMARY KEY); INSERT INTO workspaces VALUES ('dedie'), ('partage')`)
		return err
	})
	cm := &connectionManager{config: &config.Config{Database: config.DatabaseConfig{User: u.User.Username(), Password: mdp, Host: u.Hostname(), Port: port,
		Prefix: prefixe, SSLMode: "disable"}}, systemDB: system, maxConnections: 20, maxConnectionsPerDB: 2, workspacePools: map[string]*sql.DB{}, poolAccessTimes: map[string]time.Time{}}
	existe := func(ws string) (oui bool) {
		require.NoError(t, system.QueryRow(`SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)`, prefixe+"_ws_"+ws).Scan(&oui))
		return oui
	}
	t.Cleanup(func() {
		for _, db := range cm.workspacePools {
			_ = db.Close()
		}
		for _, ws := range []string{"dedie", "partage"} {
			_, _ = system.Exec(`DROP DATABASE IF EXISTS ` + prefixe + `_ws_` + ws + ` WITH (FORCE)`)
		}
	})
	ctx := context.Background()

	require.NoError(t, VeridianRequireDedicated(ctx, system, "partage"), "version d'avant la table de placement : rien à refuser")
	for _, q := range sharedspace.Statements {
		_, err := system.Exec(q)
		require.NoError(t, err)
	}
	require.NoError(t, VeridianRequireDedicated(ctx, system, ""), "personne dans la base partagée : l'application démarre")
	require.NoError(t, sharedspace.Born(ctx, system, "partage"))

	_, err = cm.GetWorkspaceConnection(ctx, "partage")
	require.ErrorIs(t, err, ErrSharedNotConfigured)
	require.False(t, existe("partage"), "aucune base vide n'est née")
	require.ErrorIs(t, VeridianRequireDedicated(ctx, system, ""), ErrSharedNotConfigured, "l'application ne démarre pas")

	db, err := cm.GetWorkspaceConnection(ctx, "dedie")
	require.NoError(t, err)
	require.NoError(t, db.PingContext(ctx))
	require.True(t, existe("dedie"))
	t.Setenv(sharedDBEnv, "notifuse_partagee")
	require.NoError(t, VeridianRequireDedicated(ctx, system, "partage"), "base branchée : le placement est lu à chaque connexion")
}

// Qui naît dans la base partagée. Une liste mal saisie n'ouvre jamais à tous : seul « on » le fait.
func TestVeridianSharedNew(t *testing.T) {
	for _, c := range []struct {
		reglage, espace string
		attendu         bool
	}{
		{"", "client", false}, {"on", "client", true}, {"on", "", false}, {" on ", "client", true},
		{"essai-prod", "essai-prod", true}, {"essai-prod", "essai-prod2", false}, {"essai-prod", "client", false},
		{"tst*, essai-prod", "tst42", true}, {"tst*, essai-prod", "essai-prod", true}, {"tst*", "atst", false},
		{"*", "client", false}, {",", "client", false}, {"off", "client", false}, {"true", "client", false},
	} {
		t.Setenv(sharedDBEnv, "notifuse_partagee")
		t.Setenv(sharedNewEnv, c.reglage)
		if got := VeridianSharedNew(c.espace); got != c.attendu {
			t.Errorf("réglage %q, espace %q : %t, attendu %t", c.reglage, c.espace, got, c.attendu)
		}
	}
	t.Setenv(sharedDBEnv, "")
	t.Setenv(sharedNewEnv, "on")
	if VeridianSharedNew("client") {
		t.Error("base partagée débranchée : personne n'y naît")
	}
}

package database

import (
	"testing"

	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/stretchr/testify/require"
)

// Le pool rendu aux dépôts porte l'espace demandé quand l'interrupteur est posé, et reste nu sinon.
func TestOpenWorkspacePool_PoseLEspaceSeulementSiDemande(t *testing.T) {
	dsn := testpg.DSN(t)
	lire := func() (ws string) {
		db, err := openWorkspacePool(dsn, "espace-a")
		require.NoError(t, err)
		defer db.Close()
		x, err := db.Begin() // un ROLLBACK ne le retire pas : il est né avec la connexion
		require.NoError(t, err)
		require.NoError(t, x.Rollback())
		require.NoError(t, db.QueryRow(`SELECT COALESCE(current_setting('app.workspace_id', true), '') WHERE $1 = 1`, 1).Scan(&ws))
		return ws
	}
	t.Setenv(tenantContextEnv, "on")
	require.Equal(t, "espace-a", lire())
	t.Setenv(tenantContextEnv, "")
	require.Empty(t, lire())
}

// Un identifiant qui sortirait de la chaîne SQL est refusé avant toute connexion.
func TestOpenWorkspacePool_RefuseUnIdentifiantDouteux(t *testing.T) {
	t.Setenv(tenantContextEnv, "on")
	_, err := openWorkspacePool("postgres://x@127.0.0.1:1/x?sslmode=disable", "a'; DROP TABLE contacts; --")
	require.Error(t, err)
}

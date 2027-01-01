package boot_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// fermerRole joue ce que scripts/base-partagee/creer.sql joue en administrateur : PUBLIC perd ces droits, le propriétaire les garde.
func fermerRole(t *testing.T, admin *sql.DB, owner string) {
	t.Helper()
	var base string
	require.NoError(t, admin.QueryRow(`SELECT current_database()`).Scan(&base))
	r, err := admin.Query(`SELECT oid::regprocedure::text FROM pg_proc WHERE pronamespace = 'pg_catalog'::regnamespace AND proname = ANY($1)`, pq.Array(sharedschema.FonctionsFermees))
	require.NoError(t, err)
	stmts := []string{`REVOKE ALL ON DATABASE ` + pq.QuoteIdentifier(base) + ` FROM PUBLIC`, `GRANT CONNECT ON DATABASE ` + pq.QuoteIdentifier(base) + ` TO PUBLIC`,
		`REVOKE CREATE ON SCHEMA public FROM PUBLIC`, `REVOKE USAGE ON LANGUAGE plpgsql FROM PUBLIC`, `GRANT USAGE ON LANGUAGE plpgsql TO ` + owner}
	for r.Next() {
		var f string
		require.NoError(t, r.Scan(&f))
		stmts = append(stmts, `REVOKE EXECUTE ON FUNCTION `+f+` FROM PUBLIC`, `GRANT EXECUTE ON FUNCTION `+f+` TO `+owner)
	}
	require.NoError(t, r.Err())
	require.NoError(t, r.Close())
	for _, q := range stmts {
		_, err := admin.Exec(q)
		require.NoError(t, err, q)
	}
}

// Le second verrou, sans la porte : le rôle applicatif branché en direct ne peut appeler ni set_config ni DO. Un rôle resté ouvert est refusé.
func TestRoleFerme(t *testing.T) {
	ctx := context.Background()
	admin := testpg.System(t, func(*sql.DB) error { return nil })
	n := time.Now().UnixNano()
	owner, app := fmt.Sprintf("proprio_f%d", n), fmt.Sprintf("appli_f%d", n)
	for _, q := range []string{`CREATE ROLE ` + owner, `CREATE ROLE ` + app} {
		_, err := admin.Exec(q)
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(`DROP OWNED BY ` + owner + `, ` + app)
		_, _ = admin.Exec(`DROP ROLE ` + owner + `, ` + app)
	})
	err := sharedschema.RoleFerme(ctx, admin, app)
	require.ErrorContains(t, err, "set_config")
	require.ErrorContains(t, err, "langage plpgsql")
	require.ErrorContains(t, err, "tables temporaires")
	fermerRole(t, admin, owner)
	require.NoError(t, sharedschema.RoleFerme(ctx, admin, app))

	c, err := admin.Conn(ctx)
	require.NoError(t, err)
	defer c.Close()
	jouer := func(role, q string) error {
		_, err := c.ExecContext(ctx, `SET ROLE `+role)
		require.NoError(t, err)
		defer func() { _, _ = c.ExecContext(ctx, `RESET ROLE`) }()
		_, err = c.ExecContext(ctx, q)
		return err
	}
	for _, q := range []string{`SELECT set_config('app.workspace_id', 'b', false)`, `DO $$ BEGIN NULL; END $$`, `CREATE TEMP TABLE x (a INT)`,
		`SELECT query_to_xml('SELECT 1', true, true, '')`} {
		require.ErrorContains(t, jouer(app, q), "permission denied", q)
	}
	require.NoError(t, jouer(owner, `SELECT set_config('app.workspace_id', 'b', false)`), "le propriétaire migre la base")
	require.NoError(t, jouer(owner, `DO $$ BEGIN NULL; END $$`))
	// Un seul droit rendu suffit à le refuser de nouveau.
	_, err = admin.Exec(`GRANT EXECUTE ON FUNCTION set_config(text, text, boolean) TO ` + app)
	require.NoError(t, err)
	require.ErrorContains(t, sharedschema.RoleFerme(ctx, admin, app), "set_config")
}

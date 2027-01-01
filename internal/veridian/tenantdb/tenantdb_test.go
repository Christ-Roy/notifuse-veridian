package tenantdb

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/Notifuse/notifuse/pkg/pgdial"
	"github.com/stretchr/testify/require"
)

const readCtx = `SELECT COALESCE(NULLIF(current_setting('app.workspace_id', true), ''), '<vide>')`

func count(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(q, args...).Scan(&n))
	return n
}

// Base dédiée : la connexion naît avec son espace, et le garde après une erreur, un COMMIT ou un ROLLBACK.
func TestWithContext_LaConnexionNaitAvecSonEspace(t *testing.T) {
	dsn, err := WithContext(testpg.DSN(t), "espace-a")
	require.NoError(t, err)
	db, err := pgdial.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	for nom, f := range map[string]func(){
		"rien":     func() {},
		"erreur":   func() { _, _ = db.Exec(`SELECT 1/0`) },
		"commit":   func() { x, _ := db.Begin(); _, _ = x.Exec(`SELECT 1`); _ = x.Commit() },
		"rollback": func() { x, _ := db.Begin(); _, _ = x.Exec(`SELECT 1`); _ = x.Rollback() },
	} {
		f()
		var v string
		require.NoError(t, db.QueryRow(readCtx).Scan(&v), nom)
		require.Equal(t, "espace-a", v, nom)
	}
}

func TestWithContext_FormeDuDSN(t *testing.T) {
	for in, want := range map[string]string{
		"postgres://u@h/b":                   "postgres://u@h/b?app.workspace_id=a",
		"postgres://u@h/b?sslmode=verify-ca": "postgres://u@h/b?sslmode=verify-ca&app.workspace_id=a",
	} {
		got, err := WithContext(in, "a")
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

func TestIdentifiantRefuse(t *testing.T) {
	p := &Pool{}
	for _, id := range []string{"", "a'b", "a b", "a;b", "a&b", "a%27", strings.Repeat("x", 65), "é"} {
		_, err := WithContext("postgres://h/b", id)
		require.Error(t, err, id)
		_, err = p.Workspace(id)
		require.Error(t, err, id)
	}
	_, err := WithContext("postgres://h/b", "asd-prod_2")
	require.NoError(t, err)
}

package birth

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// Vraie base : l'espace né maintenant reçoit le réglage, un choix écrit tient, les autres espaces ne bougent pas.
func TestDefaults(t *testing.T) {
	ctx := context.Background()
	db := testpg.System(t, func(db *sql.DB) error { return database.InitializeDatabase(db, "") })
	for id, settings := range map[string]string{"neuf": `{"timezone":"UTC"}`, "choisi": `{"veridian_thread_followups":false}`, "ancien": `{"timezone":"Europe/Paris"}`} {
		_, err := db.Exec(`INSERT INTO workspaces (id,name,settings,created_at,updated_at) VALUES ($1,$1,$2,NOW(),NOW())`, id, settings)
		require.NoError(t, err)
	}
	require.NoError(t, Defaults(ctx, db, "neuf"))
	require.NoError(t, Defaults(ctx, db, "choisi"))
	require.NoError(t, Defaults(ctx, db, "absent"))
	lire := func(id string) string {
		var s string
		require.NoError(t, db.QueryRow(`SELECT settings::text FROM workspaces WHERE id=$1`, id).Scan(&s))
		return s
	}
	require.JSONEq(t, `{"timezone":"UTC","veridian_thread_followups":true}`, lire("neuf"))
	require.JSONEq(t, `{"veridian_thread_followups":false}`, lire("choisi"))
	require.JSONEq(t, `{"timezone":"Europe/Paris"}`, lire("ancien"))
}

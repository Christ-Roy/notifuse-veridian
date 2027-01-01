package tachespermanentes

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/Notifuse/notifuse/pkg/logger"
)

func base(t *testing.T) *sql.DB {
	t.Helper()
	return testpg.System(t, func(db *sql.DB) error {
		for _, q := range schema.TableDefinitions {
			if strings.Contains(q, "CREATE TABLE IF NOT EXISTS tasks") {
				_, err := db.Exec(q)
				return err
			}
		}
		return sql.ErrNoRows
	})
}

func tache(t *testing.T, db *sql.DB, n, ws, typ, statut, age string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO tasks (id, workspace_id, type, status, created_at, updated_at, retry_count)
		VALUES (('00000000-0000-0000-0000-00000000000' || $1)::uuid, $2, $3, $4, now() AT TIME ZONE 'utc', (now() AT TIME ZONE 'utc') - $5::interval, 4)`, n, ws, typ, statut, age)
	require.NoError(t, err)
}

func lire(t *testing.T, db *sql.DB, n string) (statut string, essais int, dans sql.NullFloat64) {
	t.Helper()
	require.NoError(t, db.QueryRow(`SELECT status, retry_count, extract(epoch FROM next_run_after - (now() AT TIME ZONE 'utc'))::float
		FROM tasks WHERE id = ('00000000-0000-0000-0000-00000000000' || $1)::uuid`, n).Scan(&statut, &essais, &dans))
	return
}

func TestRelever(t *testing.T) {
	db := base(t)
	tache(t, db, "1", "ws1", "process_contact_segment_queue", "failed", "50 days")
	tache(t, db, "2", "ws2", "check_segment_recompute", "failed", "40 days")
	tache(t, db, "3", "ws3", "send_broadcast", "failed", "40 days")                 // une campagne a une fin : jamais relancée
	tache(t, db, "4", "ws4", "process_contact_segment_queue", "failed", "1 minute") // vient d'échouer : attend
	tache(t, db, "5", "ws5", "process_contact_segment_queue", "running", "40 days") // tourne : intacte

	relevees, err := Relever(context.Background(), db)
	require.NoError(t, err)
	require.ElementsMatch(t, []Relevee{{"ws1", "process_contact_segment_queue"}, {"ws2", "check_segment_recompute"}}, relevees)

	s, essais, dans := lire(t, db, "1")
	require.Equal(t, "pending", s)
	require.Zero(t, essais)
	require.InDelta(t, 0, dans.Float64, 20, "la plus ancienne repart tout de suite")
	_, _, dans = lire(t, db, "2")
	require.InDelta(t, ecart.Seconds(), dans.Float64, 20, "la suivante repart deux minutes après")
	for n, attendu := range map[string]string{"3": "failed", "4": "failed", "5": "running"} {
		s, essais, _ = lire(t, db, n)
		require.Equal(t, attendu, s, "tâche %s", n)
		require.Equal(t, 4, essais, "tâche %s", n)
	}

	encore, err := Relever(context.Background(), db)
	require.NoError(t, err)
	require.Empty(t, encore)
}

// Seul l'exemplaire qui mène relève ; et la boucle relève d'elle-même.
func TestVeilleur_Run(t *testing.T) {
	db := base(t)
	tache(t, db, "1", "ws1", "process_contact_segment_queue", "failed", "50 days")

	(&Veilleur{DB: db, Leads: func() bool { return false }, Log: logger.NewLogger()}).Tour(context.Background())
	s, _, _ := lire(t, db, "1")
	require.Equal(t, "failed", s, "un exemplaire qui ne mène pas ne touche à rien")

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go (&Veilleur{DB: db, Leads: func() bool { return true }, Log: logger.NewLogger(), Every: 20 * time.Millisecond}).Run(ctx)
	require.Eventually(t, func() bool { s, _, _ := lire(t, db, "1"); return s == "pending" }, 5*time.Second, 20*time.Millisecond)
}

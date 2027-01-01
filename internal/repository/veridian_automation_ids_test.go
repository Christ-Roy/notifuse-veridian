package repository

import (
	"context"
	"database/sql"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/stretchr/testify/require"
)

// Sur une vraie base : un identifiant hors format n'atteint pas PostgreSQL, un identifiant ordinaire retire bien son déclencheur.
func TestVeridianAutomationIDs_SurUneVraieBase(t *testing.T) {
	db := testpg.System(t, func(db *sql.DB) error {
		_, err := db.Exec(`CREATE TABLE contact_timeline (id INT);
			CREATE FUNCTION automation_trigger_seqj0() RETURNS TRIGGER LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END';
			CREATE TRIGGER automation_trigger_seqj0 AFTER INSERT ON contact_timeline FOR EACH ROW EXECUTE FUNCTION automation_trigger_seqj0()`)
		return err
	})
	ctx := context.Background()
	r := &AutomationRepository{}
	err := r.dropAutomationTrigger(ctx, db, `x ON contact_timeline; CREATE TABLE temoin (a INT); DROP TRIGGER IF EXISTS y`)
	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM pg_class WHERE relname = 'temoin'`).Scan(&n))
	require.Zero(t, n, "un identifiant hors format ne part pas")
	require.ErrorIs(t, err, domain.ErrVeridianIDFormat)
	require.NoError(t, r.dropAutomationTrigger(ctx, db, "SEQ-j0"))
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM pg_trigger WHERE tgname = 'automation_trigger_seqj0'`).Scan(&n))
	require.Zero(t, n)
}

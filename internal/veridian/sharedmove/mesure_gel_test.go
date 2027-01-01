package sharedmove

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/stretchr/testify/require"
)

// Mesure : surcoût du déclencheur de gel sur 10 000 insertions d'une ligne (une instruction chacune).
// Seuil du coordinateur : on s'arrête si le surcoût dépasse 5 % ou 50 µs par écriture.
func TestMesureCoutGelParInsertion(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	const n = 10000
	const ws = "mesure-gel"

	inserer := func(db *sql.DB, phase string) time.Duration {
		start := time.Now()
		for i := 0; i < n; i++ {
			_, err := db.ExecContext(ctx, `INSERT INTO veridian_mail_message (id, direction, kind, thread_id, occurred_at, workspace_id)
				VALUES ($1, 'out', 'sent', $2, now(), $3)`, fmt.Sprintf("%s-%d", phase, i), "fil-"+phase, ws)
			require.NoError(t, err)
		}
		return time.Since(start)
	}
	db, err := m.pool.Workspace(ws)
	require.NoError(t, err)

	avec := inserer(db, "avec1")
	// Sans déclencheur : on le retire de la seule table mesurée, on mesure, puis on le repose par le même chemin.
	_, err = m.admin.ExecContext(ctx, `DROP TRIGGER veridian_gel_veridian_mail_message ON veridian_mail_message`)
	require.NoError(t, err)
	sans := inserer(db, "sans")
	require.NoError(t, sharedschema.InstallGel(ctx, m.admin, m.app))
	avec2 := inserer(db, "avec2")

	moy := func(d time.Duration) float64 { return float64(d.Microseconds()) / n }
	avecMoy := (moy(avec) + moy(avec2)) / 2
	surcout := avecMoy - moy(sans)
	pct := 100 * surcout / moy(sans)
	t.Logf("10 000 insertions, une ligne chacune : sans gel %.1f µs, avec gel %.1f µs (avec1 %.1f, avec2 %.1f), surcoût %.1f µs soit %.1f %%",
		moy(sans), avecMoy, moy(avec), moy(avec2), surcout, pct)
	if pct > 5 || surcout > 50 {
		t.Errorf("seuil dépassé : surcoût %.1f µs (%.1f %%) ; seuil 50 µs ou 5 %%", surcout, pct)
	}
}

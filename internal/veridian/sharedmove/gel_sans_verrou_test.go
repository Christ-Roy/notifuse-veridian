package sharedmove

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// installerVariante pose le corps sans verrou du déclencheur, et rend la fonction de restauration (définition d'origine).
func installerVariante(t *testing.T, m *monde) func() {
	t.Helper()
	ctx := context.Background()
	var origine string
	require.NoError(t, m.admin.QueryRowContext(ctx, `SELECT pg_get_functiondef('veridian_gel_controle'::regproc)`).Scan(&origine))
	_, err := m.admin.ExecContext(ctx, gelControleSansVerrou)
	require.NoError(t, err)
	return func() {
		_, err := m.admin.ExecContext(context.Background(), origine)
		require.NoError(t, err)
	}
}

// ecritureLente : une transaction qui a PASSÉ le contrôle du déclencheur (BEFORE STATEMENT) puis attend dans la source de son
// INSERT ... SELECT. Elle n'a pas encore de xid. Le gel ne doit finir qu'après sa validation.
func ecritureLente(t *testing.T, m *monde, ws, id string, attente time.Duration) <-chan error {
	t.Helper()
	ctx := context.Background()
	done := make(chan error, 1)
	go func() {
		tx, err := m.admin.BeginTx(ctx, nil)
		if err != nil {
			done <- err
			return
		}
		if _, err := tx.ExecContext(ctx, `SELECT set_config('app.workspace_id', $1, true)`, ws); err != nil {
			_ = tx.Rollback()
			done <- err
			return
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO veridian_mail_message (id, direction, kind, thread_id, occurred_at, workspace_id)
			SELECT $2, 'out', 'sent', 'fil-lent', now(), $1 FROM pg_sleep($3)`, ws, id, attente.Seconds()); err != nil {
			_ = tx.Rollback()
			done <- err
			return
		}
		done <- tx.Commit()
	}()
	return done
}

// Une écriture qui a passé le contrôle avant le gel finit ; le gel attend sa validation. Une écriture après le gel échoue.
func TestGelSansVerrouEcritureAvantLeGel(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	restaurer := installerVariante(t, m)
	defer restaurer()
	const ws = "sansverrou"

	ecriture := ecritureLente(t, m, ws, "avant-1", 3*time.Second)
	time.Sleep(1 * time.Second) // l'écriture a passé le contrôle et attend dans pg_sleep

	debut := time.Now()
	require.NoError(t, PoserGelSansVerrou(ctx, m.admin, ws, "outil-avant", 30*time.Second))
	attendu := time.Since(debut)
	require.NoError(t, <-ecriture)
	require.GreaterOrEqual(t, attendu.Seconds(), 1.5, "le gel a attendu la fin de l'écriture déjà en cours (%v)", attendu)
	require.True(t, gelPose(t, m, ws))

	var n int
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message WHERE id = 'avant-1'`).Scan(&n))
	require.Equal(t, 1, n, "l'écriture commencée avant le gel est dans la base")

	apres, err := m.admin.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = apres.Rollback() }()
	_, err = apres.ExecContext(ctx, `SELECT set_config('app.workspace_id', $1, true)`, ws)
	require.NoError(t, err)
	_, err = apres.ExecContext(ctx, `INSERT INTO veridian_mail_message (id, direction, kind, thread_id, occurred_at, workspace_id)
		VALUES ('apres-1', 'out', 'sent', 'fil-apres', now(), $1)`, ws)
	require.True(t, EstGele(err), "une écriture après le gel est refusée (25006) : %v", err)
	require.NoError(t, LeverGelShared(ctx, m.admin, ws))
}

// ROUGE attendu : la même attente, mais sur les backend_xid. L'écriture lente n'a pas encore de xid : le gel finit trop tôt.
func TestGelAttenteXidRatueLEcritureLente(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	restaurer := installerVariante(t, m)
	defer restaurer()
	const ws = "attentexid"
	const xids = `SELECT COALESCE(array_agg(a.pid::text), '{}') FROM pg_stat_activity a
		WHERE a.backend_xid IS NOT NULL AND a.datname = current_database() AND a.pid <> pg_backend_pid()`
	const xidsEncore = `SELECT COUNT(*) FROM pg_stat_activity WHERE pid::text = ANY($1) AND backend_xid IS NOT NULL`

	ecriture := ecritureLente(t, m, ws, "ratee-1", 3*time.Second)
	time.Sleep(1 * time.Second)
	debut := time.Now()
	require.NoError(t, poserGelAttente(ctx, m.admin, ws, "outil-xid", 30*time.Second, xids, xidsEncore))
	attendu := time.Since(debut)
	require.NoError(t, <-ecriture)
	require.GreaterOrEqual(t, attendu.Seconds(), 1.5, "le gel doit attendre l'écriture lente, pas seulement les xid (attendu %v)", attendu)
	require.NoError(t, LeverGelShared(ctx, m.admin, ws))
}

// Délai borné : une transaction qui ne finit pas fait rendre ErrGelInstable, et le gel posé est retiré.
func TestGelSansVerrouDelaiBorne(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	restaurer := installerVariante(t, m)
	defer restaurer()
	const ws = "delaigel"
	ecriture := ecritureLente(t, m, ws, "longue-1", 6*time.Second)
	time.Sleep(1 * time.Second)
	err := PoserGelSansVerrou(ctx, m.admin, ws, "outil-delai", time.Second)
	require.ErrorIs(t, err, ErrGelInstable)
	require.False(t, gelPose(t, m, ws), "au dépassement, le gel posé est retiré")
	require.NoError(t, <-ecriture)
}

// Mesure de la variante : temps du seul déclencheur, même protocole que la mesure à verrou.
func TestMesureCoutGelSansVerrou(t *testing.T) {
	m := monter(t)
	restaurer := installerVariante(t, m)
	defer restaurer()
	mediane, p95 := mesureDeclencheur(t, m, "sansverrou-mesure")
	t.Logf("VARIANTE SANS VERROU, déclencheur seul, 100 insertions après chauffe : médiane %.1f µs, 95e centile %.1f µs", mediane, p95)
	if mediane > 50 {
		t.Errorf("seuil dépassé : médiane %.1f µs", mediane)
	}
}

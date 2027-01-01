package sharedmove

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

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
		if err := poserEspace(ctx, tx, ws); err != nil {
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
	const ws = "sansverrou"

	ecriture := ecritureLente(t, m, ws, "avant-1", 3*time.Second)
	time.Sleep(1 * time.Second) // l'écriture a passé le contrôle et attend dans pg_sleep

	debut := time.Now()
	require.NoError(t, PoserGelShared(ctx, m.admin, ws, "outil-avant"))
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
	err = poserEspace(ctx, apres, ws)
	require.NoError(t, err)
	_, err = apres.ExecContext(ctx, `INSERT INTO veridian_mail_message (id, direction, kind, thread_id, occurred_at, workspace_id)
		VALUES ('apres-1', 'out', 'sent', 'fil-apres', now(), $1)`, ws)
	require.True(t, EstGele(err), "une écriture après le gel est refusée (25006) : %v", err)
	require.NoError(t, LeverGelShared(ctx, m.admin, ws))
}

// Contre-épreuve : la méthode REJETÉE (attendre les backend_xid) rend trop tôt devant une écriture lente, qui n'a pas
// encore de xid. La méthode retenue (attendreTransactions, sur les virtualxid ouverts) attend la même écriture. Si quelqu'un
// revient à la méthode rejetée, la première assertion rougit.
func TestGelContreEpreuveAttenteXid(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	const xids = `SELECT COALESCE(array_agg(a.pid::text), '{}') FROM pg_stat_activity a
		WHERE a.backend_xid IS NOT NULL AND a.datname = current_database() AND a.pid <> pg_backend_pid()`
	const xidsEncore = `SELECT COUNT(*) FROM pg_stat_activity WHERE pid::text = ANY($1) AND backend_xid IS NOT NULL`

	// 1. Méthode rejetée : elle ne voit pas l'écriture lente, elle rend avant sa fin.
	const wsA = "contrexid-a"
	ecritureA := ecritureLente(t, m, wsA, "lente-a", 3*time.Second)
	time.Sleep(1 * time.Second)
	_, err := m.admin.ExecContext(ctx, `INSERT INTO `+GelTableShared+` (workspace_id, outil) VALUES ($1, 'outil-xid')`, wsA)
	require.NoError(t, err)
	debut := time.Now()
	require.NoError(t, attendreSelon(ctx, m.admin, 30*time.Second, xids, xidsEncore))
	rejetee := time.Since(debut)
	require.Less(t, rejetee.Seconds(), 1.0, "l'attente par xid rend trop tôt : l'écriture lente n'a pas de xid (%v)", rejetee)
	require.NoError(t, <-ecritureA, "l'écriture lente finit APRÈS le gel : c'est la ligne perdue que la méthode rejetée laisse passer")
	require.NoError(t, LeverGelShared(ctx, m.admin, wsA))

	// 2. Méthode retenue, même situation : elle attend l'écriture lente jusqu'à sa validation.
	const wsB = "contrexid-b"
	ecritureB := ecritureLente(t, m, wsB, "lente-b", 3*time.Second)
	time.Sleep(1 * time.Second)
	_, err = m.admin.ExecContext(ctx, `INSERT INTO `+GelTableShared+` (workspace_id, outil) VALUES ($1, 'outil-virtuel')`, wsB)
	require.NoError(t, err)
	debut = time.Now()
	require.NoError(t, attendreTransactions(ctx, m.admin, 30*time.Second))
	retenue := time.Since(debut)
	require.GreaterOrEqual(t, retenue.Seconds(), 1.5, "l'attente par virtualxid attend l'écriture lente (%v)", retenue)
	require.NoError(t, <-ecritureB, "la lente est validée avant que le gel ne rende la main")
	require.NoError(t, LeverGelShared(ctx, m.admin, wsB))
}

// Délai borné : une transaction qui ne finit pas fait rendre ErrGelInstable, et le gel posé est retiré.
func TestGelSansVerrouDelaiBorne(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	const ws = "delaigel"
	ecriture := ecritureLente(t, m, ws, "longue-1", 6*time.Second)
	time.Sleep(1 * time.Second)
	err := tenterGelShared(ctx, m.admin, ws, "outil-delai", time.Second)
	require.ErrorIs(t, err, ErrGelInstable)
	require.False(t, gelPose(t, m, ws), "au dépassement, le gel posé est retiré")
	require.NoError(t, <-ecriture)
}

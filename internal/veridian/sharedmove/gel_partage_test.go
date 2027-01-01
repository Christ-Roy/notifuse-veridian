package sharedmove

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Gel d'un espace dans la base partagée : une écriture de l'espace gelé est refusée (25006), un voisin écrit, le gel
// attend une écriture en cours et ne laisse rien passer après lui, et chaque table d'espace porte son déclencheur.
func TestGelPartageRefuseLEspaceGele(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	require.NoError(t, InstallerGelShared(ctx, m.admin, m.deplace))
	manque, err := TablesSansGel(ctx, m.admin)
	require.NoError(t, err)
	require.Empty(t, manque, "chaque table d'espace porte son déclencheur de gel")

	gele, err := m.pool.Workspace("gele")
	require.NoError(t, err)
	voisin, err := m.pool.Workspace("voisin")
	require.NoError(t, err)
	require.NoError(t, insereMessage(gele, "gele", "avant-gel"))
	require.NoError(t, PoserGelShared(ctx, m.admin, "gele", "ramener-test"))

	err = insereMessage(gele, "gele", "pendant-gel")
	require.Error(t, err)
	require.True(t, EstGele(err), "refus par le gel (25006) : %v", err)
	require.NoError(t, insereMessage(voisin, "voisin", "voisin-ok"), "l'espace voisin écrit")

	require.NoError(t, LeverGelShared(ctx, m.admin, "gele"))
	require.NoError(t, insereMessage(gele, "gele", "apres-levee"), "levé : l'espace écrit à nouveau")
}

// Une écriture commencée AVANT le gel finit (le gel attend son COMMIT) ; une écriture qui démarre après ne passe jamais.
func TestGelPartageAttendLesEcrituresEnCours(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	require.NoError(t, InstallerGelShared(ctx, m.admin, m.deplace))
	en, err := m.pool.Workspace("encours")
	require.NoError(t, err)
	tx, err := en.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `INSERT INTO veridian_mail_message (id, direction, kind, thread_id, occurred_at, workspace_id) VALUES ('en-cours', 'out', 'sent', 'f', now(), 'encours')`)
	require.NoError(t, err)

	fini := make(chan error, 1)
	go func() { fini <- PoserGelShared(ctx, m.admin, "encours", "ramener-test") }()
	select {
	case <-fini:
		t.Fatal("le gel ne doit pas passer tant que l'écriture en cours n'est pas finie")
	case <-time.After(1500 * time.Millisecond):
	}
	require.NoError(t, tx.Commit())
	require.NoError(t, <-fini, "le gel passe après le COMMIT de l'écriture en cours")

	err = insereMessage(en, "encours", "apres-gel")
	require.True(t, EstGele(err), "après le gel, l'écriture est refusée")
	var n int64
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message WHERE workspace_id = 'encours'`).Scan(&n))
	require.Equal(t, int64(1), n, "seule l'écriture commencée avant le gel est là")
}

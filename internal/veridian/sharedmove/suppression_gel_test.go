package sharedmove

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/stretchr/testify/require"
)

// Un espace gelé ne s'efface pas (ErrEspaceGele, rien n'est touché). Le propriétaire lève le gel d'un espace marqué
// supprimé seulement ; ensuite l'effacement part entièrement, ligne de gel comprise.
func TestEspaceSupprimePendantLeGel(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	const ws = "supgel"

	tx, err := m.admin.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `SELECT set_config('app.workspace_id', $1, true)`, ws)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `INSERT INTO veridian_mail_message (id, direction, kind, thread_id, occurred_at, workspace_id)
		VALUES ('sup-1', 'out', 'sent', 'fil-sup', now(), $1)`, ws)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	_, err = m.sys.ExecContext(ctx, `INSERT INTO veridian_espace_partage (workspace_id) VALUES ($1)`, ws)
	require.NoError(t, err)

	require.NoError(t, PoserGelShared(ctx, m.admin, ws, "outil-sup"))
	require.True(t, gelPose(t, m, ws))

	// Effacement pendant le gel : refusé, et dit pourquoi ; rien n'est retiré.
	effacer := func() error {
		tx, err := m.admin.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		_, err = tx.ExecContext(ctx, `SELECT set_config('app.workspace_id', $1, true)`, ws)
		require.NoError(t, err)
		if _, err = sharedschema.Delete(ctx, tx, ws); err != nil {
			return err
		}
		return tx.Commit()
	}
	require.ErrorIs(t, effacer(), sharedschema.ErrEspaceGele)
	require.True(t, gelPose(t, m, ws), "le refus ne retire pas le gel")

	// Le propriétaire ne lève le gel que d'un espace marqué supprimé.
	require.Error(t, LeverGelEffacement(ctx, m.admin, m.sys, ws), "espace non marqué : gel gardé")
	require.True(t, gelPose(t, m, ws))
	_, err = m.sys.ExecContext(ctx, `UPDATE veridian_espace_partage SET etat = 'efface', efface_le = now() WHERE workspace_id = $1`, ws)
	require.NoError(t, err)
	require.NoError(t, LeverGelEffacement(ctx, m.admin, m.sys, ws))
	require.False(t, gelPose(t, m, ws))

	require.NoError(t, effacer(), "un espace marqué et dégelé s'efface")
	var n int
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message WHERE workspace_id = $1`, ws).Scan(&n))
	require.Zero(t, n, "aucune ligne de l'espace ne reste")

	tables, err := Catalogue(ctx, m.admin)
	require.NoError(t, err)
	for _, tb := range tables {
		require.NotEqual(t, sharedschema.GelTable, tb.Name, "la table de gel n'est pas une table de données")
	}
}

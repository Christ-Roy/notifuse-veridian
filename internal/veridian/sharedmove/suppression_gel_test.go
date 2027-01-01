package sharedmove

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/stretchr/testify/require"
)

// Un espace supprimé PENDANT qu'une ligne de gel existe s'efface entièrement, ligne de gel comprise, par le propriétaire.
// Rouge sur le code courant : le gel refuse l'effacement des lignes, l'espace ne part pas.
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

	require.NoError(t, PoserGelShared(ctx, m.admin, ws, "outil-sup"))
	require.True(t, gelPose(t, m, ws))

	tx, err = m.admin.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `SELECT set_config('app.workspace_id', $1, true)`, ws)
	require.NoError(t, err)
	_, err = sharedschema.Delete(ctx, tx, ws)
	require.NoError(t, err, "un espace gelé se supprime entièrement")
	require.NoError(t, tx.Commit())

	require.False(t, gelPose(t, m, ws), "la ligne de gel part avec l'espace")
	var n int
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message WHERE workspace_id = $1`, ws).Scan(&n))
	require.Zero(t, n, "aucune ligne de l'espace ne reste")

	tables, err := Catalogue(ctx, m.admin)
	require.NoError(t, err)
	for _, tb := range tables {
		require.NotEqual(t, sharedschema.GelTable, tb.Name, "la table de gel n'est pas une table de données")
	}
}

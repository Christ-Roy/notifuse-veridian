package boot_test

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/internal/veridian/sharedmove"
	"github.com/stretchr/testify/require"
)

// Le déclencheur de gel avec le rôle applicatif FERMÉ (comme en production) : l'écriture d'un espace gelé est refusée (25006),
// celle d'un espace libre passe, et la levée du gel rend l'écriture possible. Le rôle n'a ni set_config ni plpgsql direct.
func TestGelAvecRoleFerme(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	m.naitre(t, "ferme-a")
	m.naitre(t, "ferme-b")
	_, err := m.admin.ExecContext(ctx, `INSERT INTO veridian_espace_gel (workspace_id, outil) VALUES ('ferme-a', 'essai-ferme')`)
	require.NoError(t, err)

	ecrire := func(ws, id string) error {
		db, err := m.espace.GetConnection(ctx, ws)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO veridian_mail_message (id, direction, kind, thread_id, occurred_at, workspace_id)
			VALUES ($1, 'out', 'sent', 'fil-ferme', now(), $2)`, id, ws)
		return err
	}
	require.ErrorContains(t, ecrire("ferme-a", "gel-1"), "gelé", "l'espace gelé refuse l'écriture du rôle fermé")
	require.NoError(t, ecrire("ferme-b", "libre-1"), "l'espace libre écrit")
	require.NoError(t, sharedmove.LeverGelShared(ctx, m.admin, "ferme-a"))
	require.NoError(t, ecrire("ferme-a", "levee-1"), "gel levé : l'écriture passe")
}

package sharedmove

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// ROUGE attendu (la fonction n'existe pas encore : échec de compilation tant qu'elle manque). Un espace vu à zéro ligne par le
// propriétaire n'est jamais un succès : l'outil refuse, au lieu de comparer 0 contre 0 et de basculer un client sur une base vide.
func TestVisibiliteRefuseUnEspaceVide(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	door, err := m.pool.Workspace("vide1")
	require.NoError(t, err)
	_ = door
	err = verifierVisibilite(ctx, m.proprio, m.pool, "vide1", -1)
	require.Error(t, err, "zéro ligne partout : refus, jamais un succès")
}

// Une différence dans UNE seule table suffit à refuser, même si les totaux concordent.
func TestVisibiliteUneSeuleTable(t *testing.T) {
	err := comparerVisibilite("ws", map[string]int64{"contacts": 3, "messages": 5}, map[string]int64{"contacts": 3, "messages": 4}, 8, 7, -1)
	require.ErrorContains(t, err, "messages", "l'écart d'une seule table est nommé")
	err = comparerVisibilite("ws", map[string]int64{"contacts": 3, "messages": 5}, map[string]int64{"contacts": 2, "messages": 6}, 8, 8, -1)
	require.ErrorContains(t, err, "contacts", "totaux égaux, une table diffère : refus")
	require.NoError(t, comparerVisibilite("ws", map[string]int64{"contacts": 3, "messages": 5}, map[string]int64{"contacts": 3, "messages": 5}, 8, 8, 8))
}

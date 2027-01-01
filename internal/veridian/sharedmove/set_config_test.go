package sharedmove

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Le rôle de déplacement n'a PAS le droit d'exécuter set_config (creer.sql le ferme à tous), et la restauration marche
// quand même : l'écriture pose app.workspace_id par SET LOCAL, validé puis cité (poserEspace).
func TestRoleDeplaceSansSetConfigEtRestaurationOK(t *testing.T) {
	m := monter(t)
	var droit bool
	require.NoError(t, m.admin.QueryRow(
		`SELECT has_function_privilege($1, 'pg_catalog.set_config(text,text,boolean)', 'EXECUTE')`, m.deplace).Scan(&droit))
	require.False(t, droit, "le rôle de déplacement ne doit pas pouvoir appeler set_config")

	src := dedie(t)
	ws := "scfg1"
	allerEtNeDansLaPartagee(t, m, src, ws)
	require.True(t, placeEncore(t, m, ws), "l'aller a posé le placement")
	require.EqualValues(t, 1, compteDansPartagee(t, m, ws), "la restauration a écrit la ligne dans la partagée sans set_config")
}

// Un identifiant d'espace hors règle est refusé avant toute requête vers la base partagée.
func TestPoserEspaceRefuseUnIdentifiantHorsRegle(t *testing.T) {
	m := monter(t)
	tx, err := m.admin.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.Error(t, poserEspace(t.Context(), tx, "x'; DROP TABLE y; --"))
	require.Error(t, poserEspace(t.Context(), tx, ""))
}

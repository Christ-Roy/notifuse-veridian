package sharedmove

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
)

// Espace ramené puis supprimé au Hub : sa ligne de placement n'existe plus. L'effacement doit quand même vider la partagée
// (gel levé, lignes, résidu), sans toucher au voisin. Avant le correctif, Erase ne trouvait rien à marquer : known = false.
func TestEffacementRamenePuisSupprimeMarqueLEspace(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "ram1"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())
	_, err := Ramener(ctx, retourDe(t, m, ws, canon, nil))
	require.NoError(t, err)
	require.True(t, residuPresent(t, m, ws), "le retour laisse un résidu")
	require.False(t, placeEncore(t, m, ws), "le retour retire le placement")

	known, err := sharedspace.Erase(ctx, m.sys, ws)
	require.NoError(t, err)
	require.True(t, known, "un espace ramené mais supprimé est marqué : le balayage doit le voir")
}

// Défaut réel : sans le gel d'effacement levé, l'effacement des lignes est refusé et la partagée garde ses lignes.
func TestEffacementRefuseSansLeverLeGel(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "ram2"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())
	_, err := Ramener(ctx, retourDe(t, m, ws, canon, nil))
	require.NoError(t, err)
	_, err = sharedspace.Erase(ctx, m.sys, ws)
	require.NoError(t, err)
	db, err := m.pool.Workspace(ws)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	_, err = sharedschema.Delete(ctx, db, ws)
	require.ErrorIs(t, err, sharedschema.ErrEspaceGele, "le gel tient : la porte ne peut pas effacer")
	require.Positive(t, compteDansPartagee(t, m, ws), "rien n'a été effacé")
}

// Effacement complet : gel levé, lignes effacées, résidu retiré, balayage en deux passes. Le voisin reste intact.
func TestEffacementEspaceRamenePurgeLaPartagee(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "ram3"
	voisin := "ram4"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())
	srcV := dedie(t)
	allerEtNeDansLaPartagee(t, m, srcV, voisin)
	require.NoError(t, srcV.Close())
	_, err := Ramener(ctx, retourDe(t, m, ws, canon, nil))
	require.NoError(t, err)
	require.Positive(t, compteDansPartagee(t, m, ws))

	_, err = sharedspace.Erase(ctx, m.sys, ws)
	require.NoError(t, err)
	effacerDoor := func(ctx context.Context, w string) (int64, error) {
		db, err := m.pool.Workspace(w)
		if err != nil {
			return 0, err
		}
		defer func() { _ = db.Close() }()
		return sharedschema.Delete(ctx, db, w)
	}
	balayage := func(ctx context.Context, w string) (int64, error) {
		return EffacerEspaceSupprime(ctx, m.proprio, m.sys, w, effacerDoor)
	}
	// Passe 1 : les lignes partent, l'espace est marqué « vidé ». Grace : on recule les dates pour la passe suivante.
	_, err = m.sys.ExecContext(ctx, `UPDATE veridian_espace_partage SET efface_le = now() - interval '2 minutes' WHERE workspace_id = $1`, ws)
	require.NoError(t, err)
	_, err = sharedspace.Sweep(ctx, m.sys, balayage)
	require.NoError(t, err)
	require.Zero(t, compteDansPartagee(t, m, ws), "les lignes de l'espace supprimé sont effacées")
	require.False(t, residuPresent(t, m, ws), "le résidu est retiré")
	require.False(t, gelPose(t, m, ws), "le gel d'effacement est levé")

	// Passe 2 : plus rien à effacer, l'identifiant est libéré.
	_, err = m.sys.ExecContext(ctx, `UPDATE veridian_espace_partage SET vide_le = now() - interval '2 minutes' WHERE workspace_id = $1`, ws)
	require.NoError(t, err)
	freed, err := sharedspace.Sweep(ctx, m.sys, balayage)
	require.NoError(t, err)
	require.Contains(t, freed, ws)

	require.EqualValues(t, 1, compteDansPartagee(t, m, voisin), "le voisin est intact")
}

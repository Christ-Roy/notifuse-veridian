package sharedmove

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// compteDansPartagee : les messages de l'espace dans la partagée, vus par le juge (superutilisateur).
func compteDansPartagee(t *testing.T, m *monde, ws string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message WHERE workspace_id = $1`, ws).Scan(&n))
	return n
}

func residuPresent(t *testing.T, m *monde, ws string) bool {
	t.Helper()
	var n int
	require.NoError(t, m.sys.QueryRow(`SELECT COUNT(*) FROM veridian_espace_residu WHERE workspace_id = $1`, ws).Scan(&n))
	return n > 0
}

// Exigence 1 : le retour ne supprime jamais l'ancienne copie. Après la bascule, la partagée garde ses lignes, son gel et son
// résidu ; l'effacement est une commande à part.
func TestRetourNeSupprimePasLAncienneCopie(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "nsup1"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())
	_, err := Ramener(ctx, retourDe(t, m, ws, canon, nil))
	require.NoError(t, err)
	require.False(t, placeEncore(t, m, ws), "basculé")
	require.Equal(t, int64(1), compteDansPartagee(t, m, ws), "la partagée garde ses lignes après la bascule")
	require.True(t, gelPose(t, m, ws), "le gel de la partagée reste")
	require.True(t, residuPresent(t, m, ws), "le résidu marque ce qui reste")
	require.Equal(t, int64(1), compteMessages(t, m, canon), "la nouvelle copie porte les données")
}

// Exigence 1 : l'effacement d'une copie partielle refuse un espace basculé, et ne touche à rien.
func TestEffacementPartielRefuseEspaceBascule(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "nsup2"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())
	_, err := Ramener(ctx, retourDe(t, m, ws, canon, nil))
	require.NoError(t, err)

	require.ErrorIs(t, effacerCopiePartielle(ctx, m.sys, m.admin, ws), ErrEspaceBascule)
	require.Equal(t, int64(1), compteDansPartagee(t, m, ws), "rien n'est effacé d'un espace basculé")
}

// Exigence 1 : NettoyerResidu exige la nouvelle copie : qui ne répond pas, qui est vide ou qui a moins de lignes, refuse.
// Complète, il efface les lignes partagées, le gel et le résidu.
func TestNettoyerResiduExigeLaNouvelleCopie(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "nsup3"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())
	_, err := Ramener(ctx, retourDe(t, m, ws, canon, nil))
	require.NoError(t, err)

	vide, err := creerBaseTest(t, ws)(ctx, "nvide_"+ws)
	require.NoError(t, err)
	defer func() { _ = vide.Close() }()
	require.Error(t, NettoyerResidu(ctx, m.sys, m.admin, ws, vide), "une nouvelle copie vide refuse le nettoyage")
	require.Equal(t, int64(1), compteDansPartagee(t, m, ws), "refus : la partagée reste intacte")
	require.True(t, residuPresent(t, m, ws))

	require.NoError(t, NettoyerResidu(ctx, m.sys, m.admin, ws, ouvrirBase(t, canon)), "la nouvelle copie complète : nettoyage")
	require.Zero(t, compteDansPartagee(t, m, ws), "le nettoyage retire les lignes partagées")
	require.False(t, gelPose(t, m, ws), "et le gel")
	require.False(t, residuPresent(t, m, ws), "et le résidu")
}

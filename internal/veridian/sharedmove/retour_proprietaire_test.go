package sharedmove

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// ROUGE attendu. Le propriétaire de production n'est ni superutilisateur ni BYPASSRLS : la RLS forcée s'applique à lui. Sans
// app.workspace_id il lit zéro ligne, sans erreur. Un retour qui exporte ainsi une base vide et la bascule serait un défaut
// de perte de données : il doit ramener les données ou REFUSER, jamais réussir sur une base vide.
func TestRetourAvecProprietaireDeProduction(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "prop1"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())

	r := retourDe(t, m, ws, canon, nil)
	r.Admin = m.proprio
	_, err := Ramener(ctx, r)
	if err == nil {
		require.Equal(t, int64(1), compteMessages(t, m, canon),
			"un retour réussi ramène les données : une base vide déclarée réussie est une perte de données")
	}
}

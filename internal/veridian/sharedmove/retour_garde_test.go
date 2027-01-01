package sharedmove

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"testing"

	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/stretchr/testify/require"
)

// ecritureClient : un client écrit dans la base partagée (rôle de déplacement, espace posé). Le gel doit le refuser tant
// qu'il tient ; une fois levé, l'écriture passe.
func ecritureClient(t *testing.T, m *monde, ws, id, fil string) error {
	t.Helper()
	db, err := m.pool.Workspace(ws)
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(), `UPDATE veridian_mail_message SET thread_id = $3 WHERE workspace_id = $1 AND id = $2`, ws, id, fil)
	return err
}

// filDans : le fil d'un message dans une base nommée (canonique ou archive).
func filDans(t *testing.T, nom, id string) string {
	t.Helper()
	u, err := url.Parse(testpg.DSN(t))
	require.NoError(t, err)
	u.Path = "/" + nom
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	var fil string
	require.NoError(t, db.QueryRow(`SELECT thread_id FROM veridian_mail_message WHERE id = $1`, id).Scan(&fil))
	return fil
}

// gelPose : une ligne de gel existe dans la partagée pour l'espace.
func gelPose(t *testing.T, m *monde, ws string) bool {
	t.Helper()
	var n int
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM veridian_espace_gel WHERE workspace_id = $1`, ws).Scan(&n))
	return n > 0
}

func etatRetourPresent(t *testing.T, m *monde, ws string) bool {
	t.Helper()
	var n int
	require.NoError(t, m.sys.QueryRow(`SELECT COUNT(*) FROM veridian_espace_retour WHERE workspace_id = $1`, ws).Scan(&n))
	return n > 0
}

// 1. Outil mort à chaque étape, bail échu : le gel se lève (et l'état part avec lui), le client écrit, un nouveau passage
// reprend depuis le début et l'écriture est dans la base finale.
func TestRetourMortPuisBailEchuLibereLeGel(t *testing.T) {
	ctx := context.Background()
	for i, point := range []string{"apres_gel", "apres_copie", "apres_archivage", "apres_canonique", "avant_bascule"} {
		t.Run(point, func(t *testing.T) {
			m := monter(t)
			src := dedie(t)
			ws := fmt.Sprintf("grd1x%d", i)
			canon := allerEtNeDansLaPartagee(t, m, src, ws)
			require.NoError(t, src.Close())

			_, err := Ramener(ctx, retourDe(t, m, ws, canon, func(nom string) bool { return nom == point }))
			require.Error(t, err)
			_, err = m.sys.ExecContext(ctx, `UPDATE veridian_espace_bail SET echeance = now() - interval '1 second' WHERE workspace_id = $1`, ws)
			require.NoError(t, err)

			require.NoError(t, LeverGelsPartagesEchus(ctx, m.sys, m.admin))
			require.False(t, gelPose(t, m, ws), "bail échu et espace partagé : le gel se lève toujours")
			require.False(t, etatRetourPresent(t, m, ws), "gel levé : la copie est périmée, son état part avec")
			require.True(t, placeEncore(t, m, ws), "le placement reste : l'espace est toujours partagé")

			require.NoError(t, ecritureClient(t, m, ws, "msg-"+ws, "fil-client"), "le client écrit de nouveau")
			_, err = Ramener(ctx, retourDe(t, m, ws, canon, nil))
			require.NoError(t, err)
			require.False(t, placeEncore(t, m, ws))
			require.Equal(t, "fil-client", filDans(t, canon, "msg-"+ws), "l'écriture faite pendant la levée est dans la base finale")
		})
	}
}

// 2. Gel levé sans que l'état soit effacé (copie périmée) : la reprise est refusée, on recommence, l'écriture du client reste.
func TestRetourNeReprendPasUneCopiePerimee(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "grd2x"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())
	_, err := Ramener(ctx, retourDe(t, m, ws, canon, func(nom string) bool { return nom == "apres_copie" }))
	require.Error(t, err)

	_, err = m.sys.ExecContext(ctx, `UPDATE veridian_espace_bail SET echeance = now() - interval '1 second' WHERE workspace_id = $1`, ws)
	require.NoError(t, err)
	require.NoError(t, LeverGelShared(ctx, m.admin, ws), "le gel tombe sans que l'état soit effacé")
	require.NoError(t, ecritureClient(t, m, ws, "msg-"+ws, "fil-client"))

	_, err = Ramener(ctx, retourDe(t, m, ws, canon, nil))
	require.NoError(t, err)
	require.Equal(t, "fil-client", filDans(t, canon, "msg-"+ws), "une copie périmée n'écrase pas l'écriture du client")
}

// 3. COMMIT de la bascule passé avec erreur : le placement a disparu, donc c'est basculé ; le gel partagé reste.
func TestRetourCommitAmbiguGardeLeGel(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "grd3x"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())

	seamRetour = func(phase string) error {
		if phase == "apres_commit" {
			return fmt.Errorf("connexion coupée après COMMIT")
		}
		return nil
	}
	t.Cleanup(func() { seamRetour = nil })
	res, err := Ramener(ctx, retourDe(t, m, ws, canon, nil))
	require.NoError(t, err, "le placement est retiré : basculé, même si le COMMIT a rendu une erreur")
	require.Equal(t, "canonique", res.Etape)
	require.False(t, placeEncore(t, m, ws))
	require.True(t, gelPose(t, m, ws), "basculé : le gel reste")
}

// 4. Aller, retour, puis aller de nouveau : l'aller est refusé clairement tant que des lignes résiduelles sont là ;
// le nettoyage les retire, puis l'aller passe.
func TestAllerRetourAllerDeNouveau(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "grd4x"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())
	_, err := Ramener(ctx, retourDe(t, m, ws, canon, nil))
	require.NoError(t, err)

	again := ouvrirBase(t, canon)
	defer func() { _ = again.Close() }()
	_, err = Deplacer(ctx, Deplacement{Ws: ws, Dediee: again, DedieeAdm: again, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: archiveTest(t)})
	require.ErrorIs(t, err, ErrResidu, "un espace ramené garde des lignes partagées : l'aller le dit clairement")

	require.NoError(t, NettoyerResidu(ctx, m.sys, m.admin, ws, ouvrirBase(t, canon)))
	_, err = Deplacer(ctx, Deplacement{Ws: ws, Dediee: again, DedieeAdm: again, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: archiveTest(t)})
	require.NoError(t, err)
	require.True(t, placeEncore(t, m, ws))
}

// ouvrirBase : connexion propriétaire à une base nommée du banc.
func ouvrirBase(t *testing.T, nom string) *sql.DB {
	t.Helper()
	u, err := url.Parse(testpg.DSN(t))
	require.NoError(t, err)
	u.Path = "/" + nom
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	return db
}

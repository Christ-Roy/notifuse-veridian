package sharedmove

import (
	"context"
	"database/sql"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// sessionIntouchable ouvre sur la base une session de superutilisateur, que le propriétaire n'a pas le droit de couper : ce que sont pour lui le
// nettoyage automatique de PostgreSQL et la sonde de mesure du cluster. Rend de quoi la fermer.
func sessionIntouchable(t *testing.T, cluster *sql.DB, base string) func() {
	t.Helper()
	u, err := url.Parse(testpg.DSN(t))
	require.NoError(t, err)
	u.Path = "/" + base
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	c, err := db.Conn(context.Background())
	require.NoError(t, err)
	_, err = cluster.Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1`, base)
	require.True(t, droitRefuse(err), "l'essai ne prouve rien si le propriétaire peut couper cette session : %v", err)
	return func() { _ = c.Close(); _ = db.Close() }
}

// Une session qu'on ne peut pas couper, et qui finit seule : l'outil l'attend. Avant le 02/01/2027 il abandonnait à la première, et un essai sur
// une cinquantaine rougissait sans raison visible.
func TestRenommerBase_AttendUneSessionQuIlNePeutPasCouper(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	r := retourDeProduction(t, m, "sessions1", "notifuse_ws_sessions1")
	temp, err := NomRetour("sessions1")
	require.NoError(t, err)
	neuve, err := r.Creer(ctx, temp)
	require.NoError(t, err)
	require.NoError(t, neuve.Close())
	fermer := sessionIntouchable(t, r.Cluster, temp)
	minuteur := time.AfterFunc(2*time.Second, fermer)
	defer minuteur.Stop()
	require.NoError(t, renommerBase(ctx, r.Cluster, temp, r.Canonique))
	ok, err := existeBase(ctx, r.Cluster, r.Canonique)
	require.NoError(t, err)
	require.True(t, ok)
}

// Une session qui ne finit jamais : l'outil abandonne à sa limite, sans rien casser. L'espace reste servi dans la partagée, il s'écrit de nouveau,
// ses données y sont, et un passage suivant aboutit.
func TestRetour_AbandonneALaLimiteSansRienCasser(t *testing.T) {
	ctx := context.Background()
	avant := DelaiRenommage
	DelaiRenommage = 3 * time.Second
	t.Cleanup(func() { DelaiRenommage = avant })
	m := monter(t)
	canon := neDansLaPartagee(t, m, "sessions2")
	r := retourDeProduction(t, m, "sessions2", canon)
	temp, err := NomRetour("sessions2")
	require.NoError(t, err)
	var fermer func()
	r.etape = func(nom string) bool {
		if nom == "apres_archivage" && fermer == nil {
			fermer = sessionIntouchable(t, r.Cluster, temp)
		}
		return false
	}
	debut := time.Now()
	_, err = Ramener(ctx, r)
	require.ErrorContains(t, err, "abandonné après 3s")
	require.Less(t, time.Since(debut), 90*time.Second)
	require.NotNil(t, fermer)
	require.True(t, placeEncore(t, m, "sessions2"), "l'espace n'a pas bougé")
	db, err := m.appPool.Workspace("sessions2")
	require.NoError(t, err)
	require.NoError(t, insereMessage(db, "sessions2", "apres-abandon"), "le gel est levé")

	fermer()
	r.etape = nil
	r.Archive = archiveTest(t)
	_, err = Ramener(ctx, r)
	require.NoError(t, err, "un second passage aboutit")
	require.Equal(t, int64(2), compteMessages(t, m, canon), "avec ce qui a été écrit entre les deux")
}

// Le gel d'une base dédiée reste strict : une session qu'on ne peut pas couper pourrait encore écrire. Il refuse, et l'outil rouvre la base.
func TestGeler_RefuseUneSessionQuIlNePeutPasCouper(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	r := retourDeProduction(t, m, "sessions3", "notifuse_ws_sessions3")
	base, err := r.Creer(ctx, r.Canonique)
	require.NoError(t, err)
	defer func() { _ = base.Close() }()
	fermer := sessionIntouchable(t, r.Cluster, r.Canonique)
	defer fermer()
	_, err = geler(ctx, base, r.Canonique)
	require.ErrorContains(t, err, "fin des sessions")
	_ = degeler(ctx, base, r.Canonique) // ce que fait Deplacer après un gel refusé : il rouvre, même si cette session reste
	_, err = base.Exec(`CREATE TABLE encore_ouverte (n int)`)
	require.NoError(t, err, "la base n'est pas restée gelée")
}

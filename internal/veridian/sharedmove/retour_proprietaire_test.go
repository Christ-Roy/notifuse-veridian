package sharedmove

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// Le retour avec les SEULS comptes de production (02/01/2027). Le propriétaire n'est ni superutilisateur ni BYPASSRLS, il crée la base neuve, et il ne
// peut pas suspendre les déclencheurs : le rôle de déplacement écrit la copie. Les autres essais donnent un superutilisateur à la base neuve ; ils
// étaient verts alors que le retour échouait en préproduction, et l'ancien essai d'ici acceptait un refus.
func retourDeProduction(t *testing.T, m *monde, ws, canon string) Retour {
	t.Helper()
	ctx := context.Background()
	var proprio string
	require.NoError(t, m.proprio.QueryRow(`SELECT current_user`).Scan(&proprio))
	_, err := m.admin.ExecContext(ctx, `ALTER ROLE `+pq.QuoteIdentifier(proprio)+` CREATEDB`) // comme notifuse, qui crée les bases des espaces
	require.NoError(t, err)
	base, err := url.Parse(testpg.DSN(t))
	require.NoError(t, err)
	ouvre := func(role, nom string) (*sql.DB, error) {
		return sql.Open("postgres", fmt.Sprintf("postgres://%s:x@%s/%s?sslmode=disable", role, base.Host, nom))
	}
	cluster, err := ouvre(proprio, "postgres")
	require.NoError(t, err)
	t.Cleanup(func() { _ = cluster.Close() })
	cfg := *cfgDeTest(t)
	cfg.User, cfg.Password = proprio, "x"
	t.Cleanup(func() { // le rôle ne se supprime pas tant qu'il possède des bases
		temp, _ := NomRetour(ws)
		for _, nom := range []string{canon, temp} {
			_, _ = m.admin.Exec(`DROP DATABASE IF EXISTS ` + pq.QuoteIdentifier(nom) + ` WITH (FORCE)`)
		}
	})
	return Retour{Ws: ws, Canonique: canon, Partagee: m.pool, Admin: m.proprio, Systeme: m.sys, Cluster: cluster, Archive: archiveTest(t), roleEcriture: m.deplace,
		Creer: func(_ context.Context, nom string) (*sql.DB, error) {
			if err := database.CreerBaseNommee(&cfg, nom, ws); err != nil {
				return nil, err
			}
			return sql.Open("postgres", database.DSNBase(&cfg, nom))
		},
		Ecrire: func(_ context.Context, nom string) (*sql.DB, error) { return ouvre(m.deplace, nom) }}
}

func neDansLaPartagee(t *testing.T, m *monde, ws string) string {
	t.Helper()
	src := dedie(t)
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())
	_, err := m.admin.Exec(`DROP DATABASE ` + pq.QuoteIdentifier(canon) + ` WITH (FORCE)`)
	require.NoError(t, err)
	return canon
}

func TestRetourAvecLesComptesDeProduction(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	canon := neDansLaPartagee(t, m, "prop1")
	_, err := Ramener(ctx, retourDeProduction(t, m, "prop1", canon))
	require.NoError(t, err)
	require.Equal(t, int64(1), compteMessages(t, m, canon), "les données sont là : une base vide déclarée réussie est une perte de données")
	require.False(t, placeEncore(t, m, "prop1"))

	// La base livrée n'est ouverte ni au rôle de déplacement, ni à tous.
	for _, role := range []string{m.deplace, m.app, "public"} {
		var ouverte bool
		require.NoError(t, m.admin.QueryRow(`SELECT has_database_privilege($1, $2, 'CONNECT')`, role, canon).Scan(&ouverte))
		require.False(t, ouverte, role)
	}
	u, err := url.Parse(testpg.DSN(t))
	require.NoError(t, err)
	u.Path = "/" + canon
	livree, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	defer func() { _ = livree.Close() }()
	var tables int
	require.NoError(t, livree.QueryRow(`SELECT count(*) FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')
		AND has_table_privilege($1, oid, 'SELECT, INSERT, UPDATE, DELETE')`, m.deplace).Scan(&tables))
	require.Zero(t, tables, "aucun droit de table ne reste au rôle de déplacement")
}

// Sans le rôle de déplacement, le propriétaire ne peut pas copier : le retour REFUSE, l'espace reste servi là où il est, et s'écrit encore.
func TestRetourSansRoleDeDeplacement_RefuseSansRienCasser(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	canon := neDansLaPartagee(t, m, "prop2")
	r := retourDeProduction(t, m, "prop2", canon)
	r.Ecrire = nil
	_, err := Ramener(ctx, r)
	require.ErrorContains(t, err, "session_replication_role")
	require.True(t, placeEncore(t, m, "prop2"), "l'espace n'a pas bougé")
	db, err := m.appPool.Workspace("prop2")
	require.NoError(t, err)
	require.NoError(t, insereMessage(db, "prop2", "apres-echec"), "le gel est levé")
}

// Les droits de copie ne se posent que sur la base temporaire de CET espace.
func TestEcrireDansLaNeuve_AutreBaseRefusee(t *testing.T) {
	m := monter(t)
	r := Retour{Ws: "prop3", Ecrire: func(context.Context, string) (*sql.DB, error) { t.Fatal("jamais ouverte"); return nil, nil }}
	err := ecrireDansLaNeuve(context.Background(), r, m.proprio, func(*sql.DB) error { t.Fatal("jamais écrite"); return nil })
	require.ErrorContains(t, err, "droits refusés")
}

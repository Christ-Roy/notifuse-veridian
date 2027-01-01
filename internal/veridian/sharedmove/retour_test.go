package sharedmove

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"testing"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/stretchr/testify/require"
	"github.com/lib/pq"
)

// creerBaseTest : la création par le chemin normal, pour le banc (même schéma, fermée à PUBLIC comme en production).
func creerBaseTest(t *testing.T, m *monde) func(ctx context.Context, nom string) (*sql.DB, error) {
	return func(ctx context.Context, nom string) (*sql.DB, error) {
		if _, err := m.admin.ExecContext(ctx, `CREATE DATABASE `+pq.QuoteIdentifier(nom)); err != nil {
			return nil, err
		}
		if _, err := m.admin.ExecContext(ctx, `REVOKE CONNECT ON DATABASE `+pq.QuoteIdentifier(nom)+` FROM PUBLIC`); err != nil {
			return nil, err
		}
		u, err := url.Parse(testpg.DSN(t))
		if err != nil {
			return nil, err
		}
		u.Path = "/" + nom
		db, err := sql.Open("postgres", u.String())
		if err != nil {
			return nil, err
		}
		if err := database.InitializeWorkspaceDatabase(db); err != nil {
			_ = db.Close()
			return nil, err
		}
		return db, nil
	}
}

// retourDe : ramener l'espace de la base canonique `canon` vers sa base dédiée.
func retourDe(t *testing.T, m *monde, ws, canon string, etape func(string) bool) Retour {
	return Retour{Ws: ws, Canonique: canon, Partagee: m.pool, Admin: m.admin, Systeme: m.sys, Cluster: m.admin,
		Creer: creerBaseTest(t, m), Archive: archiveTest(t), etape: etape}
}

// allerEtNeDansLaPartagee : déplacement dédié → partagée, puis suppression de la base canonique (espace né dans la partagée).
func allerEtNeDansLaPartagee(t *testing.T, m *monde, src *sql.DB, ws string) string {
	ctx := context.Background()
	nom, err := nomBase(ctx, src)
	require.NoError(t, err)
	require.NoError(t, insereMessage(src, "", "msg-"+ws))
	_, err = Deplacer(ctx, Deplacement{Ws: ws, Dediee: src, DedieeAdm: src, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: archiveTest(t)})
	require.NoError(t, err)
	return nom
}

// compteMessages : nombre de messages dans une base nommée.
func compteMessages(t *testing.T, m *monde, nom string) int64 {
	t.Helper()
	u, err := url.Parse(testpg.DSN(t))
	require.NoError(t, err)
	u.Path = "/" + nom
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	var n int64
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message`).Scan(&n))
	return n
}

func placeEncore(t *testing.T, m *monde, ws string) bool {
	var n int
	require.NoError(t, m.sys.QueryRow(`SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = $1`, ws).Scan(&n))
	return n > 0
}

// 1. Espace né dans la partagée : pas d'ancienne base, rien n'est archivé, la base canonique est la nouvelle.
func TestRamenerEspaceNeDansLaPartagee(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "rnb1"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())
	_, err := m.admin.ExecContext(ctx, `DROP DATABASE `+pq.QuoteIdentifier(canon)+` WITH (FORCE)`)
	require.NoError(t, err)

	res, err := Ramener(ctx, retourDe(t, m, ws, canon, nil))
	require.NoError(t, err)
	require.Equal(t, "", res.Archive, "aucune ancienne base : aucune archive")
	require.False(t, placeEncore(t, m, ws), "la bascule retire le placement")
	require.Equal(t, int64(1), compteMessages(t, m, canon), "la base canonique porte les données")
}

// 2. Espace avec son ancienne base : elle part en archive (gelée, nom horodaté), la nouvelle prend le nom canonique.
func TestRamenerArchiveLAncienneBase(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "rnb2"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())

	res, err := Ramener(ctx, retourDe(t, m, ws, canon, nil))
	require.NoError(t, err)
	require.NotEmpty(t, res.Archive)
	require.Regexp(t, `^notifuse_archive_rnb2_[0-9]{12}$`, res.Archive)
	require.False(t, placeEncore(t, m, ws))
	require.Equal(t, int64(1), compteMessages(t, m, canon))
	require.Equal(t, int64(1), compteMessages(t, m, res.Archive), "l'archive garde les données d'origine")
	require.Greater(t, res.Taille, int64(0))
	// Le gel de l'ancienne base (réglage attaché à la base) suit l'archive ; la nouvelle base n'en porte aucun.
	var gelArchive, gelCanon int
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM pg_db_role_setting s JOIN pg_database d ON d.oid = s.setdatabase WHERE d.datname = $1`, res.Archive).Scan(&gelArchive))
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM pg_db_role_setting s JOIN pg_database d ON d.oid = s.setdatabase WHERE d.datname = $1`, canon).Scan(&gelCanon))
	require.Equal(t, 1, gelArchive, "le gel de l'ancienne base suit l'archive")
	require.Equal(t, 0, gelCanon, "la nouvelle base canonique n'hérite pas du gel")
}

// 3. Outil tué à chaque étape : le passage suivant reprend, sans perte et sans seconde archive.
func TestRamenerReprendApresUnOutilMort(t *testing.T) {
	for i, point := range []string{"apres_gel", "apres_copie", "apres_archivage", "apres_canonique", "avant_bascule"} {
		t.Run(point, func(t *testing.T) {
			ctx := context.Background()
			m := monter(t)
			src := dedie(t)
			ws := fmt.Sprintf("rnb3x%d", i)
			canon := allerEtNeDansLaPartagee(t, m, src, ws)
			require.NoError(t, src.Close())

			_, err := Ramener(ctx, retourDe(t, m, ws, canon, func(nom string) bool { return nom == point }))
			require.Error(t, err)
			require.True(t, placeEncore(t, m, ws), "tant que la bascule n'a pas eu lieu, le placement dit partagé")

			_, err = m.sys.ExecContext(ctx, `UPDATE veridian_espace_bail SET echeance = now() - interval '1 second' WHERE workspace_id = $1`, ws)
			require.NoError(t, err)
			res, err := Ramener(ctx, retourDe(t, m, ws, canon, nil))
			require.NoError(t, err)
			require.False(t, placeEncore(t, m, ws))
			require.Equal(t, int64(1), compteMessages(t, m, canon))
			if res.Archive != "" {
				require.Equal(t, int64(1), compteMessages(t, m, res.Archive))
			}
			var n int
			require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM pg_database WHERE datname LIKE 'notifuse_archive_'||$1||'_%'`, ws).Scan(&n))
			require.LessOrEqual(t, n, 1, "au plus une archive par espace")
		})
	}
}

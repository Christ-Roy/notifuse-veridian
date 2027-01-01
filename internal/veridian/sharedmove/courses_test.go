package sharedmove

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Courses entre deux outils sur un même espace. Chaque test doit être VU ROUGE sur le code actuel.

// 1. A a perdu son bail ; B reprend le bail et bascule pendant que A lit. A ne doit jamais effacer l'espace vivant de B.
func TestCourseAnnulerGarde_ApresBascule(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	db, err := m.pool.Workspace("course")
	require.NoError(t, err)
	require.NoError(t, insereMessage(db, "course", "lignes-de-b"))
	require.NoError(t, poserBail(ctx, m.sys, "course", "base", "b-outil", time.Minute))

	defer func() { seamCommit = nil }()
	seamCommit = func(phase string) error {
		if phase == "avant_commit" {
			time.Sleep(1500 * time.Millisecond) // B tient la ligne du bail jusqu'au COMMIT
		}
		return nil
	}
	bascule := make(chan error, 1)
	go func() { bascule <- basculer(ctx, m.sys, "course", "b-outil") }()
	time.Sleep(300 * time.Millisecond)
	aErr := make(chan error, 1)
	go func() { aErr <- annulerGarde(ctx, db, m.sys, "course", "a-outil") }()

	require.NoError(t, <-bascule)
	require.ErrorIs(t, <-aErr, ErrNettoyageRefuse, "A ne doit pas effacer un espace placé")
	require.Equal(t, int64(1), compteurs(t, m.admin, "course", true)["veridian_mail_message"], "les lignes de B restent")
}

// 2. A perd son bail pendant la copie, B reprend le bail et gèle la base : A ne doit pas dégeler la base de B.
func TestCourseDegelSansBail(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	nom, err := nomBase(ctx, src)
	require.NoError(t, err)
	_, err = Deplacer(ctx, Deplacement{Ws: "course-degel", Dediee: src, DedieeAdm: src, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: "relatif-refuse.jsonl", // l'export échoue après le gel
		etape: func(point string) bool {
			if point == "apres_gel" {
				_, err := m.sys.ExecContext(ctx, `UPDATE veridian_espace_bail SET outil = 'b-outil', echeance = now() + interval '1 hour' WHERE workspace_id = 'course-degel'`)
				require.NoError(t, err)
				liberer, err := geler(ctx, src, nom) // B gèle à son tour
				require.NoError(t, err)
				require.NoError(t, liberer())
			}
			return false
		}})
	require.Error(t, err)
	_, werr := src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.Error(t, werr, "la base reste gelée : le gel appartient à B")
}

// 3. espace degeler refuse un espace placé, et ne change rien.
func TestDegelerRefuseEspacePlace(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	nom, err := nomBase(ctx, src)
	require.NoError(t, err)
	_, err = m.sys.ExecContext(ctx, `INSERT INTO veridian_espace_partage (workspace_id) VALUES ('place-degel')`)
	require.NoError(t, err)
	liberer, err := geler(ctx, src, nom)
	require.NoError(t, err)
	require.NoError(t, liberer())
	require.Error(t, DegelerEspace(ctx, src, m.sys, "place-degel", nom), "un espace placé ne se dégèle pas à la main")
	_, werr := src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.Error(t, werr, "rien n'a changé : la base reste gelée")
}

// 4. Un outil mort laisse une copie partielle ; le passage suivant (son propre bail) la nettoie et réussit.
func TestPasseSuivantPartDUneCopiePartielle(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	require.NoError(t, insereMessage(src, "", "source-1"))
	_, err := Deplacer(ctx, Deplacement{Ws: "partielle", Dediee: src, DedieeAdm: src, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: archiveTest(t),
		etape: func(nom string) bool { return nom == "avant_bascule" }}) // l'outil meurt après la copie
	require.Error(t, err)
	_, err = m.sys.ExecContext(ctx, `UPDATE veridian_espace_bail SET echeance = now() - interval '1 second' WHERE workspace_id = 'partielle'`)
	require.NoError(t, err)

	res, err := Deplacer(ctx, Deplacement{Ws: "partielle", Dediee: src, DedieeAdm: src, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: archiveTest(t)})
	require.NoError(t, err, "le passage suivant part de la copie partielle")
	require.Equal(t, Identique, res.Verdict)
	require.Equal(t, int64(1), compteurs(t, m.admin, "partielle", true)["veridian_mail_message"])
}

// DegelerEspace : la commande d'espace degeler. Point de repli : ce qu'elle fait aujourd'hui (sans garde).
func DegelerEspace(ctx context.Context, admin *sql.DB, systeme *sql.DB, ws, nom string) error {
	return degeler(ctx, admin, nom)
}

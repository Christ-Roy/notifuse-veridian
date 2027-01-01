package sharedmove

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/stretchr/testify/require"
)

// Gardes après la bascule et pendant le nettoyage. Chaque test doit être VU ROUGE sur un code qui ne la porte pas.

// 1. Après la bascule, une écriture de l'application survit à la fin de l'outil : pas d'annulation, pas de dégel.
func TestApresBascule_EcritureSurvit(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	require.NoError(t, insereMessage(src, "", "src-apres")) // espace non vide : un vide est refusé avant la bascule
	pool := m.pool
	res, err := Deplacer(ctx, Deplacement{Ws: "apres", Dediee: src, DedieeAdm: src, Partagee: pool, Systeme: m.sys,
		Admin: m.admin, Archive: archiveTest(t),
		etape: func(nom string) bool {
			if nom == "apres_bascule" {
				db, err := pool.Workspace("apres")
				require.NoError(t, err)
				require.NoError(t, insereMessage(db, "apres", "ecrite-apres-bascule"))
			}
			return false
		}})
	require.NoError(t, err, "la bascule réussie ne renvoie pas d'erreur")
	require.Equal(t, Identique, res.Verdict)
	var place int
	require.NoError(t, m.sys.QueryRow(`SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = 'apres'`).Scan(&place))
	require.Equal(t, 1, place, "le placement reste posé")
	var survit int64
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message WHERE workspace_id = 'apres' AND id = 'ecrite-apres-bascule'`).Scan(&survit))
	require.Equal(t, int64(1), survit, "l'écriture faite après la bascule est conservée")
	_, err = src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.Error(t, err, "la base dédiée reste gelée après bascule")
}

// 2a. COMMIT rendu en erreur, le placement EST posé : l'outil le reconnaît comme basculé, ne touche à rien.
func TestCommitErreur_PlacementPose(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	require.NoError(t, insereMessage(src, "", "src-pose")) // espace non vide
	defer func() { seamCommit = nil }()
	seamCommit = func(phase string) error {
		if phase == "apres_commit" {
			return errors.New("coupure simulée après le COMMIT")
		}
		return nil
	}
	res, err := Deplacer(ctx, Deplacement{Ws: "pose", Dediee: src, DedieeAdm: src, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: archiveTest(t)})
	require.NoError(t, err, "placement posé : basculé, pas d'erreur de nettoyage")
	require.Equal(t, Identique, res.Verdict)
	var place int
	require.NoError(t, m.sys.QueryRow(`SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = 'pose'`).Scan(&place))
	require.Equal(t, 1, place)
}

// 2b. COMMIT rendu en erreur, le placement est ABSENT (annulé avant le COMMIT) : nettoyage complet, gel levé.
func TestCommitErreur_PlacementAbsent(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	defer func() { seamCommit = nil }()
	seamCommit = func(phase string) error {
		if phase == "avant_commit" {
			return errors.New("coupure simulée avant le COMMIT")
		}
		return nil
	}
	_, err := Deplacer(ctx, Deplacement{Ws: "absent", Dediee: src, DedieeAdm: src, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: archiveTest(t)})
	require.Error(t, err)
	var place int
	require.NoError(t, m.sys.QueryRow(`SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = 'absent'`).Scan(&place))
	require.Zero(t, place)
	_, err = src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.NoError(t, err, "placement absent : la base dédiée est dégelée")
}

// 2c. COMMIT rendu en erreur, placement posé MAIS illisible : on ne touche à rien, la base dédiée reste gelée,
// l'erreur dit « non abouti ».
func TestCommitErreur_Illisible(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	require.NoError(t, insereMessage(src, "", "message-du-dedie"))
	sys2 := testpg.System(t, func(db *sql.DB) error {
		for _, s := range sharedspace.Statements {
			if _, err := db.Exec(s); err != nil {
				return err
			}
		}
		for _, s := range append(append([]string{}, BailStatements...), RetourStatements...) {
			if _, err := db.Exec(s); err != nil {
				return err
			}
		}
		return nil
	})
	defer func() { seamCommit = nil }()
	seamCommit = func(phase string) error {
		if phase == "apres_commit" {
			_ = sys2.Close() // la base système devient illisible pour l'outil
			return errors.New("coupure simulée après le COMMIT")
		}
		return nil
	}
	_, err := Deplacer(ctx, Deplacement{Ws: "illisible", Dediee: src, DedieeAdm: src, Partagee: m.pool, Systeme: sys2,
		Admin: m.admin, Archive: archiveTest(t)})
	require.Error(t, err)
	require.Contains(t, err.Error(), "non abouti", "l'erreur dit que rien n'est jugé")
	var restes int64
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message WHERE workspace_id = 'illisible' AND id = 'message-du-dedie'`).Scan(&restes))
	require.Equal(t, int64(1), restes, "placement illisible : les lignes copiées ne sont pas effacées")
	_, err = src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.Error(t, err, "placement illisible : la base dédiée reste gelée")
}

// 3. Deux outils sur le même espace : le nettoyage d'un outil qui a perdu son bail n'efface pas les lignes de
// l'autre, qui a pris le bail entre-temps.
func TestDeuxOutilsMemeEspace_NettoyageRefuse(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	require.NoError(t, insereMessage(src, "", "src-deux")) // espace non vide
	_, err := Deplacer(ctx, Deplacement{Ws: "deux", Dediee: src, DedieeAdm: src, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: archiveTest(t), Duree: time.Second,
		etape: func(nom string) bool {
			if nom == "avant_bascule" {
				// l'autre outil prend le bail, puis restaure ses propres lignes dans le même espace
				_, err := m.sys.ExecContext(ctx, `UPDATE veridian_espace_bail SET outil = 'autre-outil', echeance = now() + interval '1 hour' WHERE workspace_id = 'deux'`)
				require.NoError(t, err)
				db, err := m.pool.Workspace("deux")
				require.NoError(t, err)
				require.NoError(t, insereMessage(db, "deux", "lignes-de-l-autre"))
				time.Sleep(700 * time.Millisecond) // notre renouvellement échoue : bail perdu
			}
			return false
		}})
	require.ErrorIs(t, err, ErrBailPerdu)
	var survit int64
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message WHERE workspace_id = 'deux' AND id = 'lignes-de-l-autre'`).Scan(&survit))
	require.Equal(t, int64(1), survit, "le nettoyage refusé n'efface pas les lignes d'un autre outil")
	var bail int
	require.NoError(t, m.sys.QueryRow(`SELECT COUNT(*) FROM veridian_espace_bail WHERE workspace_id = 'deux' AND outil = 'autre-outil'`).Scan(&bail))
	require.Equal(t, 1, bail, "le bail de l'autre outil reste intact")
}

// 4. LeverGelsExpires ne dégèle JAMAIS un espace placé, même si son bail a expiré.
func TestLeverGels_JamaisUnEspacePlace(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	nom, err := nomBase(ctx, src)
	require.NoError(t, err)
	require.NoError(t, geler2(ctx, src, nom))
	_, err = m.sys.ExecContext(ctx, `INSERT INTO veridian_espace_partage (workspace_id) VALUES ('place')`)
	require.NoError(t, err)
	_, err = m.sys.ExecContext(ctx, `INSERT INTO veridian_espace_bail (workspace_id, base, outil, echeance) VALUES ('place', $1, 'expire', now() - interval '1 minute')`, nom)
	require.NoError(t, err)
	levés, err := LeverGelsExpires(ctx, m.sys, func(string) (*sql.DB, error) { return src, nil })
	require.NoError(t, err)
	require.Empty(t, levés, "un espace placé n'est jamais dégelé")
	_, err = src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.Error(t, err, "la base dédiée d'un espace placé reste gelée")
}

// geler2 : gel direct de la base dédiée (le gel complet est tenu par Deplacer ; ici seul l'état compte).
func geler2(ctx context.Context, admin *sql.DB, nom string) error {
	liberer, err := geler(ctx, admin, nom)
	if err != nil {
		return err
	}
	return liberer()
}

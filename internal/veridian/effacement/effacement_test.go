package effacement_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/migrations"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	. "github.com/Notifuse/notifuse/internal/veridian/effacement"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

const (
	patron, membre, autre = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	hubPatron, hubMembre  = "aaaaaaaa-1111-4111-8111-111111111111", "aaaaaaaa-2222-4222-8222-222222222222"
	cle, cleDeux          = "44444444-4444-4444-8444-444444444444", "55555555-5555-4555-8555-555555555555"
)

func TestLire_SeulsLesCouplesDuContrat(t *testing.T) {
	for corps, attendu := range map[string]struct {
		present, ok, immediat bool
	}{
		``:    {false, true, false},
		" \n": {false, true, false},
		`{"cause":"compte_efface","effacement":"immediat","hub_user_id":null}`: {true, true, true},
		`{"cause":"compte_epreuve","effacement":"immediat"}`:                   {true, true, true},
		`{"cause":"espace_supprime","effacement":"differe"}`:                   {true, true, false},
		`{"cause":"espace_supprime","effacement":"immediat"}`:                  {true, false, true},
		`{"cause":"compte_efface","effacement":"differe"}`:                     {true, false, false},
		`{"cause":"compte_efface"}`:                                            {true, false, false},
		`{}`:                                                                   {true, false, false},
		`{"cause":`:                                                            {true, false, false},
	} {
		s, present, err := Lire([]byte(corps))
		require.Equal(t, attendu.present, present, corps)
		require.Equal(t, attendu.ok, err == nil, corps)
		if attendu.ok {
			require.Equal(t, attendu.immediat, s.Immediat(), corps)
		}
	}
}

func TestAdresseEpreuve(t *testing.T) {
	for _, a := range []string{"e2e-sso-98878899-aa37ae-oppo@veridian.site", "r.brunon+e2e1798@veridian.site", "e2e-envoi-a@test.veridian.site"} {
		require.True(t, AdresseEpreuve.MatchString(a), a)
	}
	for _, a := range []string{"r.brunon@veridian.site", "contact@veridian.site", "e2e-sso-1@client.fr", "x@test.veridian.site.client.fr", "a@b@test.veridian.site"} {
		require.False(t, AdresseEpreuve.MatchString(a), a)
	}
}

func base(t *testing.T) *sql.DB {
	t.Helper()
	db := testpg.System(t, func(db *sql.DB) error {
		if err := database.InitializeDatabase(db, ""); err != nil {
			return err
		}
		for _, mig := range migrations.GetRegisteredMigrations() { // les tables du fork nées avant les migrations veridian (jetons, plan, membres gelés)
			if mig.GetMajorVersion() >= 33 && mig.HasSystemUpdate() {
				if err := mig.UpdateSystem(context.Background(), &config.Config{}, db); err != nil {
					return err
				}
			}
		}
		_, err := veridianmig.Default.ApplySystem(context.Background(), db)
		return err
	})
	for _, q := range []string{
		`INSERT INTO workspaces (id,name,created_at,updated_at) VALUES ('ws','ws',NOW(),NOW()), ('voisin','voisin',NOW(),NOW())`,
		`INSERT INTO veridian_plan (workspace_id) VALUES ('ws'), ('voisin')`,
		`INSERT INTO users (id,type,email,name,hub_user_id,created_at,updated_at) VALUES
			('` + patron + `','user','patron@client.fr','p','` + hubPatron + `',NOW(),NOW()),
			('` + membre + `','user','membre@client.fr','m','` + hubMembre + `',NOW(),NOW()),
			('` + autre + `','user','maison@veridian.site','v',NULL,NOW(),NOW()),
			('` + cle + `','api_key','cle@api','c',NULL,NOW(),NOW()), ('` + cleDeux + `','api_key','deux@api','c',NULL,NOW(),NOW())`,
		`INSERT INTO user_workspaces (user_id,workspace_id,role,permissions,created_at,updated_at) VALUES
			('` + patron + `','ws','owner','{}',NOW(),NOW()), ('` + autre + `','ws','owner','{}',NOW(),NOW()),
			('` + cle + `','ws','member','{}',NOW(),NOW()),
			('` + cleDeux + `','ws','member','{}',NOW(),NOW()), ('` + cleDeux + `','voisin','member','{}',NOW(),NOW()),
			('` + membre + `','voisin','owner','{}',NOW(),NOW())`,
	} {
		_, err := db.Exec(q)
		require.NoError(t, err, q)
	}
	return db
}

func compte(t *testing.T, db *sql.DB, q string, a ...any) (n int) {
	t.Helper()
	require.NoError(t, db.QueryRow(q, a...).Scan(&n), q)
	return n
}

// Qui reste membre : la règle qui empêche la suppression d'un compte d'emporter le travail d'un autre.
func TestJuger(t *testing.T) {
	ctx := context.Background()
	db := base(t)
	r := &Registre{DB: db, Maison: []string{"Maison@veridian.site", ""}}
	efface := func(hub string) error { return r.Juger(ctx, "ws", Signal{CompteEfface, "immediat", hub}) }
	require.NoError(t, efface(hubPatron), "seul, avec notre compte d'office")
	require.NoError(t, efface(strings.ToUpper(hubPatron)))
	require.NoError(t, efface(""), "demandeur inconnu, mais une seule personne")
	require.ErrorIs(t, efface(hubMembre), ErrPartage, "le demandeur n'est pas de cet espace : les deux listes divergent")
	require.ErrorIs(t, r.Juger(ctx, "ws", Signal{CompteEpreuve, "immediat", hubPatron}), ErrCompteReel)

	_, err := db.Exec(`INSERT INTO veridian_frozen_members (workspace_id, user_id, reason) VALUES ('ws', '` + membre + `', 'essai')`)
	require.NoError(t, err)
	require.ErrorIs(t, efface(hubPatron), ErrPartage, "un membre gelé revient au dégel : il compte")
	require.ErrorIs(t, efface(""), ErrPartage)
	_, err = db.Exec(`UPDATE users SET hub_deleted_at = NOW() WHERE id = '` + membre + `'`)
	require.NoError(t, err)
	require.NoError(t, efface(hubPatron), "un compte déjà supprimé au Hub n'est plus un membre vivant")

	_, err = db.Exec(`UPDATE users SET email = 'e2e-sso-1-a@veridian.site' WHERE id = '` + patron + `'`)
	require.NoError(t, err)
	require.NoError(t, r.Juger(ctx, "ws", Signal{CompteEpreuve, "immediat", hubPatron}))
}

// Toutes les tables qui portent un espace sont vidées pour lui et pour lui seul. Le catalogue est lu : une table ajoutée demain est dans cet essai.
func TestTraces_ToutesLesTablesEtLeVoisinIntact(t *testing.T) {
	ctx := context.Background()
	db := base(t)
	r := &Registre{DB: db}
	for _, q := range []string{
		`INSERT INTO agent_install_tokens (token_hash, workspace_id, api_key_user_id, encrypted_api_key, created_by, expires_at) SELECT w, w, 'x', 'x', 'x', NOW() FROM unnest(ARRAY['ws','voisin']) w`,
		`INSERT INTO workspace_invitations (id, workspace_id, inviter_id, email, expires_at, created_at, updated_at) SELECT gen_random_uuid(), w, '` + patron + `', w || '@x.fr', NOW(), NOW(), NOW() FROM unnest(ARRAY['ws','voisin']) w`,
		`INSERT INTO veridian_organisation (workspace_id, hub_tenant_id, version) SELECT w, gen_random_uuid(), 1 FROM unnest(ARRAY['ws','voisin']) w`,
	} {
		_, err := db.Exec(q)
		require.NoError(t, err, q)
	}
	voisin := func() map[string]int {
		cols, err := r.Tables(ctx)
		require.NoError(t, err)
		out := map[string]int{}
		for _, c := range cols {
			out[c[0]] = compte(t, db, `SELECT count(*) FROM `+Cite(c[0])+` WHERE `+Cite(c[1])+`::text = 'voisin'`)
		}
		return out
	}
	avant := voisin()
	require.GreaterOrEqual(t, len(avant), 14, "le catalogue a perdu des tables")
	require.Equal(t, 1, avant["agent_install_tokens"])
	reste, err := r.Reste(ctx, "ws")
	require.NoError(t, err)
	require.Contains(t, reste, "veridian_organisation=1")
	require.Contains(t, reste, "workspaces=1")

	require.NoError(t, r.FermerCles(ctx, "ws"))
	require.Zero(t, compte(t, db, `SELECT count(*) FROM users WHERE id = $1`, cle), "la clé de cet espace n'ouvre plus rien")
	require.Equal(t, 1, compte(t, db, `SELECT count(*) FROM users WHERE id = $1`, cleDeux), "une clé qui sert aussi ailleurs reste")
	require.Equal(t, 2, compte(t, db, `SELECT count(*) FROM user_workspaces WHERE workspace_id = 'ws' AND user_id IN ($1, $2)`, patron, autre), "les personnes ne bougent pas ici")

	require.NoError(t, r.Traces(ctx, "ws"))
	reste, err = r.Reste(ctx, "ws")
	require.NoError(t, err)
	require.Equal(t, []string{"veridian_plan=1", "workspaces=1"}, reste, "la ligne de plan part en dernier, pour pouvoir rejouer")
	require.Equal(t, avant, voisin(), "pas une ligne du voisin n'a bougé")
}

func TestEnCours(t *testing.T) {
	ctx := context.Background()
	db := base(t)
	r := &Registre{DB: db}
	b, err := r.EnCours(ctx, "ws")
	require.NoError(t, err)
	require.False(t, b)
	_, err = db.Exec(`INSERT INTO veridian_espace_partage (workspace_id, etat, efface_le) VALUES ('ws', 'efface', NOW())`)
	require.NoError(t, err)
	b, err = r.EnCours(ctx, "ws")
	require.NoError(t, err)
	require.True(t, b, "ses lignes partagées partent encore : rien n'est annoncé effacé")
}

func TestPersonne(t *testing.T) {
	ctx := context.Background()
	db := base(t)
	r := &Registre{DB: db}
	for _, q := range []string{
		`INSERT INTO agent_install_tokens (token_hash, workspace_id, api_key_user_id, encrypted_api_key, created_by, expires_at) VALUES ('a','ws','` + cle + `','x','` + patron + `',NOW()), ('b','voisin','` + cleDeux + `','x','` + membre + `',NOW())`,
		`INSERT INTO user_sessions (id, user_id, expires_at, created_at) VALUES (gen_random_uuid(), '` + patron + `', NOW(), NOW())`,
	} {
		_, err := db.Exec(q)
		require.NoError(t, err, q)
	}
	require.ErrorIs(t, r.Personne(ctx, patron, hubPatron), ErrEncoreMembre)
	require.Equal(t, 1, compte(t, db, `SELECT count(*) FROM user_sessions WHERE user_id = $1`, patron), "refusé, rien n'a bougé")
	_, err := db.Exec(`DELETE FROM user_workspaces WHERE user_id = '` + patron + `'`)
	require.NoError(t, err)
	require.Error(t, r.Personne(ctx, patron, hubMembre), "l'identifiant du Hub doit être le sien")
	require.NoError(t, r.Personne(ctx, patron, hubPatron))
	require.Zero(t, compte(t, db, `SELECT count(*) FROM users WHERE id IN ($1, $2)`, patron, cle), "sa fiche et la clé qu'elle a fait créer")
	require.Zero(t, compte(t, db, `SELECT count(*) FROM user_sessions WHERE user_id = $1`, patron))
	require.Equal(t, 1, compte(t, db, `SELECT count(*) FROM agent_install_tokens`), "le jeton d'une autre personne reste")
	require.Equal(t, 2, compte(t, db, `SELECT count(*) FROM users WHERE id IN ($1, $2)`, membre, cleDeux))
}

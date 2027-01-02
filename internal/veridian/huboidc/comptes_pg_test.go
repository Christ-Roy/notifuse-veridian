package huboidc

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// Les requêtes de connexion sur une VRAIE base (02/01/2027). Du 11/12/2026 au 02/01/2027, ByEmail comparait un UUID à une chaîne vide : toute personne
// sans compte relié recevait une erreur au lieu d'être reliée ou refusée proprement. Les autres essais emploient un faux magasin.
func baseSysteme(t *testing.T) *sql.DB {
	t.Helper()
	return testpg.System(t, func(db *sql.DB) error {
		if err := database.InitializeDatabase(db, ""); err != nil {
			return err
		}
		_, err := veridianmig.Default.ApplySystem(context.Background(), db)
		return err
	})
}

func TestSQLAccounts_VraieBase(t *testing.T) {
	ctx := context.Background()
	db := baseSysteme(t)
	s := &SQLAccounts{DB: db}
	const relie, libre, ferme = "00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002", "00000000-0000-0000-0000-000000000003"
	const hubA, hubB = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	for _, u := range []struct {
		id, email string
		hub       any
		supprime  bool
	}{{relie, "relie@x.test", hubA, false}, {libre, "Libre@x.test", nil, false}, {ferme, "ferme@x.test", nil, true}} {
		_, err := db.Exec(`INSERT INTO users (id,type,email,hub_user_id,hub_deleted_at,created_at,updated_at) VALUES ($1,'user',$2,$3,CASE WHEN $4 THEN NOW() END,NOW(),NOW())`,
			u.id, u.email, u.hub, u.supprime)
		require.NoError(t, err)
	}
	a, err := s.ByEmail(ctx, "relie@x.test")
	require.NoError(t, err)
	require.Equal(t, Account{UserID: relie, Email: "relie@x.test", HubUserID: hubA}, a)
	_, err = s.ByEmail(ctx, "personne@x.test")
	require.ErrorIs(t, err, ErrNoAccount, "personne sans compte : un refus propre, pas une panne")
	_, err = s.ByHubUserID(ctx, hubB)
	require.ErrorIs(t, err, ErrNoAccount)

	a, err = s.ByEmail(ctx, "libre@x.test")
	require.NoError(t, err)
	require.Empty(t, a.HubUserID)
	require.NoError(t, s.Link(ctx, a.UserID, hubB))
	a, err = s.ByHubUserID(ctx, hubB)
	require.NoError(t, err)
	require.Equal(t, libre, a.UserID)
	require.ErrorIs(t, s.Link(ctx, relie, hubB), ErrNoAccount, "un compte relié ne change jamais de personne")
	require.ErrorIs(t, s.Link(ctx, ferme, "33333333-3333-4333-8333-333333333333"), ErrNoAccount, "compte supprimé")
	a, err = s.ByEmail(ctx, "ferme@x.test")
	require.NoError(t, err)
	require.True(t, a.Closed)
}

func compte(t *testing.T, db *sql.DB, n, email string, hub any, supprime bool) string {
	t.Helper()
	id := "00000000-0000-0000-0000-00000000000" + n
	_, err := db.Exec(`INSERT INTO users (id,type,email,hub_user_id,hub_deleted_at,created_at,updated_at) VALUES ($1,'user',$2,$3,CASE WHEN $4 THEN NOW() END,NOW(),NOW())`, id, email, hub, supprime)
	require.NoError(t, err)
	return id
}

func liens(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.Query(`SELECT id, hub_user_id::text FROM users WHERE hub_user_id IS NOT NULL`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id, hub string
		require.NoError(t, rows.Scan(&id, &hub))
		out[id] = hub
	}
	return out
}

// Le rattachement de bout en bout sur une vraie base (exigences de la parente, 02/01/2027) : adresse prouvée et compte sans lien, sinon rien ne s'écrit.
func TestResolve_VraieBase_RattacheOuRefuse(t *testing.T) {
	ctx := context.Background()
	const moi, autre = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	db := baseSysteme(t)
	h := &Handlers{Accounts: &SQLAccounts{DB: db}}
	libre := compte(t, db, "1", "Libre@x.test", nil, false)
	pris := compte(t, db, "2", "pris@x.test", autre, false)
	parti := compte(t, db, "3", "parti@x.test", "33333333-3333-4333-8333-333333333333", true)
	d1, d2 := compte(t, db, "4", "double@x.test", nil, false), compte(t, db, "5", "Double@x.test", nil, false)
	_, err := db.Exec(`INSERT INTO workspaces (id,name,created_at,updated_at) VALUES ('actif','a',NOW(),NOW()),('efface','e',NOW(),NOW())`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO veridian_plan (workspace_id, deleted_at) VALUES ('actif', NULL), ('efface', NOW())`)
	require.NoError(t, err)
	for _, ws := range []string{"actif", "efface"} {
		_, err = db.Exec(`INSERT INTO user_workspaces (user_id,workspace_id,role,created_at,updated_at) VALUES ($1,$2,'owner',NOW(),NOW())`, pris, ws)
		require.NoError(t, err)
	}
	avant := liens(t, db)
	for _, c := range []struct {
		email, raison string
		prouvee       bool
		comptes       []string
	}{
		{"libre@x.test", ReasonUnproven, false, nil},
		{"pris@x.test", ReasonOtherPerson, true, []string{pris}},
		{"parti@x.test", ReasonDeleted, true, []string{parti}},
		{"double@x.test", ReasonAmbiguous, true, []string{d1, d2}},
		{"personne@x.test", ReasonNoAccount, true, nil},
	} {
		_, err := h.resolve(ctx, &IDClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: moi}, Email: c.email, EmailVerified: c.prouvee})
		var refus *Refusal
		require.ErrorAs(t, err, &refus, c.email)
		require.Equal(t, c.raison, refus.Reason, c.email)
		require.Equal(t, c.comptes, refus.UserIDs, c.email)
	}
	require.Equal(t, avant, liens(t, db), "un refus n'écrit rien")
	espaces, err := h.Accounts.Workspaces(ctx, []string{pris})
	require.NoError(t, err)
	require.Equal(t, []string{"actif"}, espaces)

	acc, err := h.resolve(ctx, &IDClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: moi}, Email: "libre@x.test", EmailVerified: true})
	require.NoError(t, err)
	require.Equal(t, libre, acc.UserID)
	require.Equal(t, moi, liens(t, db)[libre])
	acc, err = h.resolve(ctx, &IDClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: moi}, Email: "changee@x.test", EmailVerified: false})
	require.NoError(t, err, "reliée : l'adresse ne compte plus")
	require.Equal(t, libre, acc.UserID)
}

// Connexions simultanées : un seul lien. La même personne entre à chaque fois ; deux personnes qui visent le même compte, une seule l'obtient.
func TestResolve_VraieBase_Simultanees(t *testing.T) {
	ctx := context.Background()
	db := baseSysteme(t)
	db.SetMaxOpenConns(16)
	h := &Handlers{Accounts: &SQLAccounts{DB: db}}
	lancer := func(n int, f func(i int) error) []error {
		errs, pret, fini := make([]error, n), make(chan struct{}), make(chan struct{}, n)
		for i := 0; i < n; i++ {
			go func() { <-pret; errs[i] = f(i); fini <- struct{}{} }()
		}
		close(pret)
		for i := 0; i < n; i++ {
			<-fini
		}
		return errs
	}
	seule := compte(t, db, "1", "seule@x.test", nil, false)
	const moi = "11111111-1111-4111-8111-111111111111"
	for _, err := range lancer(12, func(int) error {
		_, err := h.resolve(ctx, &IDClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: moi}, Email: "seule@x.test", EmailVerified: true})
		return err
	}) {
		require.NoError(t, err, "la même personne, dans deux onglets")
	}
	require.Equal(t, map[string]string{seule: moi}, liens(t, db))

	dispute := compte(t, db, "2", "dispute@x.test", nil, false)
	qui := func(i int) string { return fmt.Sprintf("44444444-4444-4444-8444-4444444444%02d", i) }
	gagnant := ""
	for i, err := range lancer(12, func(i int) error {
		_, err := h.resolve(ctx, &IDClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: qui(i)}, Email: "dispute@x.test", EmailVerified: true})
		return err
	}) {
		if err == nil {
			require.Empty(t, gagnant, "deux personnes pour un compte")
			gagnant = qui(i)
			continue
		}
		var refus *Refusal
		require.ErrorAs(t, err, &refus)
		require.Equal(t, ReasonOtherPerson, refus.Reason)
	}
	require.NotEmpty(t, gagnant)
	require.Equal(t, gagnant, liens(t, db)[dispute])
}

// croisement suspend UNE connexion juste avant une lecture ou une écriture, sur la vraie base, le temps qu'une autre passe entièrement.
type croisement struct {
	*SQLAccounts
	avant string // « lecture par adresse » ou « lien »
	passe func()
}

func (c *croisement) ByEmail(ctx context.Context, email string) (Account, error) {
	if c.avant == "lecture par adresse" {
		c.passe()
	}
	return c.SQLAccounts.ByEmail(ctx, email)
}

func (c *croisement) Link(ctx context.Context, userID, hubUserID string) error {
	if c.avant == "lien" {
		c.passe()
	}
	return c.SQLAccounts.Link(ctx, userID, hubUserID)
}

// Deux connexions qui se croisent au point exact, à chaque fois. La même personne entre des deux côtés ; une autre personne est refusée, et le lien
// posé par la première arrivée ne bouge pas.
func TestResolve_VraieBase_CroisementExact(t *testing.T) {
	ctx := context.Background()
	db := baseSysteme(t)
	vraie := &SQLAccounts{DB: db}
	const moi, autre = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	entrer := func(a Accounts, qui, adresse string) (Account, error) {
		return (&Handlers{Accounts: a}).resolve(ctx, &IDClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: qui}, Email: adresse, EmailVerified: true})
	}
	refusee := func(err error) {
		t.Helper()
		var refus *Refusal
		require.ErrorAs(t, err, &refus)
		require.Equal(t, ReasonOtherPerson, refus.Reason)
	}
	for i, avant := range []string{"lecture par adresse", "lien"} {
		for j, seconde := range []string{moi, autre} {
			_, err := db.Exec(`UPDATE users SET hub_user_id = NULL`)
			require.NoError(t, err)
			adresse := fmt.Sprintf("croise%d%d@x.test", i, j)
			id := compte(t, db, fmt.Sprintf("%d", 5+2*i+j), adresse, nil, false)
			passages := 0
			acc, err := entrer(&croisement{SQLAccounts: vraie, avant: avant, passe: func() {
				passages++
				_, e := entrer(vraie, seconde, adresse)
				require.NoError(t, e, "la connexion qui passe entre les deux entre normalement")
			}}, moi, adresse)
			require.Equal(t, 1, passages, "les deux connexions se sont vraiment croisées avant : %s", avant)
			if seconde == moi {
				require.NoError(t, err, "même personne, croisée avant : %s", avant)
				require.Equal(t, id, acc.UserID)
			} else {
				refusee(err)
			}
			require.Equal(t, seconde, liens(t, db)[id], "le lien de la première arrivée reste")
		}
	}

	// Un compte déjà relié à quelqu'un d'autre : deux connexions à la fois, deux refus, et le lien n'a pas bougé.
	_, err := db.Exec(`UPDATE users SET hub_user_id = NULL`)
	require.NoError(t, err)
	pris := compte(t, db, "9", "pris@x.test", nil, false)
	_, err = entrer(vraie, autre, "pris@x.test")
	require.NoError(t, err)
	_, err = entrer(&croisement{SQLAccounts: vraie, avant: "lecture par adresse", passe: func() {
		_, e := entrer(vraie, moi, "pris@x.test")
		refusee(e)
	}}, moi, "pris@x.test")
	refusee(err)
	require.Equal(t, autre, liens(t, db)[pris])
}

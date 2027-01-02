package hubusers

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Une personne supprimée au Hub se réinscrit avec la même adresse. L'ancienne fiche ne perd que l'adresse ; tout autre porteur garde la sienne.
func TestFreeDeletedAddress_VraieBase(t *testing.T) {
	ctx := context.Background()
	db := systemDB(t)
	s := &SQLStore{DB: db}
	const neuve, autre = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	id := func(n string) string { return "00000000-0000-0000-0000-00000000000" + n }
	for _, u := range []struct {
		n, typ, email string
		hub           any
		supprime      bool
	}{
		{"1", "user", "Partie@x.test", "aaaaaaaa-0000-4000-8000-000000000001", true},
		{"2", "user", "vivante@x.test", "aaaaaaaa-0000-4000-8000-000000000002", false}, // protège contre le vol de compte
		{"3", "user", "fermee@x.test", nil, true},                                      // compte local fermé à la main, jamais relié
		{"4", "api_key", "cle@x.test", "aaaaaaaa-0000-4000-8000-000000000004", true},
		{"5", "user", "deja@x.test", autre, false},
		{"6", "user", "ancienne@x.test", "aaaaaaaa-0000-4000-8000-000000000006", true},
	} {
		_, err := db.Exec(`INSERT INTO users (id,type,email,hub_user_id,hub_deleted_at,created_at,updated_at) VALUES ($1,$2,$3,$4,CASE WHEN $5 THEN NOW() END,NOW(),NOW())`,
			id(u.n), u.typ, u.email, u.hub, u.supprime)
		require.NoError(t, err, u.email)
	}
	_, err := db.Exec(`INSERT INTO workspaces (id,name,created_at,updated_at) VALUES ('ancien','ancien',NOW(),NOW())`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO user_workspaces (user_id,workspace_id,role,created_at,updated_at) VALUES ($1,'ancien','owner',NOW(),NOW())`, id("1"))
	require.NoError(t, err)

	for nom, c := range map[string]struct{ hub, email string }{
		"compte vivant":                {neuve, "vivante@x.test"},
		"compte local jamais relié":    {neuve, "fermee@x.test"},
		"clé":                          {neuve, "cle@x.test"},
		"la même personne":             {"aaaaaaaa-0000-4000-8000-000000000001", "partie@x.test"},
		"la personne a déjà un compte": {autre, "ancienne@x.test"},
		"sans identité":                {"", "partie@x.test"},
		"sans adresse":                 {neuve, " "},
		"adresse inconnue":             {neuve, "personne@x.test"},
	} {
		old, err := s.FreeDeletedAddress(ctx, c.hub, c.email)
		require.NoError(t, err, nom)
		require.Empty(t, old, nom)
	}

	old, err := s.FreeDeletedAddress(ctx, neuve, " partie@X.test ")
	require.NoError(t, err)
	require.Equal(t, id("1"), old)
	var email, hub, role string
	var supprime bool
	require.NoError(t, db.QueryRow(`SELECT u.email, u.hub_user_id, u.hub_deleted_at IS NOT NULL, w.role FROM users u JOIN user_workspaces w ON w.user_id = u.id WHERE u.id = $1`, old).
		Scan(&email, &hub, &supprime, &role))
	require.True(t, strings.HasSuffix(email, "@compte-supprime.invalid"), email)
	require.Equal(t, "aaaaaaaa-0000-4000-8000-000000000001", hub, "l'identité de l'ancienne fiche n'est jamais réécrite")
	require.True(t, supprime)
	require.Equal(t, "owner", role, "l'ancien espace reste à l'ancienne fiche")
	_, err = db.Exec(`INSERT INTO users (id,type,email,hub_user_id,created_at,updated_at) VALUES ($1,'user','partie@x.test',$2,NOW(),NOW())`, id("7"), neuve)
	require.NoError(t, err, "la nouvelle personne prend l'adresse")
	old, err = s.FreeDeletedAddress(ctx, neuve, "partie@x.test")
	require.NoError(t, err)
	require.Empty(t, old, "rejoué : rien ne bouge")
}

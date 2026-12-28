package adressesmortes

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormaliserEtLignee(t *testing.T) {
	for in, want := range map[string]string{" Piege.FR. ": "piege.fr", "café.fr": "xn--caf-dma.fr", "xn--caf-dma.fr": "xn--caf-dma.fr", "fr": "", "a@b.fr": "", "http://x.fr": "", "": ""} {
		assert.Equal(t, want, normaliser(in), in)
	}
	assert.Equal(t, []string{"a.b.c.fr", "b.c.fr", "c.fr"}, lignee("a.b.c.fr"))
	assert.Empty(t, lignee("fr"))
}

func TestRefuser(t *testing.T) {
	for d, want := range map[string]string{
		"gmail.com": RaisonMessagerie, "orange.fr": RaisonMessagerie, "yahoo.es": RaisonMessagerie, "hotmail.co.uk": RaisonMessagerie, "veridian.site": RaisonMessagerie,
		"github.io": RaisonSuffixe, "co.uk": RaisonSuffixe, "blogspot.com": RaisonSuffixe,
		"piege.fr": "", "machin.github.io": "", "mail.piege.co.uk": "",
	} {
		assert.Equal(t, want, refuser(d), d)
	}
}

func dom(d string, retiree bool) Piege {
	return Piege{Genre: "domaine", Domaine: d, Motif: MotifPiege, Constate: time.Now(), Retiree: retiree}
}

func TestDeposer_Domaines(t *testing.T) {
	s, ctx := baseSysteme(t), context.Background()
	present := func(context.Context) (map[string]int, error) {
		return map[string]int{"gros.fr": 21, "juste.fr": 20}, nil
	}
	d, err := s.Deposer(ctx, []Piege{dom("Piege.fr", false), dom("piege.fr", false), dom("gros.fr", false), dom("juste.fr", false), dom("gmail.com", false), dom("github.io", false), dom("pas un domaine", false)}, present)
	require.NoError(t, err)
	assert.Equal(t, int64(2), d.Appliquees)
	assert.Equal(t, int64(1), d.Inchangees, "le même domaine deux fois")
	assert.ElementsMatch(t, []ARelire{{"gros.fr", RaisonContacts, 21}, {"gmail.com", RaisonMessagerie, 0}, {"github.io", RaisonSuffixe, 0}, {"pas un domaine", RaisonIllisible, 0}}, d.ARelire)

	m, err := s.Mortes(ctx, []string{"a@piege.fr", "b@Sous.PIEGE.fr", "c@autrepiege.fr", "d@gros.fr", "e@juste.fr", "f@gmail.com"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a@piege.fr": MotifPiege, "b@Sous.PIEGE.fr": MotifPiege, "e@juste.fr": MotifPiege}, m)

	d, err = s.Deposer(ctx, []Piege{dom("piege.fr", true)}, func(context.Context) (map[string]int, error) { return nil, errors.New("inutile pour lever") })
	require.NoError(t, err)
	assert.Equal(t, int64(1), d.Retirees)
	motif, err := s.Morte(ctx, "a@piege.fr")
	require.NoError(t, err)
	assert.Empty(t, motif)

	// Compte incomplet : rien n'est appliqué, pas même les adresses du lot.
	_, err = s.Deposer(ctx, []Piege{{Genre: "adresse", Empreinte: Empreinte("z@z.fr"), Motif: MotifPiege, Constate: time.Now()}, dom("autre.fr", false)},
		func(context.Context) (map[string]int, error) { return nil, errors.New("base illisible") })
	require.Error(t, err)
	motif, _ = s.Morte(ctx, "z@z.fr")
	assert.Empty(t, motif)
}

func TestCompterPresents_SousDomainesEtTousEspaces(t *testing.T) {
	a, b := baseEspace(t), baseEspace(t)
	for db, l := range map[*sql.DB][]string{a: {"x@Piege.fr", "y@sous.piege.fr", "z@autre.fr"}, b: {"x@piege.fr"}} {
		for _, e := range l {
			_, err := db.Exec(`INSERT INTO contacts (email) VALUES ($1)`, e)
			require.NoError(t, err)
		}
	}
	n, err := CompterPresents(context.Background(), []*sql.DB{a, b})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"piege.fr": 3, "sous.piege.fr": 1, "autre.fr": 1}, n)
}

// Un domaine levé rouvre les inscriptions qu'il avait fermées, sauf celles qu'un autre motif tient encore.
func TestRouvrir_DomaineLeve(t *testing.T) {
	s, db, ctx := baseSysteme(t), baseEspace(t), context.Background()
	_, err := db.Exec(`INSERT INTO lists (id, name) VALUES ('l', 'L')`)
	require.NoError(t, err)
	for _, e := range []string{"a@piege.fr", "morte@piege.fr"} {
		_, err = db.Exec(`INSERT INTO contacts (email) VALUES ($1)`, e)
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO contact_lists (email, list_id, status) VALUES ($1, 'l', 'active')`, e)
		require.NoError(t, err)
	}
	rien := func(context.Context) (map[string]int, error) { return nil, nil }
	_, err = s.Deposer(ctx, []Piege{dom("piege.fr", false)}, rien)
	require.NoError(t, err)
	_, err = s.Inscrire(ctx, []Entree{{Empreinte("morte@piege.fr"), MotifBoite, time.Now()}}, "rebond")
	require.NoError(t, err)
	n, err := s.Fermer(ctx, db, []string{"a@piege.fr", "morte@piege.fr"})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"adresse_non_utilisable": 2}, n)
	_, err = s.Deposer(ctx, []Piege{dom("piege.fr", true)}, rien)
	require.NoError(t, err)
	r, err := s.Rouvrir(ctx, db, Sorties{domaines: map[string]bool{"piege.fr": true}})
	require.NoError(t, err)
	assert.Equal(t, int64(1), r)
	var statut string
	require.NoError(t, db.QueryRow(`SELECT status FROM contact_lists WHERE email = 'morte@piege.fr'`).Scan(&statut))
	assert.Equal(t, "bounced", statut)
}

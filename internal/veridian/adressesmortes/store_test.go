package adressesmortes

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// Les exemples du contrat avec ODH : les deux côtés doivent calculer la même chose. Ne jamais les changer d'un seul côté.
func TestEmpreinte_ContratODH(t *testing.T) {
	for adresse, want := range map[string]string{
		"contact@exemple.fr":            "4f9f74bf0ec9bd620afd49d81f0d5b98db67b449714228a286b7393307695a2b",
		"  Jean.Dupont@Exemple.FR \t":   "6ae70714ca3d84e03e584e4cc0b1743d32fe8cb833e6419e4e6651d9e0be56a6",
		"jean dupont@exemple.fr":        "9622122cb95c8e610a2a3298b702d4db0fac300f471df789b8aea717a4e38abc", // blanc au milieu : gardé
		"mailto:contact@exemple.fr\r\n": "4002bf048565dac5b6a570984b1fb7533faa2be56238f7e191c424d0ece87b3a", // préfixe : gardé
	} {
		assert.Equal(t, want, Empreinte(adresse), "%q", adresse)
	}
	assert.NotEqual(t, Empreinte("a@b.fr"), Empreinte("a@b.fr\u00a0"), "un blanc insécable n'est pas retiré")
}

func TestPublicMotif(t *testing.T) {
	assert.Equal(t, "adresse_non_utilisable", PublicMotif(MotifPiege))
	assert.Equal(t, MotifBoite, PublicMotif(MotifBoite))
}

func baseSysteme(t *testing.T) *Store {
	t.Helper()
	db := testpg.System(t, func(db *sql.DB) error {
		for _, s := range veridianmig.Default.List() {
			if s.Number == 104 {
				for _, q := range s.System {
					if _, err := db.Exec(q); err != nil {
						return err
					}
				}
				return nil
			}
		}
		return sql.ErrNoRows
	})
	return &Store{DB: db}
}

func baseEspace(t *testing.T) *sql.DB {
	t.Helper()
	return testpg.System(t, func(db *sql.DB) error {
		if err := database.InitializeWorkspaceDatabase(db); err != nil {
			return err
		}
		_, err := veridianmig.Default.ApplyWorkspace(context.Background(), db, "ws")
		return err
	})
}

func TestStore_VieDUneAdresse(t *testing.T) {
	s, ctx := baseSysteme(t), context.Background()
	hier := time.Now().Add(-24 * time.Hour)
	a, b, p := Empreinte("a@x.fr"), Empreinte("b@x.fr"), Empreinte("p@x.fr")

	neuves, err := s.Inscrire(ctx, []Entree{{a, MotifBoite, hier}, {a, MotifBoite, hier.Add(-time.Hour)}, {b, MotifDomaine, hier}}, "rebond")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{a, b}, neuves)
	neuves, err = s.Inscrire(ctx, []Entree{{a, MotifBoite, hier}}, "rebond")
	require.NoError(t, err)
	assert.Empty(t, neuves, "le même rebond relu ne change rien")

	mortes, err := s.Mortes(ctx, []string{"A@x.fr ", "b@x.fr", "vivante@x.fr"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"A@x.fr ": MotifBoite, "b@x.fr": MotifDomaine}, mortes)

	// Une preuve de vie d'AVANT le constat ne retire rien ; d'après, si.
	r, err := s.Retirer(ctx, []string{a}, []time.Time{hier.Add(-time.Hour)}, "signe_de_vie")
	require.NoError(t, err)
	assert.Empty(t, r)
	r, err = s.Retirer(ctx, []string{a}, []time.Time{hier.Add(time.Hour)}, "signe_de_vie")
	require.NoError(t, err)
	assert.Equal(t, []string{a}, r)
	m, err := s.Morte(ctx, "a@x.fr")
	require.NoError(t, err)
	assert.Empty(t, m)

	// Le vieux rebond, relu au tour suivant, ne la ferme pas à nouveau ; un rebond neuf, si.
	neuves, _ = s.Inscrire(ctx, []Entree{{a, MotifBoite, hier}}, "rebond")
	assert.Empty(t, neuves)
	neuves, _ = s.Inscrire(ctx, []Entree{{a, MotifBoite, time.Now().Add(time.Minute)}}, "rebond")
	assert.Equal(t, []string{a}, neuves)

	// Un piège : posé par ODH, il ne sort ni sur un signe de vie ni par un rebond ; ODH seul le reprend.
	piege := func(e string, retiree bool) Piege {
		return Piege{Genre: "adresse", Empreinte: e, Motif: MotifPiege, Constate: time.Now(), Retiree: retiree}
	}
	n, err := s.Deposer(ctx, []Piege{piege(p, false), piege(b, false), piege(p, false)}, nil)
	require.NoError(t, err)
	assert.Equal(t, Depot{Appliquees: 2, Inchangees: 1, ARelire: []ARelire{}}, n)
	r, _ = s.Retirer(ctx, []string{p}, []time.Time{time.Now().Add(time.Hour)}, "signe_de_vie")
	assert.Empty(t, r)
	_, _ = s.Inscrire(ctx, []Entree{{p, MotifBoite, time.Now().Add(time.Hour)}}, "rebond")
	m, _ = s.Morte(ctx, "p@x.fr")
	assert.Equal(t, MotifPiege, m)
	n, err = s.Deposer(ctx, []Piege{piege(p, true), piege(a, true)}, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n.Retirees, "ODH ne lève que des pièges, jamais une boîte inexistante")
}

func TestStore_Page_ParcourtToutUneFois(t *testing.T) {
	s, ctx := baseSysteme(t), context.Background()
	var es []Entree
	for _, l := range strings.Split("abcdefg", "") {
		es = append(es, Entree{Empreinte(l + "@x.fr"), MotifBoite, time.Now()})
	}
	_, err := s.Inscrire(ctx, es, "rebond")
	require.NoError(t, err)
	l, err := s.Page(ctx, time.Time{}, time.Time{}, "", 10)
	require.NoError(t, err)
	assert.Empty(t, l, "les cinq dernières secondes attendent")
	_, err = s.DB.Exec(`UPDATE veridian_adresse_morte SET maj_le = '2026-12-01T00:00:00Z'`) // même date pour tous : l'empreinte départage
	require.NoError(t, err)
	vues, maj, emp := map[string]bool{}, time.Time{}, ""
	for i := 0; i < 10; i++ {
		l, err := s.Page(ctx, time.Time{}, maj, emp, 3)
		require.NoError(t, err)
		if len(l) == 0 {
			break
		}
		for _, x := range l {
			assert.False(t, vues[x.Empreinte], "ligne rendue deux fois")
			vues[x.Empreinte] = true
		}
		maj, emp = l[len(l)-1].Maj, l[len(l)-1].Empreinte
	}
	assert.Len(t, vues, 7)
	l, err = s.Page(ctx, time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), time.Time{}, "", 10)
	require.NoError(t, err)
	assert.Empty(t, l, "depuis")
}

package sharedspace

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/stretchr/testify/require"
)

func systeme(t *testing.T) *sql.DB {
	t.Helper()
	return testpg.System(t, func(db *sql.DB) error {
		for _, m := range veridianmig.Default.List() {
			if m.Number == 108 || m.Number == 115 { // placement, puis tables de l'outil de déplacement, lues par Erase
				for _, q := range m.System {
					if _, err := db.Exec(q); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// La migration et ce paquet décrivent la même table : sinon la production aurait un autre schéma que les tests.
func TestStatements_IdentiquesALaMigration(t *testing.T) {
	for _, s := range veridianmig.Default.List() {
		if s.Number == 108 {
			require.Equal(t, Statements, s.System)
			return
		}
	}
	t.Fatal("migration V108 absente")
}

func TestPlaces_NaissanceCacheEtEffacement(t *testing.T) {
	db := systeme(t)
	ctx := context.Background()
	now := time.Now()
	p := NewPlaces(db)
	p.now = func() time.Time { return now }
	lire := func(id string, certain bool) State {
		s, err := p.State(ctx, id, certain)
		require.NoError(t, err)
		return s
	}
	require.Equal(t, Dedicated, lire("a", false))
	require.NoError(t, Born(ctx, db, "a"))
	require.Equal(t, Dedicated, lire("a", false), "cache encore frais")
	require.Equal(t, Shared, lire("a", true), "avant d'ouvrir une base dédiée, la table fait foi")
	require.ErrorIs(t, Born(ctx, db, "a"), ErrExists)

	known, err := Erase(ctx, db, "a")
	require.NoError(t, err)
	require.True(t, known)
	now = now.Add(Refresh + time.Second)
	require.Equal(t, Erasing, lire("a", false))
	require.ErrorIs(t, Born(ctx, db, "a"), ErrExists, "l'identifiant ne se reprend pas tant que ses lignes existent")
	known, err = Erase(ctx, db, "inconnu")
	require.NoError(t, err)
	require.False(t, known)
	ids, err := Living(ctx, db)
	require.NoError(t, err)
	require.Empty(t, ids)
}

// Base système muette : le cache sert une minute, puis l'erreur remonte. Jamais « dédié » par défaut : une base vide serait créée.
func TestPlaces_BaseSystemeMuette(t *testing.T) {
	db := systeme(t)
	ctx := context.Background()
	require.NoError(t, Born(ctx, db, "a"))
	now := time.Now()
	p := NewPlaces(db)
	p.now = func() time.Time { return now }
	_, err := p.State(ctx, "a", false)
	require.NoError(t, err)
	_, err = db.Exec(`ALTER TABLE veridian_espace_partage RENAME TO ailleurs`)
	require.NoError(t, err)
	now = now.Add(30 * time.Second)
	s, err := p.State(ctx, "a", true)
	require.NoError(t, err)
	require.Equal(t, Shared, s)
	_, err = p.State(ctx, "inconnu", true)
	require.Error(t, err)
	now = now.Add(time.Minute)
	_, err = p.State(ctx, "a", false)
	require.Error(t, err)
	_, err = NewPlaces(db).State(ctx, "a", false)
	require.Error(t, err)
}

func TestSweep_DeuxPassesEtRejouable(t *testing.T) {
	db := systeme(t)
	ctx := context.Background()
	for _, id := range []string{"vivant", "mort"} {
		require.NoError(t, Born(ctx, db, id))
	}
	_, err := Erase(ctx, db, "mort")
	require.NoError(t, err)
	restes := []int64{100, 3, 0} // lignes trouvées à chaque passe : une écriture en vol en laisse trois
	var panne error
	var vus []string
	efface := func(_ context.Context, id string) (int64, error) {
		vus = append(vus, id)
		if panne != nil {
			return 0, panne
		}
		n := restes[0]
		restes = restes[1:]
		return n, nil
	}
	passe := func() []string {
		freed, err := Sweep(ctx, db, efface)
		if panne == nil {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, panne)
		}
		return freed
	}
	vieillir := func() {
		_, err := db.Exec(`UPDATE veridian_espace_partage SET efface_le = efface_le - interval '2 minutes', vide_le = vide_le - interval '2 minutes'`)
		require.NoError(t, err)
	}
	require.Empty(t, passe())
	require.Empty(t, vus, "trop tôt : l'autre exemplaire a peut-être encore une requête en vol")
	vieillir()
	panne = errors.New("coupure")
	require.Empty(t, passe())
	panne = nil
	require.Empty(t, passe(), "première passe")
	require.Empty(t, passe())
	require.Len(t, vus, 2, "la seconde attend le délai")
	vieillir()
	require.Empty(t, passe(), "trois lignes trouvées : pas encore vide")
	vieillir()
	require.Equal(t, []string{"mort"}, passe())
	require.NotContains(t, vus, "vivant")
	require.NoError(t, Born(ctx, db, "mort"), "l'identifiant est libre")
	ids, err := Living(ctx, db)
	require.NoError(t, err)
	require.Equal(t, []string{"mort", "vivant"}, ids)
}

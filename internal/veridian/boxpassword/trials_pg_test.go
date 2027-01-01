package boxpassword

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// migrated : une base neuve, passée par la vraie migration.
func migrated(t *testing.T, number int) *sql.DB {
	t.Helper()
	// 114 (fiche 134) : la colonne de date du premier refus, écrite par Pace depuis la 106.
	wanted := map[int]bool{number: true}
	if number == 106 {
		wanted[114] = true
	}
	return testpg.System(t, func(db *sql.DB) error {
		found := 0
		for _, spec := range veridianmig.Default.List() {
			if !wanted[spec.Number] {
				continue
			}
			found++
			for _, q := range spec.Workspace {
				if _, err := db.Exec(q); err != nil {
					return err
				}
			}
		}
		if found != len(wanted) {
			return errors.New("migration absente")
		}
		return nil
	})
}

// trialsStore : la vraie table, créée par la vraie migration.
func trialsStore(t *testing.T) (Store, *sql.DB) {
	t.Helper()
	db := migrated(t, 105)
	return Store{DB: func(context.Context, string) (*sql.DB, error) { return db, nil }}, db
}

func TestStore_Claim_UnRefusNeSeRejoueJamais(t *testing.T) {
	s, db := trialsStore(t)
	ctx, a, b := context.Background(), fingerprint("k", "a"), fingerprint("k", "b")
	claim := func(box, fp string) bool {
		ok, err := s.Claim(ctx, "ws", box, fp)
		require.NoError(t, err)
		return ok
	}
	later := func() {
		_, err := db.Exec(`UPDATE veridian_box_repair SET tried_at = tried_at - interval '10 minutes'`)
		require.NoError(t, err)
	}
	require.True(t, claim("boite", a))
	require.False(t, claim("boite", a), "essai en cours ailleurs")
	require.NoError(t, s.Record(ctx, "ws", "boite", a, outcomeRefused, ""))
	_, err := db.Exec(`UPDATE veridian_box_repair SET tried_at = tried_at - interval '1 year'`)
	require.NoError(t, err)
	require.False(t, claim("boite", a), "refusé : jamais rejoué, même un an après")
	require.True(t, claim("boite", b), "un autre mot de passe a son essai")
	require.True(t, claim("autre", a), "une autre boîte aussi")

	require.NoError(t, s.Record(ctx, "ws", "boite", b, outcomeUnclear, ""))
	require.False(t, claim("boite", b))
	later()
	require.True(t, claim("boite", b), "sans réponse du serveur : repris après dix minutes")
	require.False(t, claim("boite", b))
	later()
	require.True(t, claim("boite", b), "essai coupé par un redémarrage : repris aussi")
	require.NoError(t, s.Record(ctx, "ws", "boite", b, outcomeAccepted, "chiffré"))
	require.True(t, claim("boite", b), "accepté : il peut resservir")
	require.False(t, claim("boite", a), "le refus, lui, reste")
}

// Deux copies de l'app (et vingt relèves) voient le refus en même temps : une seule essaie.
func TestStore_Claim_UneSeuleCopieEssaie(t *testing.T) {
	s, _ := trialsStore(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.Claim(context.Background(), "ws", "boite", fingerprint("k", "a"))
			mu.Lock()
			defer mu.Unlock()
			if err == nil && ok {
				won++
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 1, won)
}

func TestStore_Record_GardeLAncienneValeur(t *testing.T) {
	s, db := trialsStore(t)
	ctx, fp := context.Background(), fingerprint("k", "a")
	require.NoError(t, s.Record(ctx, "ws", "boite", fp, outcomeAccepted, "ancienne chiffrée"))
	require.NoError(t, s.Record(ctx, "ws", "boite", fp, outcomeUnclear, ""))
	var outcome, previous string
	require.NoError(t, db.QueryRow(`SELECT outcome, previous_password FROM veridian_box_repair`).Scan(&outcome, &previous))
	require.Equal(t, outcomeUnclear, outcome)
	require.Equal(t, "ancienne chiffrée", previous, "un essai sans suite n'efface pas ce qui a été gardé")
	require.Error(t, s.Record(ctx, "ws", "boite", fp, "inventée", ""))

	broken := Store{DB: func(context.Context, string) (*sql.DB, error) { return nil, errors.New("espace injoignable") }}
	require.ErrorContains(t, broken.Record(ctx, "ws", "boite", fp, outcomeRefused, ""), "espace injoignable")
	_, err := broken.Claim(ctx, "ws", "boite", fp)
	require.ErrorContains(t, err, "espace injoignable")
}

func TestFingerprint_DependDeLaCle(t *testing.T) {
	require.Regexp(t, "^[0-9a-f]{64}$", fingerprint("k", "motdepasse"))
	require.NotEqual(t, fingerprint("k", "motdepasse"), fingerprint("autre", "motdepasse"))
	require.False(t, strings.Contains(fingerprint("k", "abcdef"), "abcdef"))
}

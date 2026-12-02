package queue

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func TestProviderClassRateLimiter_AllowRespectsRate(t *testing.T) {
	prl := NewProviderClassRateLimiter()

	// 1/min, burst 1 : le premier passe, le second est refusé immédiatement
	assert.True(t, prl.Allow("int-1", "google", 1))
	assert.False(t, prl.Allow("int-1", "google", 1))
}

func TestProviderClassRateLimiter_ClassesAreIndependent(t *testing.T) {
	prl := NewProviderClassRateLimiter()

	// Épuiser le bucket google
	require.True(t, prl.Allow("int-1", "google", 1))
	require.False(t, prl.Allow("int-1", "google", 1))

	// corporate sur la même intégration n'est PAS impacté
	assert.True(t, prl.Allow("int-1", "corporate", 1))

	// google sur une AUTRE intégration n'est pas impacté non plus
	// (la réputation est par identité émettrice)
	assert.True(t, prl.Allow("int-2", "google", 1))
}

func TestProviderClassRateLimiter_FractionalRates(t *testing.T) {
	prl := NewProviderClassRateLimiter()

	// 0.5/min (1 mail / 2 min) : accepté sans floor au 1/min
	limiter := prl.GetOrCreateLimiter("int-1", "google", 0.5)
	assert.Equal(t, rate.Limit(0.5/60.0), limiter.Limit())
}

func TestProviderClassRateLimiter_RateUpdate(t *testing.T) {
	prl := NewProviderClassRateLimiter()

	first := prl.GetOrCreateLimiter("int-1", "google", 60)
	second := prl.GetOrCreateLimiter("int-1", "google", 120)

	// Même limiter (pas de recréation), débit mis à jour en place
	assert.Same(t, first, second)
	assert.Equal(t, rate.Limit(2.0), second.Limit())
}

func TestProviderClassRateLimiter_InvalidRateFallsBackToFloor(t *testing.T) {
	prl := NewProviderClassRateLimiter()

	// Débit invalide : plancher 1/min, jamais de blocage définitif ni panic
	limiter := prl.GetOrCreateLimiter("int-1", "google", 0)
	assert.Equal(t, rate.Limit(1.0/60.0), limiter.Limit())

	limiter = prl.GetOrCreateLimiter("int-1", "microsoft", -5)
	assert.Equal(t, rate.Limit(1.0/60.0), limiter.Limit())
}

// Le providerClassLimiter est UNIQUE et PARTAGÉ entre toutes les goroutines
// workspace du worker pool (worker.go:processAllWorkspaces lance jusqu'à
// WorkerCount workspaces en parallèle). On doit prouver l'absence de data race
// sous accès concurrent : Allow/GetOrCreateLimiter (création + SetLimit) +
// GetStats (Range) + Clear, sur des clés partagées ET distinctes. À lancer avec
// -race (CI : go test -race).
func TestProviderClassRateLimiter_ConcurrentAccessNoRace(t *testing.T) {
	prl := NewProviderClassRateLimiter()

	const goroutines = 24
	const iterations = 400
	classes := []string{"google", "microsoft", "yahoo_aol", "freemail_fr", "corporate"}

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(g int) {
			defer wg.Done()
			// Moitié des goroutines tapent une intégration PARTAGÉE (contention
			// max sur les mêmes buckets), l'autre moitié une intégration propre.
			integrationID := "shared-int"
			if g%2 == 0 {
				integrationID = fmt.Sprintf("int-%d", g)
			}
			for i := 0; i < iterations; i++ {
				class := classes[i%len(classes)]
				// Débit qui varie → force des SetLimit concurrents sur un bucket
				// éventuellement partagé (le chemin TOCTOU du Load-hit).
				rate := float64(1 + i%120)
				prl.Allow(integrationID, class, rate)
				if i%50 == 0 {
					_ = prl.GetStats()
				}
				if i%97 == 0 {
					prl.Clear()
				}
			}
		}(g)
	}
	wg.Wait()

	// Pas d'assertion fonctionnelle (les débits sont chaotiques par design) :
	// le seul critère est l'absence de race/panic, garanti par -race + le fait
	// d'arriver ici sans crash.
	_ = prl.GetStats()
}

func TestProviderClassRateLimiter_GetStatsAndClear(t *testing.T) {
	prl := NewProviderClassRateLimiter()

	prl.Allow("int-1", "google", 60)
	prl.Allow("int-1", "corporate", 600)

	stats := prl.GetStats()
	require.Len(t, stats, 2)
	require.Contains(t, stats, "int-1|google")
	require.Contains(t, stats, "int-1|corporate")
	assert.Equal(t, 60.0, stats["int-1|google"].RatePerMinute)
	assert.Equal(t, 600.0, stats["int-1|corporate"].RatePerMinute)

	prl.Clear()
	assert.Empty(t, prl.GetStats())
}

// --- Fiche 62 : PeekSeeded doit toujours répondre comme AllowSeeded SANS rien changer ---

func TestProviderClassRateLimiter_PeekSeededAgreesWithAllowSeededInEveryState(t *testing.T) {
	recent := func() bool { return true }
	for _, tc := range []struct {
		name  string
		setup func(prl *ProviderClassRateLimiter)
		seed  func() bool
		want  bool
	}{
		{"jamais touché, aucun envoi récent", func(*ProviderClassRateLimiter) {}, nil, true},
		{"jamais touché, envoi récent durable", func(*ProviderClassRateLimiter) {}, recent, false},
		{"touché, jeton disponible, l'amorce est ignorée", func(prl *ProviderClassRateLimiter) { prl.GetOrCreateLimiter("i", "google", 0.5) }, recent, true},
		{"touché, jeton consommé", func(prl *ProviderClassRateLimiter) { prl.Allow("i", "google", 0.5) }, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peeker, taker := NewProviderClassRateLimiter(), NewProviderClassRateLimiter()
			tc.setup(peeker)
			tc.setup(taker)

			peek := peeker.PeekSeeded("i", "google", 0.5, tc.seed)
			allow := taker.AllowSeeded("i", "google", 0.5, tc.seed)
			assert.Equal(t, tc.want, peek)
			assert.Equal(t, allow, peek, "le peek doit prédire exactement la décision de l'appel réel")
		})
	}
}

func TestProviderClassRateLimiter_PeekSeededSeesTheRefillAndNeverConsumesIt(t *testing.T) {
	prl := NewProviderClassRateLimiter()
	require.True(t, prl.Allow("i", "google", 1200)) // 20 jetons/s, burst 1
	require.False(t, prl.PeekSeeded("i", "google", 1200, nil), "jeton vide juste après l'envoi")

	time.Sleep(120 * time.Millisecond) // 50 ms suffisent au réapprovisionnement
	assert.True(t, prl.PeekSeeded("i", "google", 1200, nil), "le jeton est revenu")
	assert.True(t, prl.PeekSeeded("i", "google", 1200, nil), "le peek ne l'a pas consommé")
	assert.True(t, prl.Allow("i", "google", 1200), "le vrai appel obtient encore son jeton")
}

// 02/12/2026 : la retenue d'instant d'envoi tient jusqu'à son échéance, puis se libère.
func TestProviderClassRateLimiter_HoldDisperses(t *testing.T) {
	prl := NewProviderClassRateLimiter()
	base := time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)
	key := providerClassKey("int-1", "security_gateway")

	_, held := prl.HoldRemaining(key, base)
	assert.False(t, held, "aucune retenue sans envoi précédent")

	prl.SetHold(key, base.Add(40*time.Minute))
	left, held := prl.HoldRemaining(key, base.Add(10*time.Minute))
	require.True(t, held)
	assert.Equal(t, 30*time.Minute, left)

	_, held = prl.HoldRemaining(key, base.Add(40*time.Minute))
	assert.False(t, held, "à l'échéance, la classe peut de nouveau envoyer")

	prl.Clear()
	_, held = prl.HoldRemaining(key, base.Add(10*time.Minute))
	assert.False(t, held, "Clear retire aussi les retenues")
}

// Simulation d'une journée sur une classe à 0,027/min (37,04 min nominal) : avec dispersion, les écarts varient et
// aucun n'est identique ; sans dispersion (pct=0, mutant), ils sont tous identiques au nominal.
func TestProviderClassHold_SimulatedGapsDispersed(t *testing.T) {
	cls := 0.027
	nominal := time.Duration(60.0 / cls * float64(time.Second))
	run := func(pct float64, draws []float64) []time.Duration {
		prl := NewProviderClassRateLimiter()
		key := providerClassKey("int-1", "security_gateway")
		now := time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)
		var last time.Time
		var gaps []time.Duration
		i := 0
		rng := func() float64 { v := draws[i%len(draws)]; i++; return v }
		for n := 0; n < 18; n++ {
			// le worker réessaie jusqu'à ce que la retenue soit échue
			for {
				if _, held := prl.HoldRemaining(key, now); !held {
					break
				}
				now = now.Add(time.Minute)
			}
			if !last.IsZero() {
				gaps = append(gaps, now.Sub(last))
			}
			last = now
			prl.SetHold(key, now.Add(time.Duration(float64(nominal)*veridianJitterFactorFor(pct, rng))))
		}
		return gaps
	}
	draws := []float64{0.02, 0.97, 0.45, 0.8, 0.12, 0.66, 0.31, 0.9, 0.05, 0.58, 0.74, 0.21, 0.99, 0.39, 0.1, 0.83, 0.5}
	dispersed := run(0.35, draws)
	distinct := map[time.Duration]bool{}
	for _, g := range dispersed {
		distinct[g.Round(time.Second)] = true
	}
	assert.Greater(t, len(distinct), len(dispersed)/2, "les écarts doivent se disperser")

	metronome := run(0, draws)
	for _, g := range metronome {
		assert.InDelta(t, float64(nominal), float64(g), float64(time.Minute), "mutant pct=0 : écart nominal figé")
	}
}

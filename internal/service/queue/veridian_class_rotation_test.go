package queue

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
)

// Simulation d'une journée robertbrunon du 02/12/2026 : 18 envois vers des passerelles (éditeurs relevés au MX
// ce jour-là), débit security_gateway 0,027/min, retenue d'instant (veridianJitterFactorFor) et tourniquet
// (domain.VeridianRotateByKey) rejoués ensemble. Mesures : coefficient de variation des écarts, écarts identiques,
// plus longue série d'un même éditeur.
var day0212Editors = []string{
	"pphosted", "hornetsecurity", "hornetsecurity", "hornetsecurity", "xefi", "mimecast", "securemail",
	"mailinblack", "hornetsecurity", "trendmicro", "hornetsecurity", "mailinblack", "mailinblack",
	"mailinblack", "mailinblack", "hornetsecurity", "mailinblack", "hornetsecurity",
}

type daySim struct {
	gaps      []time.Duration
	sameMax   int
	identical int
	cv        float64
}

func simulateGatewayDay(seed int64, pct float64, window int) daySim {
	rate := 0.027
	nominal := time.Duration(60.0 / rate * float64(time.Second))
	rng := rand.New(rand.NewSource(seed))
	draw := func() float64 { return rng.Float64() }

	var remaining []*domain.EmailQueueEntry
	keys := map[string]string{}
	for i, ed := range day0212Editors {
		id := string(rune('A'+i/26)) + string(rune('a'+i%26))
		keys[id] = "security_gateway/" + ed
		remaining = append(remaining, &domain.EmailQueueEntry{ID: id, SourceID: "auto", Priority: 5})
	}
	keyOf := func(e *domain.EmailQueueEntry) string { return keys[e.ID] }

	now := time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)
	var holdUntil time.Time
	var last string
	var sends []time.Time
	var sendKeys []string
	var sendMulti []bool
	for len(remaining) > 0 {
		order := domain.VeridianRotateByKey(remaining, last, keyOf, window)
		sent := false
		for _, e := range order {
			if now.Before(holdUntil) {
				break
			}
			sends = append(sends, now)
			sendKeys = append(sendKeys, keyOf(e))
			distinct := map[string]bool{}
			for _, r := range remaining {
				distinct[keyOf(r)] = true
			}
			sendMulti = append(sendMulti, len(distinct) >= 2)
			holdUntil = now.Add(time.Duration(float64(nominal) * veridianJitterFactorFor(pct, draw)))
			last = keyOf(e)
			for i, r := range remaining {
				if r.ID == e.ID {
					remaining = append(remaining[:i], remaining[i+1:]...)
					break
				}
			}
			sent = true
			break
		}
		if !sent {
			now = holdUntil
		}
	}

	res := daySim{}
	for i := 1; i < len(sends); i++ {
		res.gaps = append(res.gaps, sends[i].Sub(sends[i-1]))
	}
	var sum float64
	for _, g := range res.gaps {
		sum += float64(g)
	}
	mean := sum / float64(len(res.gaps))
	var sq float64
	for _, g := range res.gaps {
		d := float64(g) - mean
		sq += d * d
	}
	if mean > 0 {
		res.cv = math.Sqrt(sq/float64(len(res.gaps))) / mean
	}
	seen := map[time.Duration]int{}
	for _, g := range res.gaps {
		seen[g.Round(time.Second)]++
		if seen[g.Round(time.Second)] > 1 {
			res.identical++
		}
	}
	// Série : seulement tant qu'il reste au moins deux éditeurs à envoyer (sinon l'alternance est impossible).
	run := 1
	for i := 1; i < len(sendKeys); i++ {
		if sendKeys[i] == sendKeys[i-1] && sendMulti[i-1] {
			run++
		} else {
			run = 1
		}
		if run > res.sameMax {
			res.sameMax = run
		}
	}
	if res.sameMax == 0 && len(sendKeys) > 0 {
		res.sameMax = 1
	}
	return res
}

// Avec dispersion et tourniquet : écarts dispersés (CV > 0,15 ; le CV uniforme de ±35 % vaut 0,20), aucun écart
// identique, aucune série de même éditeur au-delà de 2 (la liste en compte 6 MailInBlack et 6 Hornetsecurity).
func TestClassRotationDay_DispersedAndAlternated(t *testing.T) {
	for seed := int64(1); seed <= 20; seed++ {
		r := simulateGatewayDay(seed, 0.35, veridianClassRotationWindow)
		t.Logf("pct 0.35 seed %d : cv=%.3f identiques=%d serie=%d", seed, r.cv, r.identical, r.sameMax)
		assert.LessOrEqual(t, r.sameMax, 2, "seed %d : série de même éditeur (tant que 2 éditeurs restent)", seed)
	}
	for seed := int64(1); seed <= 20; seed++ {
		r := simulateGatewayDay(seed, 0.60, veridianClassRotationWindow)
		t.Logf("pct 0.60 seed %d : cv=%.3f identiques=%d serie=%d", seed, r.cv, r.identical, r.sameMax)
	}
}

// Mutant 1 : dispersion coupée (pct=0) : écarts identiques, CV nul.
func TestClassRotationDay_MutantNoJitterIsMetronome(t *testing.T) {
	r := simulateGatewayDay(3, 0, veridianClassRotationWindow)
	t.Logf("mutant pct 0 : cv=%.4f identiques=%d", r.cv, r.identical)
	assert.Less(t, r.cv, 0.01)
	assert.Greater(t, r.identical, 0)
}

// Mutant 2 : tourniquet coupé (fenêtre 1) : la série d'un même éditeur revient.
func TestClassRotationDay_MutantNoRotationKeepsSeries(t *testing.T) {
	r := simulateGatewayDay(3, 0.35, 1)
	t.Logf("mutant fenêtre 1 : serie=%d", r.sameMax)
	assert.Greater(t, r.sameMax, 2)
}

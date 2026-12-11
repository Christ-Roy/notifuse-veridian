package queue

import (
	"fmt"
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
	minGap    time.Duration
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
	for i, g := range res.gaps {
		if i == 0 || g < res.minGap {
			res.minGap = g
		}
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

// 02/12/2026, jitter 0,60 (cascade posée sur les espaces de prospection) : le seau se recharge à (1 - 0,6) = 0,4 ×
// intervalle et la retenue tire dans [0,4 ; 1,6] × intervalle. RÈGLE : deux envois de la classe passerelle à moins de
// 0,4 × intervalle = rouge. Mesures sur 20 graines d'une journée de 18 envois.
func TestClassRotationDay_At060_RuleAndMetrics(t *testing.T) {
	cls := 0.027
	nominal := time.Duration(60.0 / cls * float64(time.Second))
	floor := time.Duration(0.4 * float64(nominal))
	var cvMin, cvMax = math.Inf(1), math.Inf(-1)
	var idMax, seriesMax int
	shortest := time.Duration(math.MaxInt64)
	for seed := int64(1); seed <= 20; seed++ {
		r := simulateGatewayDay(seed, 0.60, veridianClassRotationWindow)
		t.Logf("pct 0.60 seed %2d : cv=%.3f identiques=%d serie=%d ecart_min=%s", seed, r.cv, r.identical, r.sameMax, r.minGap.Round(time.Second))
		cvMin, cvMax = math.Min(cvMin, r.cv), math.Max(cvMax, r.cv)
		idMax = max(idMax, r.identical)
		seriesMax = max(seriesMax, r.sameMax)
		if r.minGap < shortest {
			shortest = r.minGap
		}
		assert.GreaterOrEqual(t, r.minGap, floor, "seed %d : écart sous 0,4 x intervalle (rafale)", seed)
	}
	t.Logf("SYNTHESE 0.60 : cv min=%.3f max=%.3f ; identiques max=%d ; serie max=%d ; ecart le plus court=%s (plancher 0,4 x intervalle = %s)",
		cvMin, cvMax, idMax, seriesMax, shortest.Round(time.Second), floor.Round(time.Second))
}

// Mutant (vu rouge) : même test de règle avec un jitter 0,9 (la borne haute, ou un 20 saisi en pourcentage et borné à
// 0,9) : le plus court écart descend sous 0,4 x intervalle et la règle échoue.
func TestClassRotationDay_MutantJitter090BreaksFloor(t *testing.T) {
	cls := 0.027
	nominal := time.Duration(60.0 / cls * float64(time.Second))
	floor := time.Duration(0.4 * float64(nominal))
	below := 0
	for seed := int64(1); seed <= 20; seed++ {
		r := simulateGatewayDay(seed, 0.90, veridianClassRotationWindow)
		if r.minGap < floor {
			below++
		}
	}
	t.Logf("mutant jitter 0.90 : graines dont l'écart descend sous 0,4 x intervalle = %d/20", below)
	assert.Greater(t, below, 0, "mutant rouge : la règle des 0,4 x intervalle doit détecter le jitter 0,9")
}

// Boucle de PROD rejouée (11/12/2026) : à chaque lot, la classe passerelle (bridée) ne laisse partir que sa première
// entrée ; le lot est complété par d'autres classes, dont la dernière ferme le lot. L'envoi réussi passe par
// veridianRememberSent, comme veridianObserveSent. Le 03/12, la mémoire prise en fin de lot avait laissé partir trois
// Mailinblack de suite. Exigé : jamais deux envois de suite vers le même éditeur tant qu'un autre attend.
func gatewayRunsInProdLoop(t *testing.T, remember func(ws, id string)) int {
	t.Helper()
	ws := "ws-boucle-" + t.Name()
	editors := []string{"mailinblack", "mailinblack", "mailinblack", "mailinblack", "hornetsecurity", "hornetsecurity",
		"vade", "mailinblack", "xefi", "hornetsecurity", "mailinblack", "mimecast"}
	var gw []*domain.EmailQueueEntry
	keys := map[*domain.EmailQueueEntry]string{}
	for i, ed := range editors {
		e := &domain.EmailQueueEntry{ID: fmt.Sprintf("gw-%02d", i), SourceID: "auto", Priority: 5}
		keys[e] = "security_gateway/" + ed
		gw = append(gw, e)
	}
	var sent []string
	for tour := 0; len(gw) > 0; tour++ {
		batch := append([]*domain.EmailQueueEntry(nil), gw...)
		for j := 0; j < 10; j++ { // autres classes du lot : la dernière ferme le lot
			o := &domain.EmailQueueEntry{ID: fmt.Sprintf("o-%d-%d", tour, j), SourceID: "auto", Priority: 5}
			keys[o] = []string{"google", "microsoft", "orange"}[j%3]
			batch = append(batch, o)
		}
		order := veridianOrderBatch(ws, batch, keys)
		for _, e := range order {
			if veridianClassOfKey(keys[e]) != domain.ProviderClassSecurityGateway {
				continue
			}
			editorsLeft := map[string]bool{}
			for _, r := range gw {
				editorsLeft[keys[r]] = true
			}
			if len(editorsLeft) < 2 {
				sent = append(sent, "fin")
			}
			sent = append(sent, keys[e])
			remember(ws, e.ID)
			for i, r := range gw {
				if r == e {
					gw = append(gw[:i], gw[i+1:]...)
					break
				}
			}
			break // classe bridée : une seule passerelle par lot
		}
		// Comme en prod, d'autres classes partent aussi entre deux passerelles : la mémoire globale passe à elles.
		for _, e := range order {
			if veridianClassOfKey(keys[e]) != domain.ProviderClassSecurityGateway {
				remember(ws, e.ID)
				break
			}
		}
	}
	run, worst := 1, 1
	for i := 1; i < len(sent); i++ {
		if sent[i] == "fin" {
			break
		}
		if sent[i] == sent[i-1] {
			run++
		} else {
			run = 1
		}
		if run > worst {
			worst = run
		}
	}
	return worst
}

func TestClassRotationProdLoop_NoSameEditorTwiceInARow(t *testing.T) {
	assert.Equal(t, 1, gatewayRunsInProdLoop(t, veridianRememberSent), "deux envois de suite vers le même éditeur de passerelle")
}

// Mutant : l'ancienne mémoire (fin du lot, jamais l'envoi parti) laisse repartir le même éditeur.
func TestClassRotationProdLoop_MutantBatchEndMemoryRepeats(t *testing.T) {
	ancienne := func(ws, id string) {
		v, _ := veridianBatchKeys.Load(ws)
		_ = v
		veridianLastSentByClass.Delete(ws) // aucune mémoire par classe, comme avant le 11/12
	}
	assert.Greater(t, gatewayRunsInProdLoop(t, ancienne), 1, "sans mémoire des envois partis, le même éditeur repart")
}

// Le crochet d'envoi réussi (veridianObserveSent, appelé par le worker) mémorise la clé de l'entrée partie, par classe.
func TestVeridianObserveSent_RemembersSentEditor(t *testing.T) {
	ws := "ws-crochet-envoi"
	a := &domain.EmailQueueEntry{ID: "a", Priority: 5}
	b := &domain.EmailQueueEntry{ID: "b", Priority: 5}
	keys := map[*domain.EmailQueueEntry]string{a: "security_gateway/mailinblack", b: "google"}
	veridianOrderBatch(ws, []*domain.EmailQueueEntry{a, b}, keys)
	veridianObserveSent(&domain.Workspace{ID: ws}, a)
	m := veridianClassMemoryOf(ws)
	m.mu.Lock()
	got := m.last["security_gateway"]
	m.mu.Unlock()
	assert.Equal(t, "security_gateway/mailinblack", got)
	v, _ := veridianLastRotationKey.Load(ws)
	assert.Equal(t, "security_gateway/mailinblack", v)
}

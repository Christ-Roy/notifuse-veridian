package queue

import (
	"context"
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
)

var t0 = time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)

// Cas guilhemjacquet : N entrées de la même classe bloquées au même instant ne se réveillent plus ensemble. La k-ième
// attend le premier jeton plus k pas : un réveil par pas, le débit de la classe.
func TestWakeLadder_SpreadsAHerd(t *testing.T) {
	l := &veridianWakeLadder{horizon: map[string]time.Time{}}
	base, step := 20*time.Second, 30*time.Second
	var got []time.Duration
	for i := 0; i < 5; i++ {
		got = append(got, l.next("p|class_rate|class=google", t0, base, step))
	}
	assert.Equal(t, []time.Duration{20 * time.Second, 50 * time.Second, 80 * time.Second, 110 * time.Second, 140 * time.Second}, got)
}

// Deux attentes distinctes (une autre classe, un autre profil) ont chacune leur échelle.
func TestWakeLadder_KeysAreIndependent(t *testing.T) {
	l := &veridianWakeLadder{horizon: map[string]time.Time{}}
	l.next("p|class_rate|class=google", t0, time.Second, time.Minute)
	assert.Equal(t, time.Second, l.next("p|class_rate|class=orange", t0, time.Second, time.Minute))
	assert.Equal(t, time.Second, l.next("q|class_rate|class=google", t0, time.Second, time.Minute))
}

// Une échelle écoulée repart du prochain jeton ; sans pas ni clé, le délai d'avant ; au-delà de la borne, relue à la
// borne sans réserver de créneau.
func TestWakeLadder_ResetBypassAndCap(t *testing.T) {
	l := &veridianWakeLadder{horizon: map[string]time.Time{}}
	l.next("k", t0, time.Second, time.Minute)
	assert.Equal(t, 5*time.Second, l.next("k", t0.Add(10*time.Minute), 5*time.Second, time.Minute), "échelle écoulée")
	assert.Equal(t, 7*time.Second, l.next("", t0, 7*time.Second, time.Minute))
	assert.Equal(t, 7*time.Second, l.next("k2", t0, 7*time.Second, 0))
	big := &veridianWakeLadder{horizon: map[string]time.Time{}}
	for i := 0; i < 61; i++ {
		big.next("c", t0, time.Minute, time.Minute)
	}
	assert.Equal(t, veridianWakeLadderMax, big.next("c", t0, time.Minute, time.Minute))
	assert.Equal(t, veridianWakeLadderMax, big.next("c", t0, time.Minute, time.Minute), "pleine : rien n'est réservé au-delà")
}

// La clé d'attente : la classe sans la précision, vide si la porte n'est pas une attente de débit.
func TestWaitKey(t *testing.T) {
	v := &veridianGateVerdict{Gate: "class_rate", Detail: "class=google (instant d'envoi dispersé)", Step: 3 * time.Second}
	k, s := veridianWaitKey("int-1", v)
	assert.Equal(t, "int-1|class_rate|class=google", k)
	assert.Equal(t, 3*time.Second, s)
	k2, _ := veridianWaitKey("int-1", &veridianGateVerdict{Gate: "class_rate", Detail: "class=google", Step: 3 * time.Second})
	assert.Equal(t, k, k2, "dispersion et jeton : la même attente")
	k3, _ := veridianWaitKey("int-1", &veridianGateVerdict{Gate: "daily_cap", Detail: "x"})
	assert.Empty(t, k3, "un plafond n'est pas une attente de débit")
}

// planEnFile : le plan dit le stock du moment, sauf à la première lecture, faite pendant que les mails arrivent encore.
type planEnFile struct {
	restants, premier, lectures int
	now                         func() time.Time
	fin                         time.Time
}

func (p *planEnFile) ProfilePace(context.Context, string) (map[string]VeridianPaceInput, error) {
	p.lectures++
	n := p.restants
	if p.lectures == 1 && p.premier > 0 {
		n = p.premier
	}
	return map[string]VeridianPaceInput{"nord": {Remaining: n, Known: true, MinutesLeft: p.fin.Sub(p.now()).Minutes()}}, nil
}

// jouerFenetre fait vivre n mails dus sur une fenêtre, à la seconde, par l'étalement et l'échelle réels. Rend les heures de départ et le nombre de relectures.
func jouerFenetre(t *testing.T, n, premier int, fenetre time.Duration, alea func() float64) (partis []time.Time, relectures int) {
	t.Helper()
	t.Setenv(veridianPacedRereadEnv, "on")
	clock := t0
	plan := &planEnFile{restants: n, premier: premier, now: func() time.Time { return clock }, fin: t0.Add(fenetre)}
	p := newVeridianPacer(plan, func() time.Time { return clock }, alea)
	l := &veridianWakeLadder{horizon: map[string]time.Time{}}
	ws, prov := &domain.Workspace{ID: "ws-1"}, &domain.EmailProvider{VeridianSendingWindow: pacingWindowAllDay()}
	reveil := make([]time.Time, n)
	entrees := make([]*domain.EmailQueueEntry, n)
	for i := range entrees {
		reveil[i], entrees[i] = t0, pacingCommercialEntry()
		entrees[i].ID = fmt.Sprintf("e%d", i)
	}
	for ; clock.Before(plan.fin); clock = clock.Add(time.Second) {
		for i, e := range entrees {
			if e == nil || reveil[i].After(clock) {
				continue
			}
			relectures++
			v := p.verdict(ws, prov, e, "nord")
			if !v.Blocked() && take(p, ws, prov, e, "nord") {
				entrees[i] = nil
				partis = append(partis, clock)
				plan.restants--
				continue
			}
			key, step := veridianWaitKey("nord", &v)
			reveil[i] = clock.Add(l.nextFor("ws-1", key, e.ID, clock, v.Delay, step))
		}
	}
	return partis, relectures
}

// Le cas du Hub (02/01/2027) : quatre mails dus, quinze minutes de fenêtre, un plan lu alors qu'un, deux ou trois seulement sont en file. Tous
// partent avant la fermeture, même avec la dispersion la plus longue, et jamais en rafale.
func TestPacedWaiters_EveryDueMailLeavesBeforeTheWindowCloses(t *testing.T) {
	for _, premier := range []int{1, 2, 3, 4} {
		for nom, a := range map[string]float64{"courte": 0, "moyenne": 0.5, "longue": 0.999} {
			partis, _ := jouerFenetre(t, 4, premier, 15*time.Minute, func() float64 { return a })
			assert.Len(t, partis, 4, "plan initial %d, dispersion %s", premier, nom)
		}
	}
}

// Une journée chargée part en entier elle aussi, et les bases restent protégées : peu de relectures par mail parti.
func TestPacedWaiters_LargeStockStaysCheap(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	partis, relectures := jouerFenetre(t, 300, 0, 10*time.Hour, r.Float64)
	assert.Len(t, partis, 300)
	assert.Less(t, relectures, 300*40, "%d relectures", relectures)
	t.Logf("%d partis, %d relectures", len(partis), relectures)
}

// Un plan lu quand un seul mail était en file ne supprime pas l'étalement : le deuxième attend, les quatre ne partent pas à la même seconde.
func TestPacedWaiters_StalePlanNeverBursts(t *testing.T) {
	for _, a := range []float64{0, 0.5, 0.999} {
		partis, _ := jouerFenetre(t, 4, 1, 15*time.Minute, func() float64 { return a })
		if assert.Len(t, partis, 4) {
			assert.GreaterOrEqual(t, partis[1].Sub(partis[0]), time.Minute, "dispersion %v", a)
		}
	}
}

// Hors étalement, rien ne change : le débit de classe garde son échelle, sans place réservée « de près ».
func TestNextFor_OnlyPacingIsReadClosely(t *testing.T) {
	t.Setenv(veridianPacedRereadEnv, "on")
	l := &veridianWakeLadder{horizon: map[string]time.Time{}}
	assert.Equal(t, 20*time.Second, l.nextFor("ws-1", "p|class_rate|class=google", "a", t0, 20*time.Second, 30*time.Second))
	assert.Equal(t, 50*time.Second, l.nextFor("ws-1", "p|class_rate|class=google", "b", t0, 20*time.Second, 30*time.Second))
	assert.Empty(t, l.near)
	for i := 0; i < veridianPacedNearMax; i++ {
		assert.Equal(t, veridianPacedNearReread, l.nextFor("ws-1", "p|pacing|9", fmt.Sprint(i), t0, 5*time.Minute, 5*time.Minute))
	}
	assert.Equal(t, 5*time.Minute, l.nextFor("ws-1", "p|pacing|9", "onzième", t0, 5*time.Minute, 5*time.Minute), "les suivantes gardent l'échelle")
	assert.Equal(t, 10*time.Minute, l.nextFor("ws-1", "p|pacing|9", "douzième", t0, 5*time.Minute, 5*time.Minute))
	assert.Equal(t, time.Minute, l.nextFor("ws-1", "p|pacing|9", "plus tard", t0.Add(5*time.Minute), time.Minute, time.Minute), "les places se libèrent")
}

// Éteint sans réglage : l'échelle d'avant, à l'identique. Une liste n'ouvre qu'aux espaces nommés.
func TestNextFor_OffByDefault(t *testing.T) {
	t.Setenv(veridianPacedRereadEnv, "")
	l := &veridianWakeLadder{horizon: map[string]time.Time{}}
	assert.Equal(t, 5*time.Minute, l.nextFor("ws-1", "p|pacing|9", "a", t0, 5*time.Minute, 5*time.Minute))
	assert.Equal(t, 10*time.Minute, l.nextFor("ws-1", "p|pacing|9", "b", t0, 5*time.Minute, 5*time.Minute))
	for reglage, ouverts := range map[string][]string{"": nil, "off": nil, "*": nil, " , ": nil, "e2eabc, ws-1": {"ws-1", "e2eabc"}, "ws": nil, "e2e*": nil, "on": nil} {
		t.Setenv(veridianPacedRereadEnv, reglage)
		for _, ws := range []string{"ws-1", "e2eabc", "client", ""} {
			assert.Equal(t, slices.Contains(ouverts, ws) || reglage == "on", veridianPacedRereadOn(ws), "%q pour %q", reglage, ws)
		}
	}
}

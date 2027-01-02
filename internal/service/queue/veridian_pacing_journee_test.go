package queue

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
)

type classeSimulee struct {
	nom        string
	debit      float64
	cap, stock int
	partis     int
	libre      time.Time
}
type planSimule struct {
	cl  []*classeSimulee
	cap int
	now func() time.Time
	fin time.Time
}

func (p *planSimule) reste() (int, float64) {
	m := p.fin.Sub(p.now()).Minutes()
	tot, s := 0, 0.0
	for _, c := range p.cl {
		tot += c.partis
		s += math.Min(float64(min(c.cap-c.partis, c.stock-c.partis)), math.Floor(c.debit*m))
	}
	return min(p.cap-tot, int(s)), m
}
func (p *planSimule) ProfilePace(context.Context, string) (map[string]VeridianPaceInput, error) {
	n, m := p.reste()
	return map[string]VeridianPaceInput{"nord": {Remaining: n, Known: true, MinutesLeft: m}}, nil
}

// simulerJournee fait vivre une journée d'envoi à la seconde, avec l'étalement et l'échelle réels et, pour chaque fournisseur, un débit dispersé et un plafond.
func simulerJournee(t *testing.T, minutes, cap int, disp float64, graine int64, def ...classeSimulee) (tot int, minEcart time.Duration) {
	t.Helper()
	t.Setenv(veridianPacedRereadEnv, "on")
	r := rand.New(rand.NewSource(graine))
	clock := t0
	plan := &planSimule{cap: cap, now: func() time.Time { return clock }, fin: t0.Add(time.Duration(minutes) * time.Minute)}
	type ent struct {
		e *domain.EmailQueueEntry
		c *classeSimulee
		w time.Time
	}
	var es []*ent
	for i := range def {
		c := def[i]
		plan.cl = append(plan.cl, &c)
		for k := 0; k < c.stock; k++ {
			e := pacingCommercialEntry()
			e.ID = fmt.Sprintf("%s%d", c.nom, k)
			es = append(es, &ent{e, plan.cl[i], t0})
		}
	}
	r.Shuffle(len(es), func(i, j int) { es[i], es[j] = es[j], es[i] })
	p := newVeridianPacer(plan, func() time.Time { return clock }, r.Float64)
	l := &veridianWakeLadder{horizon: map[string]time.Time{}}
	ws, prov := &domain.Workspace{ID: "ws-1"}, &domain.EmailProvider{VeridianSendingWindow: pacingWindowAllDay(), VeridianJitterPct: &disp}
	minEcart = time.Hour * 24
	var dernier time.Time
	for ; clock.Before(plan.fin); clock = clock.Add(time.Second) {
		for _, x := range es {
			if x.e == nil || x.w.After(clock) {
				continue
			}
			if x.c.partis >= x.c.cap || tot >= cap {
				x.w = plan.fin
				continue
			}
			pas := time.Duration(60 / x.c.debit * float64(time.Second))
			var g []veridianGateVerdict
			v := p.verdict(ws, prov, x.e, "nord")
			if clock.Before(x.c.libre) {
				g = append(g, veridianGateVerdict{Gate: domain.VeridianGateClassRate, Verdict: domain.VeridianVerdictBlock, Detail: "class=" + x.c.nom, Delay: min(x.c.libre.Sub(clock), veridianMaxProviderClassRetryDelay), Step: pas})
			}
			g = append(g, v)
			if d, _ := veridianDominantBlock(g); d == nil && take(p, ws, prov, x.e, "nord") {
				x.e = nil
				x.c.partis++
				tot++
				x.c.libre = clock.Add(time.Duration(float64(pas) * (1 + (r.Float64()*2-1)*disp)))
				if !dernier.IsZero() && clock.Sub(dernier) < minEcart {
					minEcart = clock.Sub(dernier)
				}
				dernier = clock
				continue
			}
			d, long := veridianDominantBlock(g)
			if d == nil {
				x.w = clock.Add(time.Second)
				continue
			}
			key, step := veridianWaitKey("nord", d)
			x.w = clock.Add(l.nextFor("ws-1", key, x.e.ID, clock, long, step))
		}
	}
	return tot, minEcart
}

// Réglages relevés en production le 02/01/2027, là où le débit par minute borne la journée autant que le plafond. L'étalement ne fait rien perdre de
// sensible, et aucun mail ne suit le précédent de trop près, dernières minutes comprises (avant : dix secondes d'écart, parfois une).
func TestJourneeSimulee_RienDePerduRienEnRafale(t *testing.T) {
	memes := func(n int, debit float64, plafond, stock int) (o []classeSimulee) {
		for i := 0; i < n; i++ {
			o = append(o, classeSimulee{nom: fmt.Sprintf("p%d", i), debit: debit, cap: plafond, stock: stock})
		}
		return o
	}
	for nom, c := range map[string]struct {
		minutes, plafond int
		dispersion       float64
		part             float64 // part du possible qui doit partir
		classes          []classeSimulee
	}{
		"deux gros fournisseurs": {540, 300, .3, .97, append([]classeSimulee{{nom: "corporate", debit: .3, cap: 150, stock: 400}, {nom: "google", debit: .3, cap: 130, stock: 400}}, memes(5, .1, 20, 20)...)},
		"vingt petits débits":    {660, 300, .6, .97, memes(20, .04, 24, 60)},
		"débit seul maître":      {660, 300, .6, .9, memes(22, .027, 80, 60)},
		"petite boîte":           {540, 40, .3, .97, []classeSimulee{{nom: "ovh", debit: .05, cap: 40, stock: 60}, {nom: "microsoft", debit: .0125, cap: 8, stock: 60}, {nom: "corporate", debit: .05, cap: 30, stock: 60}}},
	} {
		t.Run(nom, func(t *testing.T) {
			possible := 0.0
			for _, x := range c.classes {
				possible += math.Min(float64(min(x.cap, x.stock)), x.debit*float64(c.minutes))
			}
			possible = math.Min(possible, float64(c.plafond))
			for graine := int64(1); graine <= 2; graine++ {
				partis, ecart := simulerJournee(t, c.minutes, c.plafond, c.dispersion, graine, c.classes...)
				assert.GreaterOrEqual(t, float64(partis), c.part*possible, "possible %.0f", possible)
				assert.LessOrEqual(t, partis, c.plafond)
				assert.GreaterOrEqual(t, ecart, 30*time.Second)
			}
		})
	}
}

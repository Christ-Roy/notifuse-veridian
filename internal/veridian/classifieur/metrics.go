package classifieur

import (
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Metrics : compteurs du worker, rendus au format texte Prometheus. Aucune étiquette par espace ni par message.
type Metrics struct {
	mu         sync.Mutex
	leader     bool
	passes     int64
	classes    int64
	echecs     int64
	refus      int64
	pauses     int64
	latSum     float64
	latCount   int64
	lastLat    float64
	retard     float64
	retardSeen bool
	lastPassAt time.Time
}

// NewMetrics crée les compteurs.
func NewMetrics() *Metrics { return &Metrics{} }

// SetLeader : cet exemplaire mène (1) ou non (0).
func (m *Metrics) SetLeader(v bool) { m.mu.Lock(); m.leader = v; m.mu.Unlock() }

// Pass : une passe commencée.
func (m *Metrics) Pass() { m.mu.Lock(); m.passes++; m.lastPassAt = time.Now(); m.mu.Unlock() }

// Classes : n réponses classées et écrites.
func (m *Metrics) Classes(n int) { m.mu.Lock(); m.classes += int64(n); m.mu.Unlock() }

// Echec : un lot a échoué (service muet ou injoignable).
func (m *Metrics) Echec() { m.mu.Lock(); m.echecs++; m.mu.Unlock() }

// Refus : n réponses dans un lot refusé (400).
func (m *Metrics) Refus(n int) { m.mu.Lock(); m.refus += int64(n); m.mu.Unlock() }

// Pause : le disjoncteur s'est ouvert pour d (zéro = pas ouvert).
func (m *Metrics) Pause(d time.Duration) {
	if d > 0 {
		m.mu.Lock()
		m.pauses++
		m.mu.Unlock()
	}
}

// Latency : durée d'un appel au service.
func (m *Metrics) Latency(d time.Duration) {
	m.mu.Lock()
	m.latSum += d.Seconds()
	m.latCount++
	m.lastLat = d.Seconds()
	m.mu.Unlock()
}

// Retard : âge du plus ancien message non classé d'un espace (zéro quand rien n'attend).
func (m *Metrics) Retard(age time.Duration) {
	m.mu.Lock()
	m.retard = age.Seconds()
	m.retardSeen = true
	m.mu.Unlock()
}

// Handler rend les métriques au format texte Prometheus.
func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		b2f := func(v bool) int {
			if v {
				return 1
			}
			return 0
		}
		fmt.Fprintf(w, "# TYPE veridian_classifieur_leader gauge\nveridian_classifieur_leader %d\n", b2f(m.leader))
		fmt.Fprintf(w, "# TYPE veridian_classifieur_passes_total counter\nveridian_classifieur_passes_total %d\n", m.passes)
		fmt.Fprintf(w, "# TYPE veridian_classifieur_classes_total counter\nveridian_classifieur_classes_total %d\n", m.classes)
		fmt.Fprintf(w, "# TYPE veridian_classifieur_echecs_total counter\nveridian_classifieur_echecs_total %d\n", m.echecs)
		fmt.Fprintf(w, "# TYPE veridian_classifieur_refus_total counter\nveridian_classifieur_refus_total %d\n", m.refus)
		fmt.Fprintf(w, "# TYPE veridian_classifieur_pauses_total counter\nveridian_classifieur_pauses_total %d\n", m.pauses)
		fmt.Fprintf(w, "# TYPE veridian_classifieur_latency_seconds summary\nveridian_classifieur_latency_seconds_sum %g\nveridian_classifieur_latency_seconds_count %d\n", m.latSum, m.latCount)
		fmt.Fprintf(w, "# TYPE veridian_classifieur_last_latency_seconds gauge\nveridian_classifieur_last_latency_seconds %g\n", m.lastLat)
		if m.retardSeen {
			fmt.Fprintf(w, "# TYPE veridian_classifieur_retard_seconds gauge\nveridian_classifieur_retard_seconds %g\n", m.retard)
		}
	})
}

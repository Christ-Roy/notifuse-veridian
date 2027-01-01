package sharedmove

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Mesure : temps du seul déclencheur de gel (version sans verrou, la version retenue), par insertion d'une ligne, lu dans EXPLAIN (ANALYZE, TIMING). Insensible à
// la charge du reste de la machine. Cent insertions après chauffe ; médiane et 95e centile, en microsecondes.
// Seuil du coordinateur (inchangé) : 50 µs par écriture, sur la médiane.
func TestMesureCoutGelParInsertion(t *testing.T) {
	m := monter(t)
	mediane, p95 := mesureDeclencheur(t, m, "mesure-gel")
	t.Logf("déclencheur de gel seul, 100 insertions après chauffe : médiane %.1f µs, 95e centile %.1f µs", mediane, p95)
	if mediane > 50 {
		t.Errorf("seuil dépassé : médiane %.1f µs par écriture ; seuil 50 µs", mediane)
	}
}

// mesureDeclencheur : 100 insertions de chauffe, puis 100 mesurées, dans une transaction annulée. Rend médiane et 95e centile (µs).
func mesureDeclencheur(t *testing.T, m *monde, ws string) (float64, float64) {
	t.Helper()
	ctx := context.Background()
	// Le propriétaire, avec le contexte de l'espace posé dans la transaction (la porte refuse EXPLAIN).
	tx, err := m.admin.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `SELECT set_config('app.workspace_id', $1, true)`, ws)
	require.NoError(t, err)

	mesurer := func(n int, phase string) []float64 {
		var out []float64
		for i := 0; i < n; i++ {
			var plan string
			require.NoError(t, tx.QueryRowContext(ctx, `EXPLAIN (ANALYZE, TIMING, FORMAT JSON)
				INSERT INTO veridian_mail_message (id, direction, kind, thread_id, occurred_at, workspace_id)
				VALUES ($1, 'out', 'sent', $2, now(), $3)`, fmt.Sprintf("%s-%d", phase, i), "fil-"+phase, ws).Scan(&plan))
			out = append(out, tempsGel(t, plan))
		}
		return out
	}
	mesurer(100, "chauffe")
	mesures := mesurer(100, "mesure")
	sort.Float64s(mesures)
	return mesures[len(mesures)/2], mesures[(len(mesures)*95)/100]
}

// tempsGel additionne le temps des déclencheurs veridian_gel_* dans un plan EXPLAIN ANALYZE au format JSON, en µs.
func tempsGel(t *testing.T, plan string) float64 {
	t.Helper()
	var racine []struct {
		Triggers []struct {
			Name string  `json:"Trigger Name"`
			Time float64 `json:"Time"`
		} `json:"Triggers"`
	}
	require.NoError(t, json.Unmarshal([]byte(plan), &racine))
	var total float64
	vus := 0
	for _, r := range racine {
		for _, d := range r.Triggers {
			if strings.HasPrefix(d.Name, "veridian_gel_") {
				total += d.Time * 1000
				vus++
			}
		}
	}
	require.Greater(t, vus, 0, "aucun déclencheur de gel dans le plan")
	return total
}

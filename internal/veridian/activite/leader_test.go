package activite

import (
	"context"
	"database/sql"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/pkg/logger"
)

type espacesComptes struct{ lus atomic.Int32 }

func (e *espacesComptes) IDs(context.Context) ([]string, error)       { e.lus.Add(1); return nil, nil }
func (e *espacesComptes) DB(context.Context, string) (*sql.DB, error) { return nil, nil }

// À deux copies, seule l'élue lit les files et poste au Hub ; la copie qui perd l'élection n'affiche plus son ancien retard.
func TestWorker_SeulLeChefPosteAuHub(t *testing.T) {
	ws := &espacesComptes{}
	var mene atomic.Bool
	w := &Worker{WS: ws, Log: logger.NewLoggerWithLevel("disabled"), Metrics: NewMetrics(), Leads: mene.Load}
	w.defaults()
	w.Metrics.SetPass(7, 1, 1, time.Hour, time.Now())
	w.Metrics.SetAlert(true)

	w.tour(context.Background())
	if ws.lus.Load() != 0 {
		t.Fatal("une copie qui ne mène pas a lu les files")
	}
	var b strings.Builder
	w.Metrics.Write(&b)
	for _, attendu := range []string{"veridian_activite_pending_events 0\n", "veridian_activite_lag_alert 0\n"} {
		if !strings.Contains(b.String(), attendu) {
			t.Errorf("manque %q", attendu)
		}
	}

	mene.Store(true)
	w.tour(context.Background())
	if ws.lus.Load() != 1 {
		t.Fatalf("la copie élue n'a pas repris : %d passage(s)", ws.lus.Load())
	}
}

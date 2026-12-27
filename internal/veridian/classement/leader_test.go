package classement

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"
)

type espacesComptes struct{ lus atomic.Int32 }

func (e *espacesComptes) IDs(context.Context) ([]string, error)       { e.lus.Add(1); return nil, nil }
func (e *espacesComptes) DB(context.Context, string) (*sql.DB, error) { return nil, nil }

// À deux copies, seule l'élue cherche les MX (sinon chaque échec compte deux essais).
func TestWorker_SeulLeChefClasse(t *testing.T) {
	passages := func(mene bool) int32 {
		ws := &espacesComptes{}
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		(&Worker{WS: ws, Tick: 10 * time.Millisecond, Leads: func() bool { return mene }}).Run(ctx)
		return ws.lus.Load()
	}
	if n := passages(false); n != 0 {
		t.Fatalf("une copie qui ne mène pas a fait %d passage(s)", n)
	}
	if n := passages(true); n == 0 {
		t.Fatal("la copie élue n'a fait aucun passage")
	}
}

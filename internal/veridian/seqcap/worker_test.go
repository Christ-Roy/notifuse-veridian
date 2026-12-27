package seqcap

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

type file struct {
	free  bool
	total map[string]int
	vu    map[string]int
}

func (f *file) Free(context.Context, string) (bool, error) { return f.free, nil }
func (f *file) Due(_ context.Context, ws string) ([]Due, error) {
	if ws == "casse" {
		return nil, errors.New("base coupée")
	}
	if f.total[ws] > f.vu[ws] {
		return []Due{{AutomationID: "seq", Compte: f.total[ws], At: time.Unix(0, 0)}}, nil
	}
	return nil, nil
}
func (f *file) Accepted(_ context.Context, ws, _ string, n int) error { f.vu[ws] = n; return nil }

type hub struct {
	err  error
	recu []domain.VeridianEventPayload
}

func (h *hub) EmitNow(_ context.Context, p domain.VeridianEventPayload) (int, error) {
	h.recu = append(h.recu, p)
	if h.err != nil {
		return 503, h.err
	}
	return 200, nil
}

func essai(f *file, h *hub, ws ...string) *Worker {
	return &Worker{Store: f, Hub: h, Log: logger.NewLoggerWithLevel("disabled"), Workspaces: func(context.Context) ([]string, error) { return ws, nil }}
}

func TestWorker_RetriesUntilHubAccepts(t *testing.T) {
	f, h, ctx := &file{free: true, total: map[string]int{"ws": 3}, vu: map[string]int{}}, &hub{err: errors.New("hub returned status 503")}, context.Background()
	w := essai(f, h, "casse", "ws")
	w.Pass(ctx)
	w.Pass(ctx)
	require.Len(t, h.recu, 2, "refusé : renvoyé au tour suivant, et l'espace en panne n'arrête pas les autres")
	assert.Equal(t, h.recu[0].EventID, h.recu[1].EventID, "même total, même identifiant : le Hub reconnaît le doublon")
	assert.Zero(t, f.vu["ws"])
	h.err = nil
	w.Pass(ctx)
	w.Pass(ctx)
	assert.Len(t, h.recu, 3, "accepté : plus rien ne part")
	f.total["ws"] = 4
	w.Pass(ctx)
	require.Len(t, h.recu, 4)
	assert.NotEqual(t, h.recu[2].EventID, h.recu[3].EventID)
}

func TestWorker_SilentForPaidWorkspace(t *testing.T) {
	h := &hub{}
	essai(&file{total: map[string]int{"ws": 3}, vu: map[string]int{}}, h, "ws").Pass(context.Background())
	assert.Empty(t, h.recu)
}

func TestWorker_OnlyLeaderAnnounces(t *testing.T) {
	h := &hub{}
	w := essai(&file{free: true, total: map[string]int{"ws": 1}, vu: map[string]int{}}, h, "ws")
	var mene atomic.Bool
	w.Leads, w.Every = mene.Load, time.Millisecond
	ctx, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer stop()
	w.Run(ctx)
	require.Empty(t, h.recu)
	mene.Store(true)
	ctx2, stop2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer stop2()
	w.Run(ctx2)
	assert.Len(t, h.recu, 1)
}

// Contrat avec le Hub : les clés sont figées, et rien n'identifie la personne qui a répondu.
func TestPayload_ContractWithoutPersonalData(t *testing.T) {
	raw, err := json.Marshal(Payload("ws", Due{AutomationID: "seq", Compte: 3, At: time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)}))
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, "reponse.interessee", got["event_type"])
	assert.Equal(t, "ws", got["tenant_id"])
	assert.Equal(t, map[string]any{"automation_id": "seq", "compte": float64(3)}, got["data"])
	assert.False(t, strings.Contains(string(raw), "@"))
}

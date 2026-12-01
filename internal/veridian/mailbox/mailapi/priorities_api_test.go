package mailapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
)

func fp(v float64) *float64 { return &v }

// scopedAuth n'accorde l'accès qu'à un seul espace : un autre espace est refusé (droits, fiche 84).
type scopedAuth struct{ ok string }

func (a scopedAuth) Authorize(ctx context.Context, ws string, res domain.PermissionResource, perm domain.PermissionType) (context.Context, Actor, error) {
	if ws != a.ok {
		return ctx, Actor{}, domain.NewPermissionError(res, perm, "espace non autorisé")
	}
	return ctx, Actor{ID: "key-1", Kind: "agent"}, nil
}

func TestPriorities_RouteEtLien(t *testing.T) {
	e, _ := newEnv(t)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	m1 := e.ingest(t, 101, replyEML(1), at)
	e.ingest(t, 102, replyEML(2), at.Add(time.Minute))
	if _, err := e.store.SaveInterest(context.Background(), ws, []mailbox.InterestResult{
		{ID: m1.ID, Label: "achat", Score: fp(100), Model: "m-test"},
	}); err != nil {
		t.Fatal(err)
	}
	code, out, _ := e.do(t, "GET", "/api/veridian/mail.priorities?workspace_id="+ws, nil)
	if code != http.StatusOK {
		t.Fatalf("HTTP %d : %v", code, out)
	}
	list, _ := out["priorities"].([]any)
	if len(list) != 2 {
		t.Fatalf("deux réponses attendues, reçu %d", len(list))
	}
	top := list[0].(map[string]any)
	if top["label"] != "achat" || top["score"] != 100.0 || top["id"] != m1.ID {
		t.Fatalf("en tête : achat 100 attendu, reçu %v", top)
	}
	if lien, _ := top["lien"].(string); !strings.HasPrefix(lien, "/inbox?message="+m1.ID) {
		t.Fatalf("lien vers le fil attendu, reçu %v", top["lien"])
	}
	if _, ok := top["extrait"]; !ok {
		t.Fatal("extrait attendu")
	}
	if second := list[1].(map[string]any); second["label"] != nil {
		t.Fatalf("message non classé : pas de label attendu, reçu %v", second["label"])
	}
}

func TestPriorities_ValidationEtDroits(t *testing.T) {
	e, _ := newEnv(t)
	for _, route := range []string{
		"/api/veridian/mail.priorities?workspace_id=" + ws + "&limit=500",
		"/api/veridian/mail.messages.list?workspace_id=" + ws + "&sort=n-importe-quoi",
		"/api/veridian/mail.messages.list?workspace_id=" + ws + "&label=pas-une-classe",
		"/api/veridian/mail.messages.list?workspace_id=" + ws + "&interest_min=abc",
		"/api/veridian/mail.messages.list?workspace_id=" + ws + "&interest_min=150",
		"/api/veridian/mail.messages.list?workspace_id=" + ws + "&sort=interest&body=true&q=x",
	} {
		if code, out, _ := e.do(t, "GET", route, nil); code != http.StatusBadRequest {
			t.Errorf("%s : 400 attendu, reçu %d %v", route, code, out)
		}
	}
	e.svc.Auth = scopedAuth{ok: ws}
	if code, _, _ := e.do(t, "GET", "/api/veridian/mail.priorities?workspace_id=autre-espace", nil); code != http.StatusForbidden {
		t.Fatalf("autre espace : 403 attendu, reçu %d", code)
	}
	if code, _, _ := e.do(t, "GET", "/api/veridian/mail.priorities?workspace_id="+ws, nil); code != http.StatusOK {
		t.Fatalf("son espace : 200 attendu, reçu %d", code)
	}
}

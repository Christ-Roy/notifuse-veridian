package boxapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/boxaccess"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailapi"
)

// Reset : le memStore rend un mot de passe neuf et le compte (fiche 92, régénération en un clic).
func (m *memStore) Reset(_ context.Context, ws, id string) (*boxaccess.Access, string, error) {
	m.resets++
	if m.one == nil || m.one.ID != id || ws != "ws" || m.one.RevokedAt != nil {
		return nil, "", boxaccess.ErrNotFound
	}
	a := *m.one
	return &a, "mot-de-passe-regenere", nil
}

// Titulaire, propriétaire, membre, clé d'API : qui régénère quel accès, et ce qui est coupé (fiche 92, fiche 91).
func TestResetSecret_Rules(t *testing.T) {
	type cas struct {
		who     mailapi.Actor
		holder  string
		revoked bool
		code    int
		erreur  string
	}
	for name, c := range map[string]cas{
		"titulaire":                 {mailapi.Actor{ID: "u1", Kind: "humain"}, "u1", false, 200, ""},
		"autre membre":              {mailapi.Actor{ID: "u2", Kind: "humain"}, "u1", false, 403, "not_yours"},
		"propriétaire, boîte d'un membre": {mailapi.Actor{ID: "u9", Kind: "humain", Owner: true}, "u1", false, 403, "not_yours"},
		"propriétaire, accès d'espace":    {mailapi.Actor{ID: "u9", Kind: "humain", Owner: true}, "", false, 200, ""},
		"membre, accès d'espace":          {mailapi.Actor{ID: "u2", Kind: "humain"}, "", false, 403, "not_yours"},
		"clé d'API, accès d'espace":       {mailapi.Actor{ID: "k1", Kind: "agent", Owner: true}, "", false, 403, "human_required"},
		"accès révoqué":                   {mailapi.Actor{ID: "u1", Kind: "humain"}, "u1", true, 409, "revoked"},
	} {
		mux, a, s := setup()
		s.one = &boxaccess.Access{ID: "acc1", WorkspaceID: "ws", Address: "jc@boite.fr", Holder: c.holder}
		if c.revoked {
			now := time.Now()
			s.one.RevokedAt = &now
		}
		a.who = &c.who
		var cut []string
		boxaccess.SetCloser(func(ids []string) { cut = append(cut, ids...) })
		w := call(mux, "POST", "/api/veridian/mail.access.resetSecret", `{"workspace_id":"ws","id":"acc1"}`)
		boxaccess.SetCloser(nil)
		if w.Code != c.code {
			t.Errorf("%s : %d %s", name, w.Code, w.Body)
			continue
		}
		if c.code != 200 {
			if !strings.Contains(w.Body.String(), `"code":"`+c.erreur+`"`) || strings.Contains(w.Body.String(), "mot-de-passe-regenere") {
				t.Errorf("%s : %s", name, w.Body)
			}
			if len(cut) != 0 {
				t.Errorf("%s : un refus ne coupe rien : %v", name, cut)
			}
			continue
		}
		var out struct{ Username, Password string }
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Password != "mot-de-passe-regenere" || out.Username != "jc@boite.fr" {
			t.Errorf("%s : réponse %s", name, w.Body)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s : le mot de passe doit partir en no-store", name)
		}
		if len(cut) != 1 || cut[0] != "acc1" {
			t.Errorf("%s : les connexions avec l'ancien mot de passe doivent être coupées : %v", name, cut)
		}
	}
}

// Un accès inconnu : 404, et rien n'est régénéré.
func TestResetSecret_Unknown(t *testing.T) {
	mux, _, s := setup()
	if w := call(mux, "POST", "/api/veridian/mail.access.resetSecret", `{"workspace_id":"ws","id":"autre"}`); w.Code != 404 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if s.resets != 0 {
		t.Fatal("rien ne se régénère sans accès")
	}
}

// Sans droit d'écriture sur l'espace : refusé avant toute lecture de l'accès.
func TestResetSecret_NeedsWorkspaceRight(t *testing.T) {
	mux, a, s := setup()
	s.one = &boxaccess.Access{ID: "acc1", WorkspaceID: "ws", Holder: "u1"}
	a.err = errors.New("jeton")
	if w := call(mux, "POST", "/api/veridian/mail.access.resetSecret", `{"workspace_id":"ws","id":"acc1"}`); w.Code != 401 || s.resets != 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// La liste dit à l'écran qui peut régénérer, sans rien rendre de secret.
func TestList_CanReset(t *testing.T) {
	mux, a, s := setup()
	s.created = []boxaccess.Access{{ID: "mien", Address: "a@x.fr", Holder: "u1"}, {ID: "autre", Address: "b@x.fr", Holder: "u2"}, {ID: "partage", Address: "c@x.fr"}}
	a.who = &mailapi.Actor{ID: "u1", Kind: "humain"}
	w := call(mux, "GET", "/api/veridian/mail.access.list?workspace_id=ws", "")
	var out struct {
		Accesses []struct {
			ID       string `json:"id"`
			CanReset bool   `json:"can_reset"`
		} `json:"accesses"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Accesses) != 3 {
		t.Fatalf("%v %s", err, w.Body)
	}
	want := map[string]bool{"mien": true, "autre": false, "partage": false}
	for _, x := range out.Accesses {
		if x.CanReset != want[x.ID] {
			t.Errorf("%s : can_reset %v", x.ID, x.CanReset)
		}
	}
	if strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "password") {
		t.Errorf("la liste ne rend aucun secret : %s", w.Body)
	}
}

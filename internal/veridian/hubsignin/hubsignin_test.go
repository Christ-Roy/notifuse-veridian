package hubsignin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	_ "github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

type fakeLookup struct {
	linked map[string]bool
	err    error
	calls  int
}

func (f *fakeLookup) Linked(_ context.Context, email string) (bool, error) {
	f.calls++
	return f.linked[strings.ToLower(email)], f.err
}

// serve rend le code, le corps de la réponse, si le handler d'origine a été appelé, et le corps qu'il a lu.
func serve(t *testing.T, l Lookup, method, path, body string) (int, map[string]string, bool, string) {
	t.Helper()
	called, seen := false, ""
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		b, _ := io.ReadAll(r.Body)
		seen = string(b)
		w.WriteHeader(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	Middleware(l, nil)(next).ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	out := map[string]string{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, called, seen
}

func TestCompteRelie_SigninEtVerify_403AvantLeHandler(t *testing.T) {
	l := &fakeLookup{linked: map[string]bool{"robert.brunon@veridian.site": true}}
	for _, path := range []string{"/api/user.signin", "/api/user.verify"} {
		code, out, called, _ := serve(t, l, http.MethodPost, path, `{"email":"Robert.Brunon@veridian.site","code":"123456"}`)
		if code != http.StatusForbidden || out["error"] != ErrorCode {
			t.Fatalf("%s : %d %v, attendu 403 %s", path, code, out, ErrorCode)
		}
		if called {
			t.Fatalf("%s : le handler d'origine a été appelé (un code aurait été envoyé ou vérifié)", path)
		}
	}
}

func TestCompteNonRelie_PasseAvecLeCorpsIntact(t *testing.T) {
	l := &fakeLookup{linked: map[string]bool{}}
	body := `{"email":"smoke@veridian.site"}`
	code, _, called, seen := serve(t, l, http.MethodPost, "/api/user.signin", body)
	if code != http.StatusOK || !called || seen != body {
		t.Fatalf("compte non relié : %d appelé=%v corps=%q", code, called, seen)
	}
}

func TestBaseIllisible_503SansCode(t *testing.T) {
	l := &fakeLookup{err: errors.New("base injoignable")}
	code, _, called, _ := serve(t, l, http.MethodPost, "/api/user.signin", `{"email":"x@y.fr"}`)
	if code != http.StatusServiceUnavailable || called {
		t.Fatalf("base illisible : %d appelé=%v, attendu 503 sans appel", code, called)
	}
}

func TestAutresRoutesEtMethodes_PassentSansLecture(t *testing.T) {
	l := &fakeLookup{linked: map[string]bool{"a@b.fr": true}}
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/api/user.rootSignin"},
		{http.MethodPost, "/api/user.me"},
		{http.MethodGet, "/api/user.signin"},
	} {
		code, _, called, _ := serve(t, l, c.method, c.path, `{"email":"a@b.fr"}`)
		if code != http.StatusOK || !called {
			t.Fatalf("%s %s : %d appelé=%v", c.method, c.path, code, called)
		}
	}
	if l.calls != 0 {
		t.Fatalf("la base a été lue %d fois pour des routes non fermées", l.calls)
	}
}

func TestCorpsSansEmail_LaisseLUpstreamRepondre(t *testing.T) {
	code, _, called, _ := serve(t, &fakeLookup{}, http.MethodPost, "/api/user.signin", `pas du json`)
	if code != http.StatusOK || !called {
		t.Fatalf("corps illisible : %d appelé=%v", code, called)
	}
}

// Base réelle : la requête SQL lit bien hub_user_id, casse ignorée, comptes humains seulement.
func TestSQLLookup_PG(t *testing.T) {
	db := testpg.System(t, func(db *sql.DB) error {
		_, err := db.Exec(`CREATE TABLE users (id TEXT PRIMARY KEY, email TEXT NOT NULL, type TEXT NOT NULL, hub_user_id UUID);
			INSERT INTO users VALUES ('1','Relie@Client.fr','user','11111111-1111-4111-8111-111111111111'),
				('2','libre@client.fr','user',NULL),
				('3','cle@client.fr','api_key','22222222-2222-4222-8222-222222222222')`)
		return err
	})
	l := SQLLookup{DB: db}
	for email, attendu := range map[string]bool{"relie@client.fr": true, "libre@client.fr": false, "cle@client.fr": false, "inconnu@client.fr": false} {
		got, err := l.Linked(context.Background(), email)
		if err != nil || got != attendu {
			t.Fatalf("%s : %v %v, attendu %v", email, got, err, attendu)
		}
	}
}

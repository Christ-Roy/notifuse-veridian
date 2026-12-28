package http

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
)

type fakeAuthz struct {
	user *domain.User
	uw   *domain.UserWorkspace
	err  error
	seen []string
}

func (f *fakeAuthz) AuthenticateUserForWorkspace(ctx context.Context, ws string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
	f.seen = append(f.seen, ws)
	return ctx, f.user, f.uw, f.err
}

func authzToken(t *testing.T, typ string) string {
	claims := &service.UserClaims{UserID: "u1", Type: typ, SessionID: "s1"}
	claims.RegisteredClaims = jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("sec"))
	require.NoError(t, err)
	return tok
}

func runAuthz(t *testing.T, f *fakeAuthz, method, path, body string) (*httptest.ResponseRecorder, *bool) {
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true; w.WriteHeader(200) })
	h := VeridianWorkspaceAuthzMiddleware(f, func() ([]byte, error) { return []byte("sec"), nil })(next)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+authzToken(t, "user"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec, &reached
}

func TestVeridianWorkspaceAuthz(t *testing.T) {
	member := &fakeAuthz{user: &domain.User{ID: "k"}, uw: &domain.UserWorkspace{Role: "member", Permissions: domain.FullPermissions}}
	owner := &fakeAuthz{user: &domain.User{ID: "o", Type: domain.UserTypeUser}, uw: &domain.UserWorkspace{Role: "owner"}}
	foreign := &fakeAuthz{err: &domain.ErrUnauthorized{Message: "not authorized for this workspace"}}

	t.Run("autre workspace : 403, handler jamais atteint", func(t *testing.T) {
		for _, c := range [][3]string{
			{"GET", "/api/webhookSubscriptions.list?workspace_id=victim", ""},
			{"POST", "/api/segments.rebuild", `{"workspace_id":"victim","segment_id":"s"}`},
			{"GET", "/api/timeline.list?workspace_id=victim&email=a@b.co", ""},
			{"POST", "/api/webhookSubscriptions.delete", `{"workspace_id":"victim","id":"x"}`},
		} {
			f := &fakeAuthz{err: foreign.err}
			rec, reached := runAuthz(t, f, c[0], c[1], c[2])
			assert.Equal(t, http.StatusForbidden, rec.Code, c[1])
			assert.False(t, *reached, c[1])
			assert.Equal(t, []string{"victim"}, f.seen)
		}
	})
	t.Run("gestion webhooks : cle member 403, owner OK", func(t *testing.T) {
		for _, p := range []string{"create", "update", "delete", "toggle", "regenerateSecret", "test"} {
			rec, reached := runAuthz(t, member, "POST", "/api/webhookSubscriptions."+p, `{"workspace_id":"ws"}`)
			assert.Equal(t, http.StatusForbidden, rec.Code, p)
			assert.False(t, *reached, p)
			rec, reached = runAuthz(t, owner, "POST", "/api/webhookSubscriptions."+p, `{"workspace_id":"ws"}`)
			assert.Equal(t, 200, rec.Code, p)
			assert.True(t, *reached, p)
		}
	})
	t.Run("gestion webhooks : un admin d'espace passe, un compte machine jamais (fiche 95)", func(t *testing.T) {
		admin := &fakeAuthz{user: &domain.User{ID: "a", Type: domain.UserTypeUser}, uw: &domain.UserWorkspace{Role: "admin"}}
		machine := &fakeAuthz{user: &domain.User{ID: "k", Type: domain.UserTypeAPIKey}, uw: &domain.UserWorkspace{Role: "admin"}}
		n := 0
		for route, level := range VeridianWorkspaceAuthzRoutes {
			if level == veridianAuthzStrictOwner {
				continue // un admin n'y passe pas : TestVeridianWorkspaceAuthz_EspaceLuiMeme
			}
			rec, reached := runAuthz(t, admin, "POST", route, `{"workspace_id":"ws","id":"ws"}`)
			assert.Equal(t, 200, rec.Code, route)
			assert.True(t, *reached, route)
			if level == veridianAuthzOwner {
				n++
				rec, reached = runAuthz(t, machine, "POST", route, `{"workspace_id":"ws"}`)
				assert.Equal(t, http.StatusForbidden, rec.Code, route)
				assert.False(t, *reached, route)
			}
		}
		assert.Equal(t, 6, n)
		rec, reached := runAuthz(t, &fakeAuthz{user: &domain.User{ID: "x"}}, "POST", "/api/webhookSubscriptions.create", `{"workspace_id":"ws"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code, "appartenance absente")
		assert.False(t, *reached)
	})
	t.Run("lectures et segments : une cle scopee member reste servie", func(t *testing.T) {
		for _, c := range [][3]string{
			{"GET", "/api/webhookSubscriptions.list?workspace_id=ws", ""},
			{"POST", "/api/segments.create", `{"workspace_id":"ws","id":"s"}`},
			{"GET", "/api/timeline.list?workspace_id=ws", ""},
		} {
			rec, reached := runAuthz(t, member, c[0], c[1], c[2])
			assert.Equal(t, 200, rec.Code, c[1])
			assert.True(t, *reached, c[1])
		}
	})
	t.Run("le corps est relisible par le handler", func(t *testing.T) {
		var got string
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			got = string(b)
		})
		h := VeridianWorkspaceAuthzMiddleware(owner, func() ([]byte, error) { return []byte("sec"), nil })(next)
		req := httptest.NewRequest("POST", "/api/segments.create", strings.NewReader(`{"workspace_id":"ws","x":1}`))
		req.Header.Set("Authorization", "Bearer "+authzToken(t, "user"))
		h.ServeHTTP(httptest.NewRecorder(), req)
		assert.Equal(t, `{"workspace_id":"ws","x":1}`, got)
	})
	t.Run("sans jeton 401, sans workspace_id 400, erreur interne 500", func(t *testing.T) {
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Fatal("atteint") })
		h := VeridianWorkspaceAuthzMiddleware(owner, func() ([]byte, error) { return []byte("sec"), nil })(next)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/segments.list?workspace_id=ws", nil))
		assert.Equal(t, 401, rec.Code)
		rec, _ = runAuthz(t, owner, "GET", "/api/segments.list", "")
		assert.Equal(t, 400, rec.Code)
		rec, _ = runAuthz(t, &fakeAuthz{err: errors.New("db down")}, "GET", "/api/segments.list?workspace_id=ws", "")
		assert.Equal(t, 500, rec.Code)
	})
	t.Run("taches (fiche 79) : la cle du workspace A ne touche pas aux taches de B", func(t *testing.T) {
		for _, c := range [][3]string{
			{"GET", "/api/tasks.list?workspace_id=victim", ""},
			{"GET", "/api/tasks.get?workspace_id=victim&id=t", ""},
			{"POST", "/api/tasks.create", `{"workspace_id":"victim","type":"x"}`},
			{"POST", "/api/tasks.delete", `{"workspace_id":"victim","id":"t"}`},
			{"POST", "/api/tasks.reset", `{"workspace_id":"victim","id":"t"}`},
			{"POST", "/api/tasks.trigger", `{"workspace_id":"victim","id":"t"}`},
		} {
			f := &fakeAuthz{err: foreign.err}
			rec, reached := runAuthz(t, f, c[0], c[1], c[2])
			assert.Equal(t, http.StatusForbidden, rec.Code, c[1])
			assert.False(t, *reached, c[1])
			rec, reached = runAuthz(t, member, c[0], c[1], c[2])
			assert.Equal(t, 200, rec.Code, "le membre du workspace reste servi : "+c[1])
			assert.True(t, *reached, c[1])
		}
	})
	t.Run("routes hors table inchangees", func(t *testing.T) {
		rec, reached := runAuthz(t, foreign, "GET", "/api/contacts.list?workspace_id=ws", "")
		assert.Equal(t, 200, rec.Code)
		assert.True(t, *reached)
	})
}

// Chaque route de la table existe vraiment dans le mux : un renommage amont
// rendrait la garde muette sans ce test.
func TestVeridianWorkspaceAuthzRoutesAreMounted(t *testing.T) {
	mux := http.NewServeMux()
	secret := func() ([]byte, error) { return []byte("sec"), nil }
	NewWebhookSubscriptionHandler(nil, nil, secret, nil).RegisterRoutes(mux)
	NewSegmentHandler(nil, secret, nil).RegisterRoutes(mux)
	NewContactTimelineHandler(nil, nil, secret, nil).RegisterRoutes(mux)
	NewTaskHandler(nil, secret, nil, "").RegisterRoutes(mux)
	NewWorkspaceHandler(nil, nil, secret, nil, "").RegisterRoutes(mux)
	NewMessageHistoryHandler(nil, nil, secret, nil).RegisterRoutes(mux)
	for route := range VeridianWorkspaceAuthzRoutes {
		_, pattern := mux.Handler(httptest.NewRequest("POST", route, nil))
		assert.Equal(t, route, pattern)
	}
}

// Faille du 26/11 (chasse sécu, lot B) : la query autorisait un espace, le corps en désignait un autre, le handler agissait
// sur celui du corps. L'appelant est propriétaire de « own » seulement.
func TestVeridianWorkspaceAuthz_QueryBodyMismatch(t *testing.T) {
	for _, c := range [][3]string{
		{"POST", "/api/webhookSubscriptions.create?workspace_id=own", `{"workspace_id":"victim","name":"x","url":"https://a.example/h"}`},
		{"POST", "/api/segments.rebuild?workspace_id=own", `{"workspace_id":"victim","segment_id":"s"}`},
		{"POST", "/api/tasks.delete?workspace_id=own", `{"workspace_id":"victim","id":"t"}`},
		{"GET", "/api/webhookSubscriptions.list?workspace_id=own&workspace_id=victim", ""},
	} {
		f := &fakeAuthz{user: &domain.User{ID: "o", Type: domain.UserTypeUser}, uw: &domain.UserWorkspace{Role: "owner"}}
		rec, reached := runAuthz(t, f, c[0], c[1], c[2])
		assert.Equal(t, http.StatusBadRequest, rec.Code, c[1])
		assert.False(t, *reached, c[1])
		assert.Empty(t, f.seen, "aucune autorisation ne doit être tentée sur une requête ambiguë : %s", c[1])
	}
	t.Run("même espace dans la query et le corps : accepté", func(t *testing.T) {
		f := &fakeAuthz{user: &domain.User{ID: "o", Type: domain.UserTypeUser}, uw: &domain.UserWorkspace{Role: "owner"}}
		rec, reached := runAuthz(t, f, "POST", "/api/segments.rebuild?workspace_id=own", `{"workspace_id":"own","segment_id":"s"}`)
		assert.Equal(t, 200, rec.Code)
		assert.True(t, *reached)
		assert.Equal(t, []string{"own"}, f.seen)
	})
}

func TestVeridianAuthzWorkspaceID_CorpsTropGrosRefuse(t *testing.T) {
	f := &fakeAuthz{user: &domain.User{ID: "o", Type: domain.UserTypeUser}, uw: &domain.UserWorkspace{Role: "owner"}}
	big := `{"workspace_id":"own","pad":"` + strings.Repeat("a", veridianAuthzMaxBody) + `"}`
	rec, reached := runAuthz(t, f, "POST", "/api/segments.rebuild", big)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	assert.False(t, *reached)
}

// 28/12/2026 : workspaces.get rendait 500 à un non-membre (budget d'erreur en alerte critique) ; update, delete et
// messages.broadcastStats aussi, messages.list rendait 401. Ces routes nomment l'espace « id », pas « workspace_id ».
func TestVeridianWorkspaceAuthz_EspaceLuiMeme(t *testing.T) {
	cas := [][3]string{
		{"GET", "/api/workspaces.get?id=coldtunnel", ""},
		{"POST", "/api/workspaces.update", `{"id":"coldtunnel","name":"x"}`},
		{"POST", "/api/workspaces.delete", `{"id":"coldtunnel"}`},
		{"GET", "/api/messages.broadcastStats?workspace_id=coldtunnel&broadcast_id=b", ""},
		{"GET", "/api/messages.list?workspace_id=coldtunnel", ""},
	}
	propre := &domain.User{ID: "o", Type: domain.UserTypeUser}
	for _, c := range cas {
		// Espace disparu ou dont on n'est pas membre : le service rend la même erreur, la réponse est la même.
		f := &fakeAuthz{err: &domain.ErrUnauthorized{Message: "not authorized for this workspace"}}
		rec, reached := runAuthz(t, f, c[0], c[1], c[2])
		assert.Equal(t, http.StatusForbidden, rec.Code, c[1])
		assert.Contains(t, rec.Body.String(), "not authorized for this workspace", c[1])
		assert.False(t, *reached, c[1])
		assert.Equal(t, []string{"coldtunnel"}, f.seen, c[1])

		// Une base en panne reste un 500 : jamais un faux « pas d'accès ».
		rec, _ = runAuthz(t, &fakeAuthz{err: errors.New("connection refused")}, c[0], c[1], c[2])
		assert.Equal(t, http.StatusInternalServerError, rec.Code, c[1])

		rec, reached = runAuthz(t, &fakeAuthz{user: propre, uw: &domain.UserWorkspace{Role: "owner"}}, c[0], c[1], c[2])
		assert.Equal(t, 200, rec.Code, c[1])
		assert.True(t, *reached, c[1])
	}

	attendu := map[string]map[string]int{
		"member": {"/api/workspaces.get": 200, "/api/workspaces.update": 403, "/api/workspaces.delete": 403},
		"admin":  {"/api/workspaces.get": 200, "/api/workspaces.update": 200, "/api/workspaces.delete": 403},
	}
	for role, routes := range attendu {
		for route, code := range routes {
			rec, _ := runAuthz(t, &fakeAuthz{user: propre, uw: &domain.UserWorkspace{Role: role}}, "POST", route, `{"id":"ws"}`)
			assert.Equal(t, code, rec.Code, role+" "+route)
		}
	}

	rec, reached := runAuthz(t, &fakeAuthz{}, "GET", "/api/workspaces.get", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.False(t, *reached)
}

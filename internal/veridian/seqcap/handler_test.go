package seqcap

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

type portier struct{ perms domain.UserPermissions }

func (p portier) AuthenticateUserForWorkspace(ctx context.Context, ws string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
	if ws != "ws" {
		return ctx, nil, nil, errors.New("pas membre")
	}
	return ctx, &domain.User{Email: "hub@x.fr"}, &domain.UserWorkspace{Role: "member", Permissions: p.perms}, nil
}

type reglages struct{ pose []int }

func (r *reglages) Get(_ context.Context, _, id string) (*Setting, error) {
	return &Setting{AutomationID: id}, nil
}
func (r *reglages) Set(_ context.Context, _, id string, n int, _ string) error {
	if id == "absente" {
		return ErrNotFound
	}
	r.pose = append(r.pose, n)
	return nil
}

func TestHandler_Routes(t *testing.T) {
	appel := func(read, write bool, method, path, body string) (int, []int) {
		r := &reglages{}
		mux := http.NewServeMux()
		perms := domain.UserPermissions{domain.PermissionResourceAutomations: {Read: read, Write: write}}
		(&Handler{Auth: portier{perms}, Store: r, Log: logger.NewLoggerWithLevel("disabled")}).RegisterRoutes(mux, func(h http.Handler) http.Handler { return h })
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec.Code, r.pose
	}
	const set = "/api/veridian/automations.setDailyCap"
	corps := func(cap string) string { return `{"workspace_id":"ws","automation_id":"seq"` + cap + `}` }
	for nom, c := range map[string]struct {
		body string
		code int
		pose []int
	}{
		"trente":           {corps(`,"daily_cap":30`), 200, []int{30}},
		"null retire":      {corps(`,"daily_cap":null`), 200, []int{0}},
		"zéro retire":      {corps(`,"daily_cap":0`), 200, []int{0}},
		"oublié":           {corps(``), 400, nil},
		"trop haut":        {corps(`,"daily_cap":201`), 400, nil},
		"négatif":          {corps(`,"daily_cap":-1`), 400, nil},
		"texte":            {corps(`,"daily_cap":"30"`), 400, nil},
		"sans séquence":    {`{"workspace_id":"ws","daily_cap":30}`, 400, nil},
		"séquence absente": {`{"workspace_id":"ws","automation_id":"absente","daily_cap":30}`, 404, nil},
	} {
		code, pose := appel(true, true, "POST", set, c.body)
		assert.Equal(t, c.code, code, nom)
		assert.Equal(t, c.pose, pose, nom)
	}
	code, pose := appel(true, false, "POST", set, corps(`,"daily_cap":30`))
	assert.Equal(t, 403, code, "lecture seule")
	assert.Empty(t, pose)
	code, pose = appel(true, true, "POST", set, strings.Replace(corps(`,"daily_cap":30`), `"ws"`, `"voisin"`, 1))
	assert.NotEqual(t, 200, code, "espace d'un autre")
	assert.Empty(t, pose)
	code, _ = appel(true, false, "GET", "/api/veridian/automations.dailyCap?workspace_id=ws&automation_id=seq", "")
	assert.Equal(t, 200, code)
	code, _ = appel(false, false, "GET", "/api/veridian/automations.dailyCap?workspace_id=ws&automation_id=seq", "")
	assert.Equal(t, 403, code)
}

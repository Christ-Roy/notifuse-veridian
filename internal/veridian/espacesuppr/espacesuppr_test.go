package espacesuppr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

type porte struct {
	user *domain.User
	uw   *domain.UserWorkspace
	err  error
}

func (p porte) AuthenticateUserForWorkspace(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
	return ctx, p.user, p.uw, p.err
}

type service struct {
	appels []string
	err    error
}

func (s *service) SoftDeleteByOwner(_ context.Context, ws, hub string) (time.Time, error) {
	s.appels = append(s.appels, ws+"/"+hub)
	return time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC), s.err
}

func TestSuppression(t *testing.T) {
	hub := "97bbecaf-e931-442f-984e-551119b98c29"
	humain := &domain.User{ID: "u1", Type: domain.UserTypeUser, HubUserID: &hub}
	proprio := &domain.UserWorkspace{Role: "owner"}
	for _, c := range []struct {
		nom, corps string
		porte      porte
		err        error
		statut     int
		appels     []string
	}{
		{"propriétaire", `{"id":"ws1"}`, porte{user: humain, uw: proprio}, nil, 200, []string{"ws1/" + hub}},
		{"propriétaire sans compte du Hub", `{"id":"ws1"}`, porte{user: &domain.User{ID: "u2", Type: domain.UserTypeUser}, uw: proprio}, nil, 200, []string{"ws1/"}},
		{"membre", `{"id":"ws1"}`, porte{user: humain, uw: &domain.UserWorkspace{Role: "member"}}, nil, 403, nil},
		{"clé d'API, même marquée propriétaire", `{"id":"ws1"}`, porte{user: &domain.User{ID: "k", Type: domain.UserTypeAPIKey}, uw: proprio}, nil, 403, nil},
		{"hors de l'espace", `{"id":"ws1"}`, porte{err: errors.New("non membre")}, nil, 403, nil},
		{"sans identifiant", `{}`, porte{user: humain, uw: proprio}, nil, 400, nil},
		{"corps illisible", `{`, porte{user: humain, uw: proprio}, nil, 400, nil},
		{"sans plan : refus", `{"id":"ws1"}`, porte{user: humain, uw: proprio}, ErrSansPlan, 409, []string{"ws1/" + hub}},
		{"panne", `{"id":"ws1"}`, porte{user: humain, uw: proprio}, errors.New("base"), 500, []string{"ws1/" + hub}},
	} {
		t.Run(c.nom, func(t *testing.T) {
			svc, mux, amont := &service{err: c.err}, http.NewServeMux(), 0
			mux.HandleFunc(Route, func(http.ResponseWriter, *http.Request) { amont++ }) // la route amont
			var oublies []string
			(&Handler{Auth: c.porte, Svc: svc, Oublier: func(ws string) { oublies = append(oublies, ws) }}).Mount(mux, func(n http.Handler) http.Handler { return n })
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, Route, strings.NewReader(c.corps)))
			require.Equal(t, c.statut, rec.Code, rec.Body.String())
			require.Equal(t, c.appels, svc.appels)
			require.Zero(t, amont, "la route amont n'est jamais atteinte par POST")
			require.Equal(t, c.statut == 200, len(oublies) == 1, "l'espace se ferme tout de suite, et seulement s'il est supprimé")
			if c.statut == 200 {
				var got map[string]any
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
				require.Equal(t, map[string]any{"status": "success", "restorable": true, "kept_until_at_least": "2027-02-01T00:00:00Z"}, got)
			}
		})
	}
}

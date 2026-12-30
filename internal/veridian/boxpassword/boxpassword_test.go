package boxpassword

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
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailapi"
	"github.com/Notifuse/notifuse/pkg/logger"
)

type spaces struct {
	w       *domain.Workspace
	saved   int
	reading func(n int, w *domain.Workspace) // change l'espace avant la n-ième lecture
	reads   int
}

func (s *spaces) GetByID(context.Context, string) (*domain.Workspace, error) {
	s.reads++
	if s.reading != nil {
		s.reading(s.reads, s.w)
	}
	raw := *s.w
	raw.Integrations = nil
	for _, i := range s.w.Integrations { // copie : un essai ne doit rien changer en mémoire non plus
		if i.IMAPSettings != nil {
			b := *i.IMAPSettings
			i.IMAPSettings = &b
		}
		if i.EmailProvider.SMTP != nil {
			p := *i.EmailProvider.SMTP
			i.EmailProvider.SMTP = &p
		}
		raw.Integrations = append(raw.Integrations, i)
	}
	return &raw, nil
}

func (s *spaces) Update(_ context.Context, w *domain.Workspace) error { s.saved++; s.w = w; return nil }

type server struct {
	accepts string
	err     error
	tried   []domain.IMAPSettings
	onDial  func()
}

type session struct{ mailbox.Session }

func (session) Close() error { return nil }

func (d *server) Dial(_ context.Context, s *domain.IMAPSettings) (mailbox.Session, error) {
	d.tried = append(d.tried, *s)
	if d.onDial != nil {
		d.onDial()
	}
	if d.err != nil {
		return nil, d.err
	}
	if s.Password != d.accepts {
		return nil, errors.New("authentification IMAP: imap: NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)")
	}
	return session{}, nil
}

type auth struct {
	owner bool
	err   error
}

func (a auth) Authorize(ctx context.Context, _ string, _ domain.PermissionResource, _ domain.PermissionType) (context.Context, mailapi.Actor, error) {
	return ctx, mailapi.Actor{Kind: "humain", ID: "u1", Owner: a.owner}, a.err
}

func space() *domain.Workspace {
	return &domain.Workspace{ID: "ws", Integrations: domain.Integrations{
		{ID: "envoi", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, VeridianReturnIMAPIntegrationID: "boite",
			SMTP: &domain.SMTPSettings{Host: "smtp.gmail.com", Port: 587, Username: "Client@gmail.com", Password: "neuf"}}},
		{ID: "boite", Type: domain.IntegrationTypeIMAP, IMAPSettings: &domain.IMAPSettings{Host: "imap.gmail.com", Port: 993, Username: "client@gmail.com", Password: "ancien"}},
	}}
}

func call(t *testing.T, h *Handler, box string) (int, string) {
	t.Helper()
	h.RequireAuth = func(n http.Handler) http.Handler { return n }
	if h.Trials == nil {
		h.Trials, h.Secret = &memory{}, "cle-de-test"
	}
	h.Log = logger.NewLogger()
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, Route, strings.NewReader(`{"workspace_id":"ws","integration_id":"`+box+`"}`)))
	var out struct {
		Code    string `json:"code"`
		Applied bool   `json:"applied"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotContains(t, rec.Body.String(), "neuf")
	require.NotContains(t, rec.Body.String(), "ancien")
	if out.Applied {
		return rec.Code, "applied"
	}
	return rec.Code, out.Code
}

func TestUseSendingPassword_EnregistreSeulementSiAccepte(t *testing.T) {
	s, d := &spaces{w: space()}, &server{accepts: "neuf"}
	at := time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)
	code, out := call(t, &Handler{Workspaces: s, Dialer: d, Auth: auth{owner: true}, Now: func() time.Time { return at }}, "boite")
	require.Equal(t, 200, code)
	require.Equal(t, "applied", out)
	require.Len(t, d.tried, 1, "un seul essai")
	require.Equal(t, "imap.gmail.com", d.tried[0].Host)
	require.Equal(t, "neuf", s.w.GetIntegrationByID("boite").IMAPSettings.Password)
	require.Equal(t, at, s.w.GetIntegrationByID("boite").UpdatedAt)
	require.Equal(t, "neuf", s.w.GetIntegrationByID("envoi").EmailProvider.SMTP.Password, "l'envoi ne change pas")
}

func TestUseSendingPassword_RienNeChange(t *testing.T) {
	cases := map[string]struct {
		change func(w *domain.Workspace)
		server *server
		auth   auth
		box    string
		status int
		code   string
		tried  int
	}{
		"le serveur refuse":                {server: &server{accepts: "autre"}, auth: auth{owner: true}, status: 422, code: "refused", tried: 1},
		"le serveur ne répond pas":         {server: &server{err: errors.New("connexion IMAP imap.gmail.com:993: i/o timeout")}, auth: auth{owner: true}, status: 502, code: "unreachable", tried: 1},
		"coupure pendant la connexion":     {server: &server{err: errors.New("authentification IMAP: EOF")}, auth: auth{owner: true}, status: 502, code: "unreachable", tried: 1},
		"simple membre":                    {server: &server{accepts: "neuf"}, auth: auth{}, status: 403, code: "forbidden"},
		"pas membre":                       {server: &server{accepts: "neuf"}, auth: auth{err: errors.New("non")}, status: 401, code: "unauthorized"},
		"boîte inconnue":                   {server: &server{accepts: "neuf"}, auth: auth{owner: true}, box: "autre", status: 404, code: "not_found"},
		"un profil d'envoi, pas une boîte": {server: &server{accepts: "neuf"}, auth: auth{owner: true}, box: "envoi", status: 404, code: "not_found"},
		"hôte d'un autre fournisseur": {server: &server{accepts: "neuf"}, auth: auth{owner: true}, status: 409, code: "no_sending_twin",
			change: func(w *domain.Workspace) { w.Integrations[1].IMAPSettings.Host = "imap.gmail.com.voleur.example" }},
		"autre compte": {server: &server{accepts: "neuf"}, auth: auth{owner: true}, status: 409, code: "no_sending_twin",
			change: func(w *domain.Workspace) { w.Integrations[1].IMAPSettings.Username = "autre@gmail.com" }},
		"envoi par OAuth": {server: &server{accepts: "neuf"}, auth: auth{owner: true}, status: 409, code: "no_sending_twin",
			change: func(w *domain.Workspace) { w.Integrations[0].EmailProvider.SMTP.AuthType = "oauth2" }},
		"déjà le même, aux espaces de Google près": {server: &server{accepts: "neuf"}, auth: auth{owner: true}, status: 409, code: "same_password",
			change: func(w *domain.Workspace) { w.Integrations[1].IMAPSettings.Password = "ne uf" }},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := &spaces{w: space()}
			if c.change != nil {
				c.change(s.w)
			}
			before := s.w.Integrations[1].IMAPSettings.Password
			if c.box == "" {
				c.box = "boite"
			}
			status, code := call(t, &Handler{Workspaces: s, Dialer: c.server, Auth: c.auth}, c.box)
			require.Equal(t, c.status, status)
			require.Equal(t, c.code, code)
			require.Len(t, c.server.tried, c.tried)
			require.Zero(t, s.saved)
			require.Equal(t, before, s.w.Integrations[1].IMAPSettings.Password)
		})
	}
}

func TestUseSendingPassword_ReglageChangePendantLEssai(t *testing.T) {
	s := &spaces{w: space(), reading: func(n int, w *domain.Workspace) {
		if n == 2 {
			w.Integrations[0].EmailProvider.SMTP.Password = "encore un autre"
		}
	}}
	status, code := call(t, &Handler{Workspaces: s, Dialer: &server{accepts: "neuf"}, Auth: auth{owner: true}}, "boite")
	require.Equal(t, 409, status)
	require.Equal(t, "changed", code)
	require.Zero(t, s.saved)
}

func TestUseSendingPassword_UnEssaiParMinute(t *testing.T) {
	at := time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)
	d := &server{accepts: "autre"}
	h := &Handler{Workspaces: &spaces{w: space()}, Dialer: d, Auth: auth{owner: true}, Now: func() time.Time { return at }}
	_, code := call(t, h, "boite")
	require.Equal(t, "refused", code)
	status, code := call(t, h, "boite")
	require.Equal(t, 429, status)
	require.Equal(t, "too_soon", code)
	require.Len(t, d.tried, 1)
	at = at.Add(time.Minute)
	_, code = call(t, h, "boite")
	require.Equal(t, "refused", code)
	require.Len(t, d.tried, 2)
}

// Deux gestes, deux attentes : une minute pour un essai sans personne au clavier, dix secondes pour un mot de passe tapé (fiche 112).
func TestAllow_ChaqueGesteASonAttente(t *testing.T) {
	at := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	h := &Handler{Now: func() time.Time { return at }}
	require.True(t, h.allow("boite", cooldown))
	require.True(t, h.allow("gmail", typedCooldown))
	at = at.Add(typedCooldown)
	require.False(t, h.allow("boite", cooldown))
	require.True(t, h.allow("gmail", typedCooldown))
	at = at.Add(cooldown - typedCooldown)
	require.True(t, h.allow("boite", cooldown))
}

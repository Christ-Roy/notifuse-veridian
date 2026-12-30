package boxpassword

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

const motDePasse = "abcdefghijklmnop"

func hubSpace(boxes ...domain.Integration) *domain.Workspace {
	w := &domain.Workspace{ID: "ws", Integrations: domain.Integrations{
		{ID: "gmail", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP,
			SMTP: &domain.SMTPSettings{Host: domain.VeridianHubGmailHost, Port: 443, Username: "Client@gmail.com", VeridianHubUserID: "u1", VeridianHubMailAccountID: "a1"}}},
		{ID: "smtp", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP,
			SMTP: &domain.SMTPSettings{Host: "smtp.exemple.fr", Port: 587, Username: "x@exemple.fr", Password: "p"}}},
	}}
	w.Integrations = append(w.Integrations, boxes...)
	return w
}

func gmailReturnBox(id, user, password string) domain.Integration {
	return domain.Integration{ID: id, Name: id, Type: domain.IntegrationTypeIMAP, IMAPSettings: &domain.IMAPSettings{Host: "imap.gmail.com", Port: 993, UseTLS: true, Username: user, Password: password}}
}

func read(t *testing.T, h *Handler, profile, password string) (int, map[string]any) {
	t.Helper()
	h.RequireAuth = func(n http.Handler) http.Handler { return n }
	h.Trials, h.Secret, h.Log = &memory{}, "passphrase-de-test-32-caracteres!", logger.NewLogger()
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	body, err := json.Marshal(map[string]string{"workspace_id": "ws", "integration_id": profile, "app_password": password})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, ReadGmailRoute, strings.NewReader(string(body))))
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotContains(t, rec.Body.String(), motDePasse)
	return rec.Code, out
}

func returnBoxes(w *domain.Workspace) (n int) {
	for _, i := range w.Integrations {
		if i.Type == domain.IntegrationTypeIMAP {
			n++
		}
	}
	return n
}

func TestReadGmail_LitLaMemeBoiteSurLeMemeProfil(t *testing.T) {
	s, d := &spaces{w: hubSpace()}, &server{accepts: motDePasse}
	h := &Handler{Workspaces: s, Dialer: d, Auth: auth{owner: true}}
	status, out := read(t, h, "gmail", "abcd efgh ijkl mnop")
	require.Equal(t, 200, status, "%v", out)
	require.Len(t, d.tried, 1, "un seul essai")
	require.Equal(t, "imap.gmail.com", d.tried[0].Host)
	require.Equal(t, "client@gmail.com", d.tried[0].Username)
	require.True(t, d.tried[0].UseTLS)
	require.Equal(t, 1, s.saved, "la boîte et son lien s'écrivent ensemble")

	boxID, _ := out["imap_integration_id"].(string)
	box, profile := s.w.GetIntegrationByID(boxID), s.w.GetIntegrationByID("gmail")
	require.NotNil(t, box)
	require.Equal(t, boxID, profile.EmailProvider.VeridianReturnIMAPIntegrationID)
	require.True(t, profile.EmailProvider.VeridianIsHubGmailProfile(), "l'envoi reste par le Hub")
	require.Empty(t, profile.EmailProvider.SMTP.Password, "aucun mot de passe d'envoi n'est posé")
	require.NoError(t, s.w.ValidateVeridianReturnIMAPLink(&profile.EmailProvider))
	require.Len(t, s.w.Integrations, 3, "aucun second profil d'envoi")
}

func TestReadGmail_JamaisDeSecondeBoite(t *testing.T) {
	t.Run("rejouer remplace le mot de passe", func(t *testing.T) {
		s := &spaces{w: hubSpace(gmailReturnBox("deja", "client@gmail.com", "ancien"))}
		status, out := read(t, &Handler{Workspaces: s, Dialer: &server{accepts: motDePasse}, Auth: auth{owner: true}}, "gmail", motDePasse)
		require.Equal(t, 200, status)
		require.Equal(t, "deja", out["imap_integration_id"])
		require.Equal(t, 1, returnBoxes(s.w))
		require.Equal(t, motDePasse, s.w.GetIntegrationByID("deja").IMAPSettings.Password)
	})
	t.Run("boîte déjà lue : rattachée sans mot de passe ni essai", func(t *testing.T) {
		s, d := &spaces{w: hubSpace(gmailReturnBox("deja", "CLIENT@gmail.com", "ancien"))}, &server{}
		status, out := read(t, &Handler{Workspaces: s, Dialer: d, Auth: auth{owner: true}}, "gmail", "")
		require.Equal(t, 200, status)
		require.Equal(t, "deja", out["imap_integration_id"])
		require.Empty(t, d.tried)
		require.Equal(t, "ancien", s.w.GetIntegrationByID("deja").IMAPSettings.Password)
		require.Equal(t, "deja", s.w.GetIntegrationByID("gmail").EmailProvider.VeridianReturnIMAPIntegrationID)
	})
	t.Run("la boîte d'une autre adresse ne sert pas", func(t *testing.T) {
		s := &spaces{w: hubSpace(gmailReturnBox("autre", "autre@gmail.com", "ancien"))}
		status, out := read(t, &Handler{Workspaces: s, Dialer: &server{accepts: motDePasse}, Auth: auth{owner: true}}, "gmail", motDePasse)
		require.Equal(t, 200, status)
		require.NotEqual(t, "autre", out["imap_integration_id"])
		require.Equal(t, "ancien", s.w.GetIntegrationByID("autre").IMAPSettings.Password)
	})
}

func TestReadGmail_RienNeChange(t *testing.T) {
	cases := map[string]struct {
		server   *server
		auth     auth
		profile  string
		password string
		status   int
		code     string
		tried    int
	}{
		"Google refuse":               {server: &server{accepts: "autre"}, auth: auth{owner: true}, password: motDePasse, status: 422, code: "refused", tried: 1},
		"Google ne répond pas":        {server: &server{err: errors.New("connexion IMAP imap.gmail.com:993: i/o timeout")}, auth: auth{owner: true}, password: motDePasse, status: 502, code: "unreachable", tried: 1},
		"mot de passe habituel":       {server: &server{accepts: motDePasse}, auth: auth{owner: true}, password: "monchien12", status: 400, code: "bad_format"},
		"sans mot de passe":           {server: &server{accepts: motDePasse}, auth: auth{owner: true}, password: " ", status: 400, code: "password_required"},
		"simple membre":               {server: &server{accepts: motDePasse}, auth: auth{}, password: motDePasse, status: 403, code: "forbidden"},
		"pas membre":                  {server: &server{accepts: motDePasse}, auth: auth{err: errors.New("non")}, password: motDePasse, status: 401, code: "unauthorized"},
		"profil SMTP ordinaire":       {server: &server{accepts: motDePasse}, auth: auth{owner: true}, profile: "smtp", password: motDePasse, status: 409, code: "not_hub_gmail"},
		"profil d'un autre espace":    {server: &server{accepts: motDePasse}, auth: auth{owner: true}, profile: "ailleurs", password: motDePasse, status: 404, code: "not_found"},
		"profil vide dans la requête": {server: &server{accepts: motDePasse}, auth: auth{owner: true}, profile: " ", password: motDePasse, status: 400, code: "invalid"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if c.profile == "" {
				c.profile = "gmail"
			}
			s := &spaces{w: hubSpace()}
			status, out := read(t, &Handler{Workspaces: s, Dialer: c.server, Auth: c.auth}, c.profile, c.password)
			require.Equal(t, c.status, status)
			require.Equal(t, c.code, out["code"])
			require.Len(t, c.server.tried, c.tried)
			require.Zero(t, s.saved)
			require.Zero(t, returnBoxes(s.w))
		})
	}
}

func TestReadGmail_CompteChangePendantLEssai(t *testing.T) {
	s := &spaces{w: hubSpace(), reading: func(n int, w *domain.Workspace) {
		if n == 2 {
			w.Integrations[0].EmailProvider.SMTP.Username = "autre@gmail.com"
		}
	}}
	status, out := read(t, &Handler{Workspaces: s, Dialer: &server{accepts: motDePasse}, Auth: auth{owner: true}}, "gmail", motDePasse)
	require.Equal(t, 409, status)
	require.Equal(t, "changed", out["code"])
	require.Zero(t, s.saved)
}

func TestReadGmail_UnEssaiToutesLesDixSecondes(t *testing.T) {
	at := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	d := &server{accepts: "autre"}
	h := &Handler{Workspaces: &spaces{w: hubSpace()}, Dialer: d, Auth: auth{owner: true}, Now: func() time.Time { return at }}
	_, out := read(t, h, "gmail", motDePasse)
	require.Equal(t, "refused", out["code"])
	status, out := read(t, h, "gmail", motDePasse)
	require.Equal(t, 429, status)
	require.Equal(t, "too_soon", out["code"])
	require.Len(t, d.tried, 1)
	at = at.Add(typedCooldown)
	_, out = read(t, h, "gmail", motDePasse)
	require.Equal(t, "refused", out["code"])
}

package actions

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/hubapi"
	"github.com/Notifuse/notifuse/internal/veridian/mcp"
)

// La chaîne de production : le garde du Hub posé devant toutes les routes, PUIS la porte des actions. Les autres tests montent la
// route sur un mux nu ; c'est pour cela qu'aucun n'a rougi quand le garde a refusé toutes les actions (11/12 au 01/01/2027).

type jamais struct{ t *testing.T }

func (j jamais) UserIDByHubID(context.Context, string) (string, error) {
	j.t.Error("le garde a traité une action comme une requête de personne")
	return "", hubapi.ErrUnknownUser
}
func (j jamais) Open(context.Context, string, string, time.Time) error {
	j.t.Error("session ouverte pour une action")
	return nil
}
func (j jamais) Close(context.Context, string) error { return nil }
func (j jamais) GenerateUserAuthToken(*domain.User, string, time.Time) string {
	return ""
}

func chaine(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	nu := e.mux
	gate := &hubapi.Gate{Verifier: &mcp.Verifier{JWKSURL: e.hub.url, Issuer: testIss, Audience: "notifuse"}, Users: jamais{t}, Sessions: jamais{t}, Native: jamais{t}}
	e.mux = http.NewServeMux()
	e.mux.Handle("/", gate.Mux(nu))
	return e
}

func TestChaineComplete_UneActionAtteintSaPorte(t *testing.T) {
	e := chaine(t)
	e.d.out = `{"lists":[]}`
	for _, app := range []string{"app:crm", "app:prospection"} {
		status, out := e.post("listes.lister", e.hub.token(t, func(c *mcp.Claims) { c.Act = &mcp.Actor{Subject: app} }), "", `{}`)
		require.Equal(t, http.StatusOK, status, "%s : %v", app, out)
	}
	status, out := e.post(imp, e.hub.token(t, nil), "geste-0001", body)
	require.Equal(t, http.StatusOK, status, "%v", out)
}

// Laisser passer n'est pas ouvrir : la porte des actions refuse toujours, avec son propre motif.
func TestChaineComplete_LaPorteRefuseToujours(t *testing.T) {
	e := chaine(t)
	tok := e.hub.token(t, nil)
	status, _ := e.post(imp, tok, "geste-0002", body)
	require.Equal(t, http.StatusOK, status)
	status, out := e.post(imp, tok, "geste-0003", body)
	require.Equal(t, http.StatusUnauthorized, status)
	require.Equal(t, "jeton_deja_vu", out["error"])
	for nom, m := range map[string]func(*mcp.Claims){
		"jeton de personne (audience notifuse)": func(c *mcp.Claims) { c.Audience = jwt.ClaimStrings{"notifuse"} },
		"expiré":                                func(c *mcp.Claims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Hour)) },
		"sans act":                              func(c *mcp.Claims) { c.Act = nil },
	} {
		status, out := e.post("listes.lister", e.hub.token(t, m), "", `{}`)
		require.Equal(t, http.StatusUnauthorized, status, nom)
		require.Equal(t, "jeton_refuse", out["error"], nom)
	}
	status, _ = e.post("listes.lister", "", "", `{}`)
	require.Equal(t, http.StatusUnauthorized, status, "sans jeton")
	require.Len(t, e.d.paths, 1, "un seul geste a atteint l'application")
}

package hubapi_test

// Bout en bout sur une route UPSTREAM réelle : le vrai ContactHandler (son RequireAuth d'origine, son handleList), derrière le
// garde du mux. Seul le service de contacts est un mock. Un JWT d'app ES256 signé par une clé du JWKS de test doit atteindre la
// route avec les droits de la personne ; un JWT refusé ne l'atteint jamais.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	domainmocks "github.com/Notifuse/notifuse/internal/domain/mocks"
	httpHandler "github.com/Notifuse/notifuse/internal/http"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/hubapi"
	"github.com/Notifuse/notifuse/internal/veridian/mcp"
	"github.com/Notifuse/notifuse/pkg/logger"
)

const (
	e2eIss    = "https://app.veridian.site"
	e2eAud    = "notifuse"
	e2eSub    = "11111111-2222-4333-8444-555555555555"
	e2eLocal  = "local-user-1"
	e2eScope  = "apps:lecture:notifuse apps:ecriture:notifuse"
	e2eSecret = "secret-jwt-natif-de-test-1234567890"
)

// e2eSessions : sessions courtes ouvertes par le garde, en mémoire.
type e2eSessions struct{ open map[string]string }

func (s *e2eSessions) Open(_ context.Context, id, userID string, _ time.Time) error {
	if s.open == nil {
		s.open = map[string]string{}
	}
	s.open[id] = userID
	return nil
}

func (s *e2eSessions) Close(_ context.Context, id string) error {
	delete(s.open, id)
	return nil
}

type e2eUsers struct{}

func (e2eUsers) UserIDByHubID(_ context.Context, hub string) (string, error) {
	if hub == e2eSub {
		return e2eLocal, nil
	}
	return "", hubapi.ErrUnknownUser
}

// e2eSetup : clé de test, JWKS servi, garde, et route upstream réelle (contacts.list) sur un mux.
func e2eSetup(t *testing.T) (priv *ecdsa.PrivateKey, handler http.Handler, mock *domainmocks.MockContactService) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	pad := func(b []byte) []byte { return append(make([]byte, 32-len(b)), b...) }
	jwk := map[string]string{"kty": "EC", "crv": "P-256", "kid": "k1",
		"x": base64.RawURLEncoding.EncodeToString(pad(priv.X.Bytes())),
		"y": base64.RawURLEncoding.EncodeToString(pad(priv.Y.Bytes()))}
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{jwk}})
	}))
	t.Cleanup(jwks.Close)

	getSecret := func() ([]byte, error) { return []byte(e2eSecret), nil }
	native := service.NewAuthService(service.AuthServiceConfig{GetSecret: getSecret})

	ctrl := gomock.NewController(t)
	mock = domainmocks.NewMockContactService(ctrl)
	mux := http.NewServeMux()
	httpHandler.NewContactHandler(mock, getSecret, logger.NewLoggerWithLevel("error")).RegisterRoutes(mux)

	gate := &hubapi.Gate{
		Verifier: &mcp.Verifier{JWKSURL: jwks.URL, Issuer: e2eIss, Audience: e2eAud},
		Users:    e2eUsers{},
		Sessions: &e2eSessions{},
		Native:   native,
	}
	return priv, gate.Mux(mux), mock
}

func e2eToken(t *testing.T, priv *ecdsa.PrivateKey, mutate func(*mcp.Claims)) string {
	t.Helper()
	c := &mcp.Claims{Email: "u@x.test", EmailVerified: true, Scope: e2eScope, VeridianSujet: "personne",
		RegisteredClaims: jwt.RegisteredClaims{Issuer: e2eIss, Audience: jwt.ClaimStrings{e2eAud}, Subject: e2eSub,
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(10 * time.Minute)), IssuedAt: jwt.NewNumericDate(time.Now()), ID: "j1"}}
	if mutate != nil {
		mutate(c)
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, c)
	tok.Header["kid"] = "k1"
	s, err := tok.SignedString(priv)
	require.NoError(t, err)
	return s
}

func TestBoutEnBout_RouteUpstreamAvecLesDroitsDeLaPersonne(t *testing.T) {
	priv, handler, mock := e2eSetup(t)
	var userSeen string
	mock.EXPECT().GetContacts(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ *domain.GetContactsRequest) (*domain.GetContactsResponse, error) {
			userSeen, _ = ctx.Value(domain.UserIDKey).(string)
			return &domain.GetContactsResponse{}, nil
		})

	req := httptest.NewRequest(http.MethodGet, "/api/contacts.list?workspace_id=ws1", nil)
	req.Header.Set("Authorization", "Bearer "+e2eToken(t, priv, nil))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, e2eLocal, userSeen, "la route upstream voit l'utilisateur local de la personne, pas le sub du Hub")
}

func TestBoutEnBout_JetonRefuseNAtteintJamaisLaRoute(t *testing.T) {
	priv, handler, _ := e2eSetup(t) // aucune attente sur le mock : un appel imprévu ferait échouer le test
	cases := map[string]func(*mcp.Claims){
		"expiré":       func(c *mcp.Claims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Hour)) },
		"mauvaise aud": func(c *mcp.Claims) { c.Audience = jwt.ClaimStrings{"crm"} },
		"service":      func(c *mcp.Claims) { c.VeridianSujet = "service"; c.Email, c.EmailVerified = "", false },
		"sans portée":  func(c *mcp.Claims) { c.Scope = "" },
		"sub inconnu":  func(c *mcp.Claims) { c.Subject = "00000000-0000-4000-8000-000000000000" },
	}
	for nom, mutate := range cases {
		t.Run(nom, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/contacts.list?workspace_id=ws1", nil)
			req.Header.Set("Authorization", "Bearer "+e2eToken(t, priv, mutate))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, rec.Code)
		})
	}
}

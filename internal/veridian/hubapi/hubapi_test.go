package hubapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/internal/veridian/mcp"
)

const (
	testIss     = "https://app.veridian.site"
	testAud     = "notifuse"
	testSub     = "11111111-2222-4333-8444-555555555555"
	testAdmin   = "53245ae1-6bf8-4ec6-870f-32d75b7c0281" // hub_user_id de la liste locale (voie 2)
	testScopes  = "apps:lecture:notifuse apps:ecriture:notifuse"
	testHubSalt = "secret-de-test-non-prod"
)

type hubKey struct {
	priv *ecdsa.PrivateKey
	kid  string
}

func newHubKey(t *testing.T, kid string) hubKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return hubKey{priv: k, kid: kid}
}

func (k hubKey) jwk() map[string]string {
	pad := func(b []byte) []byte { return append(make([]byte, 32-len(b)), b...) }
	return map[string]string{"kty": "EC", "crv": "P-256", "kid": k.kid,
		"x": base64.RawURLEncoding.EncodeToString(pad(k.priv.X.Bytes())),
		"y": base64.RawURLEncoding.EncodeToString(pad(k.priv.Y.Bytes()))}
}

// sign fabrique un JWT d'app valide (personne, portées complètes), puis mutate le laisse casser.
func (k hubKey) sign(t *testing.T, mutate func(*mcp.Claims)) string {
	t.Helper()
	c := &mcp.Claims{Email: "u@x.test", EmailVerified: true, ClientID: "veridian-cli", Scope: testScopes,
		VeridianSujet: "personne",
		RegisteredClaims: jwt.RegisteredClaims{Issuer: testIss, Audience: jwt.ClaimStrings{testAud}, Subject: testSub,
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(10 * time.Minute)), IssuedAt: jwt.NewNumericDate(time.Now()), ID: "j1"}}
	if mutate != nil {
		mutate(c)
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, c)
	tok.Header["kid"] = k.kid
	s, err := tok.SignedString(k.priv)
	require.NoError(t, err)
	return s
}

func jwksServer(t *testing.T, keys ...hubKey) *httptest.Server {
	t.Helper()
	list := []map[string]string{}
	for _, k := range keys {
		list = append(list, k.jwk())
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": list})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// fakeUsers : hub_user_id connus -> id local. Un inconnu rend ErrUnknownUser.
type fakeUsers struct{ known map[string]string }

func (f fakeUsers) UserIDByHubID(_ context.Context, hubID string) (string, error) {
	if id, ok := f.known[hubID]; ok {
		return id, nil
	}
	return "", ErrUnknownUser
}

// fakeSessions garde les sessions ouvertes, pour vérifier ouverture et fermeture.
type fakeSessions struct {
	mu   sync.Mutex
	open map[string]string
}

func (f *fakeSessions) Open(_ context.Context, id, userID string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.open == nil {
		f.open = map[string]string{}
	}
	f.open[id] = userID
	return nil
}

func (f *fakeSessions) Close(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.open, id)
	return nil
}

func (f *fakeSessions) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.open)
}

// upstreamOK : l'authentification de l'application réduite à « un HS256 de l'app ou rien ».
func upstreamOK(called *int) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			*called++
			if r.Header.Get("Authorization") == "Bearer app-hs256" {
				next.ServeHTTP(w, r)
				return
			}
			http.Error(w, `{"error":"upstream"}`, http.StatusUnauthorized)
		})
	}
}

type harness struct {
	gate     *Gate
	key      hubKey
	sessions *fakeSessions
	upCalls  int
	seenUser string
	seenSess string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{key: newHubKey(t, "k1"), sessions: &fakeSessions{}}
	srv := jwksServer(t, h.key)
	h.gate = &Gate{
		Verifier: mcp.NewHubVerifier(testAud),
		Users:    fakeUsers{known: map[string]string{testSub: "local-user-1"}},
		Sessions: h.sessions,
		Admins:   map[string]bool{testAdmin: true},
		HMAC:     middleware.VeridianHMACMiddleware("secret-hmac-de-test"),
	}
	// Le vérificateur pointe sur le JWKS de test (les défauts publics ne sont pas joignables en test).
	h.gate.Verifier = &mcp.Verifier{JWKSURL: srv.URL, Issuer: testIss, Audience: testAud}
	return h
}

// serve passe la requête par le garde puis par un handler qui relève l'identité posée.
func (h *harness) serve(t *testing.T, method, path, auth string, admin bool) *httptest.ResponseRecorder {
	t.Helper()
	h.seenUser, h.seenSess = "", ""
	final := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.seenUser, _ = r.Context().Value(domain.UserIDKey).(string)
		h.seenSess, _ = r.Context().Value(domain.SessionIDKey).(string)
		w.WriteHeader(http.StatusOK)
	})
	var handler http.Handler
	if admin {
		handler = h.gate.AdminOrHMAC()(final)
	} else {
		handler = h.gate.RequireAuth(upstreamOK(&h.upCalls))(final)
	}
	req := httptest.NewRequest(method, path, nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestJetonValideOuvreLaSessionDeLUtilisateur(t *testing.T) {
	h := newHarness(t)
	rec := h.serve(t, http.MethodGet, "/api/contacts.count", "Bearer "+h.key.sign(t, nil), false)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "local-user-1", h.seenUser)
	assert.NotEmpty(t, h.seenSess)
	assert.Equal(t, 0, h.sessions.count(), "la session courte est fermée à la fin de la requête")
	assert.Equal(t, 0, h.upCalls, "un JWT du Hub ne passe pas par l'authentification de l'application")
}

func TestJetonRefuses(t *testing.T) {
	h := newHarness(t)
	other := newHubKey(t, "k1") // même kid, autre clé : signature fausse
	cases := map[string]string{
		"mal signé":         "Bearer " + other.sign(t, nil),
		"mauvaise audience": "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.Audience = jwt.ClaimStrings{"crm"} }),
		"expiré":            "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Hour)) }),
		"sub inconnu":       "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.Subject = "00000000-0000-4000-8000-000000000000" }),
		"email non vérifié": "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.EmailVerified = false }),
		"sujet inconnu":     "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.VeridianSujet = "robot" }),
		"sujet absent":      "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.VeridianSujet = "" }),
	}
	for nom, auth := range cases {
		t.Run(nom, func(t *testing.T) {
			rec := h.serve(t, http.MethodGet, "/api/contacts.count", auth, false)
			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.Empty(t, h.seenUser, "aucune identité posée")
		})
	}
}

func TestCompteDeServiceRefuseSansRepli(t *testing.T) {
	h := newHarness(t)
	auth := "Bearer " + h.key.sign(t, func(c *mcp.Claims) {
		c.VeridianSujet = "service"
		c.Email, c.EmailVerified = "", false
		c.Subject = "22222222-3333-4444-8555-666666666666"
	})
	rec := h.serve(t, http.MethodGet, "/api/contacts.count", auth, false)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, 0, h.upCalls)
	assert.Empty(t, h.seenUser)
}

func TestPortees(t *testing.T) {
	h := newHarness(t)
	lectureSeule := "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.Scope = "apps:lecture:notifuse" })
	rec := h.serve(t, http.MethodGet, "/api/contacts.count", lectureSeule, false)
	assert.Equal(t, http.StatusOK, rec.Code, "une lecture passe avec apps:lecture")
	rec = h.serve(t, http.MethodPost, "/api/contacts.create", lectureSeule, false)
	assert.Equal(t, http.StatusForbidden, rec.Code, "une écriture exige apps:ecriture")
	autreApp := "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.Scope = "apps:lecture:crm apps:ecriture:crm" })
	rec = h.serve(t, http.MethodGet, "/api/contacts.count", autreApp, false)
	assert.Equal(t, http.StatusForbidden, rec.Code, "des portées d'une autre app ne suffisent pas")
}

func TestToleranceHorlogeDe60Secondes(t *testing.T) {
	h := newHarness(t)
	legerement := "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-30 * time.Second)) })
	rec := h.serve(t, http.MethodGet, "/api/contacts.count", legerement, false)
	assert.Equal(t, http.StatusOK, rec.Code, "un exp dépassé de moins de 60 s est accepté")
	trop := "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-2 * time.Minute)) })
	rec = h.serve(t, http.MethodGet, "/api/contacts.count", trop, false)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHS256NeDevientJamaisUneIdentiteDuHub(t *testing.T) {
	h := newHarness(t)
	// HS256 portant un sub du Hub : hors chemin Hub, il tombe sur l'upstream, qui le refuse.
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": testSub, "iss": testIss, "aud": testAud,
		"exp": time.Now().Add(time.Minute).Unix(), "email_verified": true, "veridian_sujet": "personne"})
	s, err := tok.SignedString([]byte(testHubSalt))
	require.NoError(t, err)
	rec := h.serve(t, http.MethodGet, "/api/contacts.count", "Bearer "+s, false)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, 1, h.upCalls, "HS256 tombe sur l'authentification de l'application, jamais sur le Hub")
	assert.Empty(t, h.seenUser)
}

func TestAlgNoneRefuse(t *testing.T) {
	h := newHarness(t)
	tok := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{"sub": testSub, "iss": testIss, "aud": testAud,
		"exp": time.Now().Add(time.Minute).Unix()})
	s, err := tok.SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err)
	rec := h.serve(t, http.MethodGet, "/api/contacts.count", "Bearer "+s, false)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Empty(t, h.seenUser)
}

func TestAdminPlateformeSeulementSurRoutesAdmin(t *testing.T) {
	h := newHarness(t)
	// Personne ordinaire : 403 sur une route admin (le jeton est bon, le rôle non).
	rec := h.serve(t, http.MethodGet, "/api/veridian/admin/tenants", "Bearer "+h.key.sign(t, nil), true)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	admin := h.key.sign(t, func(c *mcp.Claims) { c.VeridianRole = "admin_plateforme" })
	rec = h.serve(t, http.MethodGet, "/api/veridian/admin/tenants", "Bearer "+admin, true)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	bad := newHubKey(t, "k1").sign(t, func(c *mcp.Claims) { c.VeridianRole = "admin_plateforme" })
	rec = h.serve(t, http.MethodGet, "/api/veridian/admin/tenants", "Bearer "+bad, true)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

// Voie 2 (repli) : un hub_user_id de la liste locale est admin même sans claim dans le JWT.
func TestAdminParListeLocaleSansClaim(t *testing.T) {
	h := newHarness(t)
	listed := h.key.sign(t, func(c *mcp.Claims) { c.Subject = testAdmin })
	rec := h.serve(t, http.MethodGet, "/api/veridian/admin/tenants", "Bearer "+listed, true)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// Compte ordinaire : ni claim admin, ni hub_user_id dans la liste. Refusé sur une route admin, accepté sur l'API.
func TestCompteOrdinaireSansClaimNiListeRefuse(t *testing.T) {
	h := newHarness(t)
	ordinaire := "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.VeridianRole = "" })
	rec := h.serve(t, http.MethodGet, "/api/veridian/admin/tenants", ordinaire, true)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = h.serve(t, http.MethodGet, "/api/contacts.count", ordinaire, false)
	assert.Equal(t, http.StatusOK, rec.Code, "un compte ordinaire garde ses droits sur l'API")
}

func TestAdminOrHMACNeLaisseJamaisPasserUnHS256(t *testing.T) {
	h := newHarness(t)
	// Sans JWT ES256 : la signature HMAC reste le seul accès ; ici absente, donc refus par le garde HMAC.
	rec := h.serve(t, http.MethodGet, "/api/veridian/admin/tenants", "", true)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	// Un HS256 d'admin n'ouvre pas la route.
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": testSub, "veridian_role": "admin_plateforme",
		"exp": time.Now().Add(time.Minute).Unix()})
	s, _ := tok.SignedString([]byte(testHubSalt))
	rec = h.serve(t, http.MethodGet, "/api/veridian/admin/tenants", "Bearer "+s, true)
	assert.NotEqual(t, http.StatusOK, rec.Code)
}

func TestErreurBaseNestPasUnRefus(t *testing.T) {
	h := newHarness(t)
	h.gate.Users = errUsers{}
	rec := h.serve(t, http.MethodGet, "/api/contacts.count", "Bearer "+h.key.sign(t, nil), false)
	assert.Equal(t, http.StatusInternalServerError, rec.Code, "une panne de base n'est pas un jeton refusé")
}

type errUsers struct{}

func (errUsers) UserIDByHubID(context.Context, string) (string, error) {
	return "", errors.New("connexion coupée")
}

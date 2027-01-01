package hubapi

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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

// fakeNative fabrique un jeton natif reconnaissable et retient l'utilisateur et la session demandés.
type fakeNative struct {
	user    *domain.User
	session string
	expires time.Time
}

func (f *fakeNative) GenerateUserAuthToken(u *domain.User, sid string, exp time.Time) string {
	f.user, f.session, f.expires = u, sid, exp
	return "native-" + u.ID
}

type harness struct {
	gate     *Gate
	key      hubKey
	sessions *fakeSessions
	native   *fakeNative
	// Ce que la route (ici un leurre) a reçu : en-tête Authorization, et sessions ouvertes pendant son exécution.
	seenAuth     string
	sessionsSeen int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{key: newHubKey(t, "k1"), sessions: &fakeSessions{}, native: &fakeNative{}}
	srv := jwksServer(t, h.key)
	h.gate = &Gate{
		Verifier: &mcp.Verifier{JWKSURL: srv.URL, Issuer: testIss, Audience: testAud},
		Users:    fakeUsers{known: map[string]string{testSub: "local-user-1"}},
		Sessions: h.sessions,
		Native:   h.native,
		Admins:   map[string]bool{testAdmin: true},
		HMAC:     middleware.VeridianHMACMiddleware("secret-hmac-de-test"),
	}
	return h
}

// serve passe la requête par le garde (mux, ou AdminOrHMAC pour une route admin) vers une route leurre.
func (h *harness) serve(t *testing.T, method, path, auth string, admin bool) *httptest.ResponseRecorder {
	t.Helper()
	h.seenAuth, h.sessionsSeen = "", -1
	route := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.seenAuth = r.Header.Get("Authorization")
		h.sessionsSeen = h.sessions.count()
		w.WriteHeader(http.StatusOK)
	})
	var handler http.Handler
	if admin {
		handler = h.gate.AdminOrHMAC()(route)
	} else {
		handler = h.gate.Mux(route)
	}
	req := httptest.NewRequest(method, path, nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestJetonValideRemplaceLEnTeteParUnJetonNatifDeLUtilisateur(t *testing.T) {
	h := newHarness(t)
	rec := h.serve(t, http.MethodGet, "/api/contacts.list", "Bearer "+h.key.sign(t, nil), false)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "Bearer native-local-user-1", h.seenAuth, "le JWT du Hub est remplacé par le jeton natif de Mail")
	require.NotNil(t, h.native.user)
	assert.Equal(t, "local-user-1", h.native.user.ID)
	assert.NotEmpty(t, h.native.session)
	assert.Equal(t, 1, h.sessionsSeen, "la session courte est ouverte pendant la requête")
	assert.Equal(t, 0, h.sessions.count(), "et fermée à la fin de la requête")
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
			rec := h.serve(t, http.MethodGet, "/api/contacts.list", auth, false)
			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.Empty(t, h.seenAuth, "la route n'est jamais atteinte")
			assert.Nil(t, h.native.user, "aucun jeton natif émis")
		})
	}
}

const testCompte = "22222222-3333-4444-8555-666666666666"

// service : jeton d'un compte de service (contrat CLI §6.5) : sub = veridian_compte, ni adresse ni rôle.
func service(mutate func(*mcp.Claims)) func(*mcp.Claims) {
	return func(c *mcp.Claims) {
		c.VeridianSujet, c.VeridianCompte, c.Subject = "service", testCompte, testCompte
		c.Email, c.EmailVerified = "", false
		if mutate != nil {
			mutate(c)
		}
	}
}

// Un compte de service n'ouvre JAMAIS les données d'un espace (contrat CLI §6.5) : l'assistance passe par hub open.
func TestCompteDeServiceFermeAuxDonneesDEspace(t *testing.T) {
	h := newHarness(t)
	rec := h.serve(t, http.MethodGet, "/api/contacts.list", "Bearer "+h.key.sign(t, service(nil)), false)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Empty(t, h.seenAuth, "aucune route d'espace atteinte")
}

// Compte de service plateforme : routes d'administration, portée selon la méthode ; refus d'un compte d'organisation,
// d'un compte sans identifiant stable, d'une autre audience.
func TestCompteDeServicePlateformeSurRoutesAdmin(t *testing.T) {
	h := newHarness(t)
	ecrit := "Bearer " + h.key.sign(t, service(func(c *mcp.Claims) { c.Scope = "apps:ecriture:" + appKey }))
	lit := "Bearer " + h.key.sign(t, service(func(c *mcp.Claims) { c.Scope = "apps:lecture:" + appKey }))

	rec := h.serve(t, http.MethodPost, "/api/tenants/provision", ecrit, true)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = h.serve(t, http.MethodGet, "/api/veridian/admin/tenants", lit, true)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = h.serve(t, http.MethodGet, "/api/veridian/admin/tenants", ecrit, true)
	assert.Equal(t, http.StatusOK, rec.Code, "l'écriture inclut la lecture : "+rec.Body.String())

	refus := map[string]struct {
		method, auth string
		want         int
	}{
		"lecture sur une écriture": {http.MethodPost, lit, http.StatusForbidden},
		"compte d'organisation":    {http.MethodPost, "Bearer " + h.key.sign(t, service(func(c *mcp.Claims) { c.Scope = "apps:ecriture:" + appKey; c.VeridianOrg = "org-1" })), http.StatusForbidden},
		"sans identifiant stable":  {http.MethodPost, "Bearer " + h.key.sign(t, service(func(c *mcp.Claims) { c.Scope = "apps:ecriture:" + appKey; c.VeridianCompte = "" })), http.StatusUnauthorized},
		"audience crm":             {http.MethodPost, "Bearer " + h.key.sign(t, service(func(c *mcp.Claims) { c.Scope = "apps:ecriture:" + appKey; c.Audience = jwt.ClaimStrings{"crm"} })), http.StatusUnauthorized},
	}
	for nom, c := range refus {
		rec := h.serve(t, c.method, "/api/tenants/provision", c.auth, true)
		assert.Equal(t, c.want, rec.Code, nom)
	}
}

func TestPortees(t *testing.T) {
	h := newHarness(t)
	lectureSeule := "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.Scope = "apps:lecture:notifuse" })
	rec := h.serve(t, http.MethodGet, "/api/contacts.list", lectureSeule, false)
	assert.Equal(t, http.StatusOK, rec.Code, "une lecture passe avec apps:lecture")
	rec = h.serve(t, http.MethodPost, "/api/contacts.create", lectureSeule, false)
	assert.Equal(t, http.StatusForbidden, rec.Code, "une écriture exige apps:ecriture")
	autreApp := "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.Scope = "apps:lecture:crm apps:ecriture:crm" })
	rec = h.serve(t, http.MethodGet, "/api/contacts.list", autreApp, false)
	assert.Equal(t, http.StatusForbidden, rec.Code, "des portées d'une autre app ne suffisent pas")
}

func TestToleranceHorlogeDe60Secondes(t *testing.T) {
	h := newHarness(t)
	legerement := "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-30 * time.Second)) })
	rec := h.serve(t, http.MethodGet, "/api/contacts.list", legerement, false)
	assert.Equal(t, http.StatusOK, rec.Code, "un exp dépassé de moins de 60 s est accepté")
	trop := "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-2 * time.Minute)) })
	rec = h.serve(t, http.MethodGet, "/api/contacts.list", trop, false)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

// Un jeton qui n'est pas ES256 ne devient jamais une identité du Hub : il passe inchangé à l'authentification existante.
func TestHS256NeDevientJamaisUneIdentiteDuHub(t *testing.T) {
	h := newHarness(t)
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": testSub, "iss": testIss, "aud": testAud,
		"exp": time.Now().Add(time.Minute).Unix(), "email_verified": true, "veridian_sujet": "personne"})
	s, err := tok.SignedString([]byte(testHubSalt))
	require.NoError(t, err)
	h.serve(t, http.MethodGet, "/api/contacts.list", "Bearer "+s, false)
	assert.Equal(t, "Bearer "+s, h.seenAuth, "HS256 n'est pas réécrit")
	assert.Nil(t, h.native.user, "aucun jeton natif pour un HS256 du Hub")
}

func TestAlgNoneNeDevientJamaisUneIdentite(t *testing.T) {
	h := newHarness(t)
	tok := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{"sub": testSub, "iss": testIss, "aud": testAud,
		"exp": time.Now().Add(time.Minute).Unix()})
	s, err := tok.SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err)
	h.serve(t, http.MethodGet, "/api/contacts.list", "Bearer "+s, false)
	assert.Nil(t, h.native.user)
}

// Le garde ne touche ni /api/mcp (son propre vérificateur, autre audience) ni un chemin hors /api/.
func TestMcpEtHorsApiNonGardes(t *testing.T) {
	h := newHarness(t)
	auth := "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.Audience = jwt.ClaimStrings{"https://notifuse.app.veridian.site/api/mcp"} })
	h.serve(t, http.MethodPost, "/api/mcp", auth, false)
	assert.Equal(t, auth, h.seenAuth, "la porte MCP reçoit son jeton tel quel")
	h.serve(t, http.MethodGet, "/console/index.html", auth, false)
	assert.Equal(t, auth, h.seenAuth, "hors /api/, rien n'est réécrit")
}

// Une action demandée par une autre app porte un jeton signé pour l'adresse des actions : le mux la laisse à sa porte, intacte.
func TestActionsDesAppsLaisseesALeurPorte(t *testing.T) {
	h := newHarness(t)
	auth := "Bearer " + h.key.sign(t, func(c *mcp.Claims) {
		c.Audience = jwt.ClaimStrings{"https://notifuse.app.veridian.site/api/veridian/actions"}
	})
	rec := h.serve(t, http.MethodPost, "/api/veridian/actions/listes.lister", auth, false)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, auth, h.seenAuth, "en-tête inchangé : c'est la porte des actions qui juge")
	// Le même jeton n'ouvre aucune autre route, et la porte des actions n'est pas exemptée du rate-limit.
	assert.Equal(t, http.StatusUnauthorized, h.serve(t, http.MethodGet, "/api/contacts.list", auth, false).Code)
	assert.Equal(t, http.StatusUnauthorized, h.serve(t, http.MethodGet, "/api/veridian/actionsx", auth, false).Code)
	r := httptest.NewRequest(http.MethodPost, "/api/veridian/actions/listes.lister", nil)
	r.Header.Set("Authorization", "Bearer "+h.key.sign(t, service(func(c *mcp.Claims) { c.Scope = "apps:ecriture:" + appKey })))
	assert.False(t, h.gate.PlatformService(r))
}

// La classe : toute porte dont l'audience est sa propre adresse vérifie elle-même son jeton, le mux doit la laisser passer. Lu
// dans les sources (les actions ont manqué du 11/12 au 01/01, aucun test ne passait par la chaîne complète).
func TestToutePorteAvecSaPropreAudienceEchappeAuMux(t *testing.T) {
	audience := regexp.MustCompile(`(?i)audience\w*\s*=\s*"https://[a-z.]+(/api/[^"]+)"`)
	vues := map[string]bool{}
	require.NoError(t, filepath.Walk(filepath.Join("..", ".."), func(chemin string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(chemin, ".go") || strings.HasSuffix(chemin, "_test.go") {
			return err
		}
		b, err := os.ReadFile(chemin)
		if err != nil {
			return err
		}
		for _, m := range audience.FindAllStringSubmatch(string(b), -1) {
			vues[m[1]] = true
			assert.False(t, apiPath(m[1]+"/x"), "%s (%s) a sa propre audience mais le mux la refuse : l'ajouter à ownGatePrefixes", m[1], chemin)
		}
		return nil
	}))
	assert.Len(t, vues, 2, "portes trouvées dans les sources : MCP et actions ; zéro voudrait dire un motif cassé (%v)", vues)
}

// Le garde est devant le journal d'accès : chaque refus laisse une ligne, sans jeton ni identité ; une requête admise, aucune.
func TestChaqueRefusDuGardeLaisseUneLigne(t *testing.T) {
	h := newHarness(t)
	var journal bytes.Buffer
	log.SetOutput(&journal)
	defer log.SetOutput(os.Stderr)
	jeton := h.key.sign(t, func(c *mcp.Claims) { c.Audience = jwt.ClaimStrings{"autre"} })
	assert.Equal(t, http.StatusUnauthorized, h.serve(t, http.MethodGet, "/api/contacts.list", "Bearer "+jeton, false).Code)
	assert.Contains(t, journal.String(), `statut=401 route=GET /api/contacts.list motif="jeton du Hub refusé"`)
	assert.NotContains(t, journal.String(), jeton)
	assert.NotContains(t, journal.String(), "@")
	journal.Reset()
	assert.Equal(t, http.StatusOK, h.serve(t, http.MethodGet, "/api/contacts.list", "Bearer "+h.key.sign(t, nil), false).Code)
	assert.Empty(t, journal.String())
}

func TestAdminPlateformeSeulementSurRoutesAdmin(t *testing.T) {
	h := newHarness(t)
	rec := h.serve(t, http.MethodGet, "/api/veridian/admin/tenants", "Bearer "+h.key.sign(t, nil), true)
	assert.Equal(t, http.StatusForbidden, rec.Code, "une personne ordinaire est refusée sur une route admin")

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
	rec = h.serve(t, http.MethodGet, "/api/contacts.list", ordinaire, false)
	assert.Equal(t, http.StatusOK, rec.Code, "un compte ordinaire garde ses droits sur l'API")
}

func TestAdminOrHMACNeLaisseJamaisPasserUnHS256(t *testing.T) {
	h := newHarness(t)
	rec := h.serve(t, http.MethodGet, "/api/veridian/admin/tenants", "", true)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "sans JWT ES256, le garde HMAC décide seul")
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": testAdmin, "veridian_role": "admin_plateforme",
		"exp": time.Now().Add(time.Minute).Unix()})
	s, _ := tok.SignedString([]byte(testHubSalt))
	rec = h.serve(t, http.MethodGet, "/api/veridian/admin/tenants", "Bearer "+s, true)
	assert.NotEqual(t, http.StatusOK, rec.Code)
}

func TestErreurBaseNestPasUnRefus(t *testing.T) {
	h := newHarness(t)
	h.gate.Users = errUsers{}
	rec := h.serve(t, http.MethodGet, "/api/contacts.list", "Bearer "+h.key.sign(t, nil), false)
	assert.Equal(t, http.StatusInternalServerError, rec.Code, "une panne de base n'est pas un jeton refusé")
}

type errUsers struct{}

func (errUsers) UserIDByHubID(context.Context, string) (string, error) {
	return "", errors.New("connexion coupée")
}

// Les routes d'administration du Hub (/api/hub/*, /api/veridian/membres) ne passent jamais par le mux : leur garde de route
// (AdminOrHMAC) décide. Sinon le compte de service y recevait « données d'espace fermées » (vu en prod le 12/12).
func TestMuxLaisseLesRoutesAdminDuHubAuGardeDeRoute(t *testing.T) {
	h := newHarness(t)
	auth := "Bearer " + h.key.sign(t, service(func(c *mcp.Claims) { c.Scope = "apps:ecriture:" + appKey }))
	for _, p := range []string{"/api/hub/users", "/api/hub/workspace-admins", "/api/hub/tenants/link", "/api/veridian/membres"} {
		rec := h.serve(t, http.MethodGet, p, auth, false)
		assert.Equal(t, http.StatusOK, rec.Code, p+" : le mux ne doit pas décider")
		assert.Equal(t, auth, h.seenAuth, p+" : en-tête inchangé, laissé au garde de route")
	}
}

// Toute route gardée par AdminOrHMAC doit échapper au mux, sinon le compte de service y prend « données d'espace fermées »
// avant d'atteindre sa garde. Le 14/12 l'alias POST /api/veridian/workspaces/{tenantId}/attach-member manquait aux préfixes
// (après /api/veridian/membres le 12/12) : la classe se ferme en lisant les sources, pas une liste écrite à la main.
func TestToutesLesRoutesAdminOrHMACEchappentAuMux(t *testing.T) {
	racine := filepath.Join("..", "..")
	gardeDeclaree := regexp.MustCompile(`(\w+)\s*:=\s*hubapi\.NewGate\([^\n]*\)\.AdminOrHMAC\(\)`)
	route := regexp.MustCompile(`mux\.Handle\("[A-Z]+ (/api/[^"]+)",\s*(\w+)\(`)
	enLigne := regexp.MustCompile(`mux\.Handle\("[A-Z]+ (/api/[^"]+)",\s*hubapi\.NewGate\([^\n]*\)\.AdminOrHMAC\(\)\(`)
	vues := 0
	err := filepath.Walk(racine, func(chemin string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(chemin, ".go") || strings.HasSuffix(chemin, "_test.go") {
			return err
		}
		b, err := os.ReadFile(chemin)
		if err != nil || !strings.Contains(string(b), "AdminOrHMAC()") {
			return err
		}
		src := string(b)
		gardes := map[string]bool{}
		for _, m := range gardeDeclaree.FindAllStringSubmatch(src, -1) {
			gardes[m[1]] = true
		}
		// Un assistant qui enveloppe la garde (writeRoute := func(...) http.Handler { return hmac(idem(handler)) }) garde aussi.
		for g := range gardes {
			enveloppe := regexp.MustCompile(`(\w+)\s*:=\s*func\([^)]*\)\s*http\.Handler\s*\{\s*return\s+` + g + `\(`)
			for _, m := range enveloppe.FindAllStringSubmatch(src, -1) {
				gardes[m[1]] = true
			}
		}
		verifier := func(p string) {
			vues++
			concret := regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(p, "x")
			assert.False(t, apiPath(concret), "%s (%s) est gardée par AdminOrHMAC mais le mux la traduit : l'ajouter à adminPrefixes", p, chemin)
		}
		for _, m := range route.FindAllStringSubmatch(src, -1) {
			if gardes[m[2]] {
				verifier(m[1])
			}
		}
		for _, m := range enLigne.FindAllStringSubmatch(src, -1) {
			verifier(m[1])
		}
		return nil
	})
	require.NoError(t, err)
	// Plancher : la lecture des sources doit trouver les routes (49 le 14/12) ; zéro voudrait dire un motif cassé, pas un vert.
	assert.GreaterOrEqual(t, vues, 40, "routes AdminOrHMAC trouvées dans les sources")
}

// Le rate-limit global n'exempte que l'appelant qu'AdminOrHMAC admet comme service : compte plateforme valide, route
// d'administration. Tout le reste (données d'espace, organisation, personne, jeton altéré, HS256, sans jeton) reste compté.
func TestPlatformServiceSeulementCompteDeServicePlateformeSurRouteAdmin(t *testing.T) {
	h := newHarness(t)
	req := func(method, path, auth string) *http.Request {
		r := httptest.NewRequest(method, path, nil)
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		return r
	}
	ok := "Bearer " + h.key.sign(t, service(func(c *mcp.Claims) { c.Scope = "apps:ecriture:" + appKey }))
	assert.True(t, h.gate.PlatformService(req(http.MethodPost, "/api/tenants/provision", ok)))
	assert.True(t, h.gate.PlatformService(req(http.MethodGet, "/api/veridian/admin/tenants", ok)))
	assert.True(t, h.gate.PlatformService(req(http.MethodPost, "/api/veridian/workspaces/x/attach-member", ok)))

	assert.False(t, h.gate.PlatformService(req(http.MethodGet, "/api/contacts.list", ok)), "données d'espace")
	assert.False(t, h.gate.PlatformService(req(http.MethodPost, "/api/mcp", ok)), "porte MCP")
	org := "Bearer " + h.key.sign(t, service(func(c *mcp.Claims) { c.Scope = "apps:ecriture:" + appKey; c.VeridianOrg = "org-1" }))
	assert.False(t, h.gate.PlatformService(req(http.MethodPost, "/api/tenants/provision", org)), "compte d'organisation")
	lecture := "Bearer " + h.key.sign(t, service(func(c *mcp.Claims) { c.Scope = "apps:lecture:" + appKey }))
	assert.False(t, h.gate.PlatformService(req(http.MethodPost, "/api/tenants/provision", lecture)), "écriture sans la portée")
	personne := "Bearer " + h.key.sign(t, func(c *mcp.Claims) { c.Scope = "apps:ecriture:" + appKey })
	assert.False(t, h.gate.PlatformService(req(http.MethodPost, "/api/tenants/provision", personne)), "personne")
	i := strings.LastIndex(ok, ".") + 1
	altere := ok[:i] + map[bool]string{true: "B", false: "A"}[ok[i] == 'A'] + ok[i+1:]
	assert.False(t, h.gate.PlatformService(req(http.MethodPost, "/api/tenants/provision", altere)), "signature altérée")
	hs := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": testCompte, "veridian_sujet": "service"})
	hsTok, err := hs.SignedString([]byte("x"))
	require.NoError(t, err)
	assert.False(t, h.gate.PlatformService(req(http.MethodPost, "/api/tenants/provision", "Bearer "+hsTok)), "HS256")
	assert.False(t, h.gate.PlatformService(req(http.MethodPost, "/api/tenants/provision", "")), "sans jeton")
}

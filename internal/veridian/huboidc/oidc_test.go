package huboidc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	testClientID = "mail-test-client"
	testSecret   = "secret-de-test-0123456789"
	testKID      = "hub-k1"
	testSub      = "7d1c2b3a-0000-4000-8000-000000000001"
)

var t0 = time.Unix(1_800_000_000, 0)

// fakeHub : le fournisseur OIDC du Hub, réduit à ce que Mail consomme (découverte, JWKS, jeton).
type fakeHub struct {
	t       *testing.T
	srv     *httptest.Server
	key     *ecdsa.PrivateKey
	mu      sync.Mutex
	idToken string // jeton renvoyé par le point de jeton
	// challenge : celui reçu à l'autorisation ; le point de jeton vérifie le verifier PKCE contre lui.
	challenge string
	exchanges int
}

func newFakeHub(t *testing.T) *fakeHub {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeHub{t: t, key: key}
	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	issuer := f.srv.URL + "/oidc"
	mux.HandleFunc("/oidc/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 issuer,
			"authorization_endpoint": issuer + "/auth",
			"token_endpoint":         issuer + "/token",
			"jwks_uri":               issuer + "/jwks",
			"end_session_endpoint":   issuer + "/session/end",
		})
	})
	mux.HandleFunc("/oidc/jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"keys": []map[string]string{{
			"kty": "EC", "crv": "P-256", "kid": testKID, "use": "sig", "alg": "ES256",
			"x": b64(key.X.Bytes()), "y": b64(key.Y.Bytes()),
		}}})
	})
	mux.HandleFunc("/oidc/token", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.exchanges++
		user, pass, ok := r.BasicAuth()
		if !ok || user != testClientID || pass != testSecret {
			writeTokenErr(w, http.StatusUnauthorized, "invalid_client")
			return
		}
		if err := r.ParseForm(); err != nil || r.PostForm.Get("code") != "bon-code" {
			writeTokenErr(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if b64(sum[:]) != f.challenge {
			writeTokenErr(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		if f.idToken == "" {
			writeTokenErr(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": f.idToken, "token_type": "Bearer"})
	})
	return f
}

func writeTokenErr(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func (f *fakeHub) issuer() string { return f.srv.URL + "/oidc" }

func (f *fakeHub) exchangeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exchanges
}

// sign : jeton ES256 signé par la clé du Hub (kid du JWKS).
func (f *fakeHub) sign(claims jwt.MapClaims) string {
	f.t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	tok.Header["kid"] = testKID
	s, err := tok.SignedString(f.key)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// idClaims : jeton d'identité valide pour nonce, à modifier par le test.
func (f *fakeHub) idClaims(nonce string) jwt.MapClaims {
	return jwt.MapClaims{
		"iss": f.issuer(), "aud": testClientID, "sub": testSub,
		"iat": t0.Unix(), "exp": t0.Add(10 * time.Minute).Unix(),
		"nonce": nonce, "email": "alice@example.org", "email_verified": true,
	}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func newProvider(t *testing.T, f *fakeHub) *Provider {
	t.Helper()
	p, err := NewProvider(Config{
		Issuer: f.issuer(), ClientID: testClientID, ClientSecret: testSecret,
		RedirectURI: "https://notifuse.test/veridian/oidc/callback",
		HTTP:        f.srv.Client(),
		Now:         func() time.Time { return t0 },
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNewProviderValide(t *testing.T) {
	if _, err := NewProvider(Config{Issuer: "http://exemple.org/oidc", ClientID: "c", ClientSecret: "s", RedirectURI: "r"}); err == nil {
		t.Fatal("un émetteur en http hors boucle locale doit être refusé")
	}
	if _, err := NewProvider(Config{Issuer: "https://app.veridian.site/oidc", ClientID: "c", RedirectURI: "r"}); err == nil {
		t.Fatal("sans secret, rien ne doit démarrer")
	}
	if _, err := NewProvider(Config{Issuer: "https://app.veridian.site/oidc", ClientID: "c", ClientSecret: "s", RedirectURI: "r"}); err != nil {
		t.Fatalf("configuration valide refusée : %v", err)
	}
}

func TestEtatScelleRefuseFalsificationEtExpiration(t *testing.T) {
	f := newFakeHub(t)
	p := newProvider(t, f)
	st, err := p.NewFlow("/console/x", "none")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := p.SealState(st)
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.OpenState(sealed)
	if err != nil || got.State != st.State || got.Prompt != "none" || got.Next != "/console/x" {
		t.Fatalf("aller-retour de l'état : %+v, %v", got, err)
	}
	// Falsification du corps : le HMAC ne suit pas.
	forged := strings.Replace(sealed, ".", ".x", 1)
	if _, err := p.OpenState(forged); err == nil {
		t.Fatal("état falsifié accepté")
	}
	// Une autre clé (autre secret) : refusé.
	other, _ := NewProvider(Config{Issuer: f.issuer(), ClientID: testClientID, ClientSecret: "autre-secret", RedirectURI: "r", HTTP: f.srv.Client()})
	if _, err := other.OpenState(sealed); err == nil {
		t.Fatal("état scellé par un autre secret accepté")
	}
	// Expiré.
	late := newProvider(t, f)
	late.cfg.Now = func() time.Time { return t0.Add(stateTTL + time.Second) }
	if _, err := late.OpenState(sealed); err == nil {
		t.Fatal("état expiré accepté")
	}
}

func TestPKCEEtNonceDansLAutorisation(t *testing.T) {
	f := newFakeHub(t)
	p := newProvider(t, f)
	st, _ := p.NewFlow("", "none")
	raw, err := p.AuthorizeURL(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(raw)
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("prompt") != "none" || q.Get("nonce") != st.Nonce || q.Get("state") != st.State {
		t.Fatalf("paramètres d'autorisation : %v", q)
	}
	if q.Get("code_challenge") != challenge(st.Verifier) {
		t.Fatal("code_challenge n'est pas le S256 du verifier")
	}
	if q.Get("scope") != scopes {
		t.Fatalf("scope : %q", q.Get("scope"))
	}
	st.Prompt = ""
	raw, _ = p.AuthorizeURL(context.Background(), st)
	if strings.Contains(raw, "prompt=") {
		t.Fatal("sans prompt demandé, aucun prompt ne doit partir")
	}
}

func TestVerifyIDTokenBorneLesJetons(t *testing.T) {
	f := newFakeHub(t)
	p := newProvider(t, f)
	ctx := context.Background()
	cases := map[string]struct {
		claims jwt.MapClaims
		nonce  string
		alg    jwt.SigningMethod
		key    interface{}
	}{
		"nonce faux":      {f.idClaims("autre"), "attendu", jwt.SigningMethodES256, f.key},
		"audience faux":   {withClaim(f.idClaims("n"), "aud", "autre-client"), "n", jwt.SigningMethodES256, f.key},
		"émetteur faux":   {withClaim(f.idClaims("n"), "iss", "https://evil.example/oidc"), "n", jwt.SigningMethodES256, f.key},
		"expiré":          {withClaim(f.idClaims("n"), "exp", t0.Add(-time.Hour).Unix()), "n", jwt.SigningMethodES256, f.key},
		"sub absent":      {withoutClaim(f.idClaims("n"), "sub"), "n", jwt.SigningMethodES256, f.key},
		"HS256 accepté ?": {f.idClaims("n"), "n", jwt.SigningMethodHS256, []byte(testSecret)},
		"mauvaise clé":    {f.idClaims("n"), "n", jwt.SigningMethodES256, mustKey(t)},
	}
	for name, c := range cases {
		tok := jwt.NewWithClaims(c.alg, c.claims)
		tok.Header["kid"] = testKID
		s, err := tok.SignedString(c.key)
		if err != nil {
			t.Fatalf("%s : signature de test : %v", name, err)
		}
		if _, err := p.VerifyIDToken(ctx, s, c.nonce); err == nil {
			t.Errorf("%s : jeton accepté à tort", name)
		}
	}
	good := f.sign(f.idClaims("bon"))
	c, err := p.VerifyIDToken(ctx, good, "bon")
	if err != nil {
		t.Fatalf("jeton valide refusé : %v", err)
	}
	if c.Subject != testSub || !c.EmailVerified || c.Email != "alice@example.org" {
		t.Fatalf("revendications lues : %+v", c)
	}
}

func TestVerifyLogoutTokenBorneLesEvenements(t *testing.T) {
	f := newFakeHub(t)
	p := newProvider(t, f)
	ctx := context.Background()
	ev := map[string]interface{}{EventBackchannelLogout: map[string]interface{}{}}
	base := func() jwt.MapClaims {
		return jwt.MapClaims{"iss": f.issuer(), "aud": testClientID, "sub": testSub, "iat": t0.Unix(), "jti": "j1", "events": ev}
	}
	if _, err := p.VerifyLogoutToken(ctx, f.sign(base())); err != nil {
		t.Fatalf("logout token valide refusé : %v", err)
	}
	refus := map[string]jwt.MapClaims{
		"sans événement": withClaim(base(), "events", map[string]interface{}{"autre": map[string]interface{}{}}),
		"avec nonce":     withClaim(base(), "nonce", "n"),
		"iat ancien":     withClaim(base(), "iat", t0.Add(-time.Hour).Unix()),
		"mauvaise aud":   withClaim(base(), "aud", "autre"),
		"sans sub":       withoutClaim(base(), "sub"),
	}
	for name, claims := range refus {
		if _, err := p.VerifyLogoutToken(ctx, f.sign(claims)); err == nil {
			t.Errorf("%s : logout token accepté à tort", name)
		}
	}
}

func TestJWKSInconnuRelanceBornee(t *testing.T) {
	f := newFakeHub(t)
	p := newProvider(t, f)
	ctx := context.Background()
	// Un kid inconnu : le JWKS est relu une fois, puis plus d'une fois dans la fenêtre de 30 s.
	if _, err := p.keyFor(ctx, "inconnu"); err == nil {
		t.Fatal("kid inconnu accepté")
	}
	if _, err := p.keyFor(ctx, testKID); err != nil {
		t.Fatalf("kid connu refusé : %v", err)
	}
	if _, err := p.keyFor(ctx, "autre-inconnu"); err == nil {
		t.Fatal("kid inconnu accepté")
	}
}

func withClaim(c jwt.MapClaims, k string, v interface{}) jwt.MapClaims {
	c[k] = v
	return c
}

func withoutClaim(c jwt.MapClaims, k string) jwt.MapClaims {
	delete(c, k)
	return c
}

func mustKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

package huboidc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

// fakeAccounts : base de comptes en mémoire, avec la trace de chaque écriture.
type fakeAccounts struct {
	mu      sync.Mutex
	byHub   map[string]Account
	byEmail map[string]Account
	linked  []string
	revoked []string
}

func (f *fakeAccounts) ByHubUserID(_ context.Context, id string) (Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a, ok := f.byHub[id]; ok {
		return a, nil
	}
	return Account{}, ErrNoAccount
}

func (f *fakeAccounts) ByEmail(_ context.Context, email string) (Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a, ok := f.byEmail[strings.ToLower(email)]; ok {
		return a, nil
	}
	return Account{}, ErrNoAccount
}

func (f *fakeAccounts) Link(_ context.Context, userID, hubUserID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.linked = append(f.linked, userID+"<-"+hubUserID)
	return nil
}

func (f *fakeAccounts) Workspaces(_ context.Context, ids []string) ([]string, error) {
	return []string{"espace-de-" + strings.Join(ids, "+")}, nil
}

func (f *fakeAccounts) RevokeSessions(_ context.Context, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked = append(f.revoked, userID)
	return nil
}

type env struct {
	hub   *fakeHub
	acc   *fakeAccounts
	hd    *Handlers
	mux   *http.ServeMux
	mints []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	f := newFakeHub(t)
	e := &env{hub: f, acc: &fakeAccounts{
		byHub:   map[string]Account{testSub: {UserID: "u-alice", Email: "alice@example.org", HubUserID: testSub}},
		byEmail: map[string]Account{},
	}}
	e.hd = &Handlers{P: newProvider(t, f), Accounts: e.acc, Secure: true}
	e.hd.Mint = func(_ context.Context, email string) (string, error) {
		e.mints = append(e.mints, email)
		return "JETON-" + email, nil
	}
	e.mux = http.NewServeMux()
	e.hd.Mount(e.mux)
	return e
}

// depart fait un GET sur /veridian/oidc/start et rend la redirection vers le Hub et le cookie d'état.
func (e *env) depart(t *testing.T, query string) (*url.URL, *http.Cookie) {
	t.Helper()
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/veridian/oidc/start?"+query, nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("départ : statut %d, corps %s", rec.Code, rec.Body.String())
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	e.hub.mu.Lock()
	e.hub.challenge = loc.Query().Get("code_challenge")
	e.hub.mu.Unlock()
	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == stateCookie {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("cookie d'état absent")
	}
	return loc, cookie
}

// retour simule le retour du Hub sur le callback.
func (e *env) retour(cookie *http.Cookie, query url.Values) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/veridian/oidc/callback?"+query.Encode(), nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	e.mux.ServeHTTP(rec, req)
	return rec
}

func cookieNamed(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestStartEnvoieAuHubEnPromptNone(t *testing.T) {
	e := newEnv(t)
	loc, cookie := e.depart(t, "prompt=none&next=/console/pages")
	q := loc.Query()
	if q.Get("prompt") != "none" || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("départ silencieux mal formé : %v", q)
	}
	if !cookie.HttpOnly || !cookie.Secure || cookie.Path != stateCookiePath {
		t.Fatalf("cookie d'état : HttpOnly=%v Secure=%v Path=%q", cookie.HttpOnly, cookie.Secure, cookie.Path)
	}
}

func TestStartRefuseUnPromptInconnu(t *testing.T) {
	e := newEnv(t)
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/veridian/oidc/start?prompt=login", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("prompt=login : statut %d", rec.Code)
	}
}

func TestStartSansNextDouteuxNeSertPas(t *testing.T) {
	e := newEnv(t)
	_, cookie := e.depart(t, "next=https://evil.example/x")
	st, err := e.hd.P.OpenState(cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	if st.Next != "" {
		t.Fatalf("destination hors console gardée : %q", st.Next)
	}
}

func TestCallbackConnecteLaPersonneReliee(t *testing.T) {
	e := newEnv(t)
	loc, cookie := e.depart(t, "next=/console/pages")
	e.hub.idToken = e.hub.sign(e.hub.idClaims(loc.Query().Get("nonce")))
	rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}})
	if rec.Code != http.StatusOK {
		t.Fatalf("statut %d : %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "JETON-alice@example.org") || !strings.Contains(body, "/console/pages") {
		t.Fatalf("page de session incomplète : %s", body)
	}
	if len(e.mints) != 1 || len(e.acc.linked) != 0 {
		t.Fatalf("mints=%v liens=%v", e.mints, e.acc.linked)
	}
	if c := cookieNamed(rec, stateCookie); c == nil || c.MaxAge >= 0 {
		t.Fatal("cookie d'état non effacé après usage")
	}
}

// L'adresse gardée est celle que le Hub prouve, pas celle de notre fiche ; une adresse qu'il ne prouve pas n'est pas gardée.
func TestCallbackGardeLAdresseQueLeHubProuve(t *testing.T) {
	for prouvee, attendu := range map[bool]string{true: "nouvelle@example.org", false: ""} {
		e := newEnv(t)
		vu := ""
		e.hd.Attester = func(_ context.Context, userID, email string) { vu = email }
		loc, cookie := e.depart(t, "next=/console/pages")
		c := e.hub.idClaims(loc.Query().Get("nonce"))
		c["email"], c["email_verified"] = "nouvelle@example.org", prouvee
		e.hub.idToken = e.hub.sign(c)
		if rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}}); rec.Code != http.StatusOK {
			t.Fatalf("statut %d", rec.Code)
		}
		if vu != attendu {
			t.Fatalf("prouvée=%v : gardé %q, attendu %q", prouvee, vu, attendu)
		}
	}
}

func TestCallbackRefusePromptNoneSansSessionSansReboucler(t *testing.T) {
	e := newEnv(t)
	loc, cookie := e.depart(t, "prompt=none")
	rec := e.retour(cookie, url.Values{"error": {"login_required"}, "state": {loc.Query().Get("state")}})
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/console/signin" {
		t.Fatalf("login_required : statut %d, cible %q", rec.Code, rec.Header().Get("Location"))
	}
	if c := cookieNamed(rec, autoBounceCookie); c == nil || c.Value != "1" {
		t.Fatal("repère de rebond absent : la page de connexion bouclerait")
	}
	if len(e.mints) != 0 {
		t.Fatal("aucune session sans session Hub")
	}
}

func TestCallbackErreurInteractiveEcrantUnePage(t *testing.T) {
	e := newEnv(t)
	loc, cookie := e.depart(t, "")
	rec := e.retour(cookie, url.Values{"error": {"access_denied"}, "state": {loc.Query().Get("state")}})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("refus interactif : statut %d", rec.Code)
	}
}

func TestCallbackRefusesEtatFauxOuAbsent(t *testing.T) {
	e := newEnv(t)
	loc, cookie := e.depart(t, "")
	e.hub.idToken = e.hub.sign(e.hub.idClaims(loc.Query().Get("nonce")))
	if rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {"autre"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("state falsifié : %d", rec.Code)
	}
	if rec := e.retour(nil, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("sans cookie : %d", rec.Code)
	}
	if e.hub.exchangeCount() != 0 || len(e.mints) != 0 {
		t.Fatal("un état invalide ne doit atteindre ni le point de jeton ni la session")
	}
}

func TestCallbackRefuseUnJetonFaux(t *testing.T) {
	cases := map[string]func(f *fakeHub, nonce string) string{
		"nonce faux": func(f *fakeHub, _ string) string { return f.sign(f.idClaims("autre")) },
		"audience":   func(f *fakeHub, n string) string { return f.sign(withClaim(f.idClaims(n), "aud", "autre")) },
		"expiré": func(f *fakeHub, n string) string {
			return f.sign(withClaim(f.idClaims(n), "exp", t0.Add(-time.Hour).Unix()))
		},
		"jeton vide": func(f *fakeHub, _ string) string { return "" },
	}
	for name, mk := range cases {
		e := newEnv(t)
		loc, cookie := e.depart(t, "")
		e.hub.idToken = mk(e.hub, loc.Query().Get("nonce"))
		rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}})
		if rec.Code == http.StatusOK || len(e.mints) != 0 {
			t.Errorf("%s : statut %d, sessions ouvertes %v", name, rec.Code, e.mints)
		}
	}
}

func TestCallbackRefuseCodeQuiNestPasLeBonPKCE(t *testing.T) {
	e := newEnv(t)
	loc, cookie := e.depart(t, "")
	e.hub.idToken = e.hub.sign(e.hub.idClaims(loc.Query().Get("nonce")))
	e.hub.mu.Lock()
	e.hub.challenge = "mauvais-challenge"
	e.hub.mu.Unlock()
	rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}})
	if rec.Code == http.StatusOK || len(e.mints) != 0 {
		t.Fatalf("PKCE non vérifié : statut %d", rec.Code)
	}
}

func TestCallbackNeCreeNiNeLieRienPourUnInconnu(t *testing.T) {
	e := newEnv(t)
	e.acc.byHub = map[string]Account{}
	loc, cookie := e.depart(t, "")
	claims := e.hub.idClaims(loc.Query().Get("nonce"))
	e.hub.idToken = e.hub.sign(claims)
	rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}})
	if rec.Code != http.StatusForbidden || len(e.mints) != 0 || len(e.acc.linked) != 0 {
		t.Fatalf("inconnu : statut %d, mints %v, liens %v", rec.Code, e.mints, e.acc.linked)
	}
}

func TestCallbackLieUnCompteNonRelieParAdresseProuvee(t *testing.T) {
	e := newEnv(t)
	e.acc.byHub = map[string]Account{}
	e.acc.byEmail["alice@example.org"] = Account{UserID: "u-alice", Email: "alice@example.org"}
	loc, cookie := e.depart(t, "")
	e.hub.idToken = e.hub.sign(e.hub.idClaims(loc.Query().Get("nonce")))
	rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}})
	if rec.Code != http.StatusOK || len(e.acc.linked) != 1 || e.acc.linked[0] != "u-alice<-"+testSub {
		t.Fatalf("adresse prouvée : statut %d, liens %v", rec.Code, e.acc.linked)
	}
}

func TestCallbackNeLiePasSansAdresseProuvee(t *testing.T) {
	e := newEnv(t)
	e.acc.byHub = map[string]Account{}
	e.acc.byEmail["alice@example.org"] = Account{UserID: "u-alice", Email: "alice@example.org"}
	loc, cookie := e.depart(t, "")
	claims := withClaim(e.hub.idClaims(loc.Query().Get("nonce")), "email_verified", false)
	e.hub.idToken = e.hub.sign(claims)
	rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}})
	if rec.Code == http.StatusOK || len(e.acc.linked) != 0 || len(e.mints) != 0 {
		t.Fatalf("adresse non prouvée : statut %d, liens %v", rec.Code, e.acc.linked)
	}
}

func TestCallbackNeReecritPasUnLienAilleurs(t *testing.T) {
	e := newEnv(t)
	e.acc.byHub = map[string]Account{}
	e.acc.byEmail["alice@example.org"] = Account{UserID: "u-alice", Email: "alice@example.org", HubUserID: "autre-personne"}
	loc, cookie := e.depart(t, "")
	e.hub.idToken = e.hub.sign(e.hub.idClaims(loc.Query().Get("nonce")))
	rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}})
	if rec.Code == http.StatusOK || len(e.acc.linked) != 0 {
		t.Fatalf("compte relié ailleurs : statut %d, liens %v", rec.Code, e.acc.linked)
	}
}

func TestCallbackRefuseUnComptePersonneSupprimeAuHub(t *testing.T) {
	e := newEnv(t)
	e.acc.byHub[testSub] = Account{UserID: "u-alice", Email: "alice@example.org", HubUserID: testSub, Closed: true}
	loc, cookie := e.depart(t, "")
	e.hub.idToken = e.hub.sign(e.hub.idClaims(loc.Query().Get("nonce")))
	rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}})
	if rec.Code == http.StatusOK || len(e.mints) != 0 {
		t.Fatalf("compte supprimé au Hub : statut %d", rec.Code)
	}
}

func TestBackchannelCoupeLesSessionsDeLaPersonne(t *testing.T) {
	e := newEnv(t)
	tok := e.hub.sign(jwt.MapClaims{
		"iss": e.hub.issuer(), "aud": testClientID, "sub": testSub, "iat": t0.Unix(), "jti": "j",
		"events": map[string]interface{}{EventBackchannelLogout: map[string]interface{}{}},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/veridian/oidc/backchannel-logout", strings.NewReader("logout_token="+url.QueryEscape(tok)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	e.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(e.acc.revoked) != 1 || e.acc.revoked[0] != "u-alice" {
		t.Fatalf("back-channel : statut %d, révoqués %v", rec.Code, e.acc.revoked)
	}
}

func TestBackchannelRefuseUnJetonFauxSansRien(t *testing.T) {
	e := newEnv(t)
	tok := e.hub.sign(jwt.MapClaims{
		"iss": e.hub.issuer(), "aud": testClientID, "sub": testSub, "iat": t0.Unix(), "nonce": "interdit",
		"events": map[string]interface{}{EventBackchannelLogout: map[string]interface{}{}},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/veridian/oidc/backchannel-logout", strings.NewReader("logout_token="+url.QueryEscape(tok)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	e.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || len(e.acc.revoked) != 0 {
		t.Fatalf("logout token refusé : statut %d, révoqués %v", rec.Code, e.acc.revoked)
	}
}

func TestBackchannelPersonneInconnueNeCoupeRien(t *testing.T) {
	e := newEnv(t)
	tok := e.hub.sign(jwt.MapClaims{
		"iss": e.hub.issuer(), "aud": testClientID, "sub": "inconnu", "iat": t0.Unix(),
		"events": map[string]interface{}{EventBackchannelLogout: map[string]interface{}{}},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/veridian/oidc/backchannel-logout", strings.NewReader("logout_token="+url.QueryEscape(tok)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	e.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(e.acc.revoked) != 0 {
		t.Fatalf("personne inconnue : statut %d, révoqués %v", rec.Code, e.acc.revoked)
	}
}

// Depuis le Hub ab211c7, veridian_orgs peut porter une organisation SANS role (simple membre). Le retour la tolère : même
// connexion qu'avec un rôle, sans erreur, et aucun rôle n'est déduit ni écrit (la connexion ne lit que sub et l'adresse).
func TestCallbackTolereUneOrganisationSansRole(t *testing.T) {
	formes := map[string]interface{}{
		"membre sans role": []interface{}{map[string]interface{}{"id": "org-1", "name": "Agence"}},
		"role et sans role": []interface{}{
			map[string]interface{}{"id": "org-1", "name": "Agence", "role": "admin"},
			map[string]interface{}{"id": "org-2", "name": "Client"},
		},
		"role nul":   []interface{}{map[string]interface{}{"id": "org-1", "role": nil}},
		"liste vide": []interface{}{},
	}
	for nom, orgs := range formes {
		t.Run(nom, func(t *testing.T) {
			e := newEnv(t)
			loc, cookie := e.depart(t, "next=/console/pages")
			e.hub.idToken = e.hub.sign(withClaim(e.hub.idClaims(loc.Query().Get("nonce")), "veridian_orgs", orgs))
			rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}})
			if rec.Code != http.StatusOK {
				t.Fatalf("statut %d : %s", rec.Code, rec.Body.String())
			}
			if body := rec.Body.String(); !strings.Contains(body, "JETON-alice@example.org") || strings.Contains(body, "role") {
				t.Fatalf("session absente ou rôle exposé : %s", body)
			}
			if len(e.mints) != 1 || e.mints[0] != "alice@example.org" || len(e.acc.linked) != 0 {
				t.Fatalf("mints=%v liens=%v", e.mints, e.acc.linked)
			}
		})
	}
}

// Deux onglets, première connexion : l'autre pose le lien après notre lecture par identifiant et avant notre lecture par adresse. C'est la même
// personne, elle entre. Le compte d'une autre reste refusé, et un compte supprimé aussi (CI rouge une fois, le 02/01/2027).
func TestResolve_LinkedByAnotherTabBetweenTheTwoReads(t *testing.T) {
	const moi = "11111111-1111-4111-8111-11111111aaaa"
	for nom, c := range map[string]struct {
		compte Account
		refus  string
	}{
		"la même personne":              {Account{UserID: "u1", HubUserID: moi}, ""},
		"même identifiant, autre casse": {Account{UserID: "u1", HubUserID: strings.ToUpper(moi)}, ""},
		"une autre personne":            {Account{UserID: "u1", HubUserID: "22222222-2222-4222-8222-222222222222"}, ReasonOtherPerson},
		"supprimé entre-temps":          {Account{UserID: "u1", HubUserID: moi, Closed: true}, ReasonDeleted},
	} {
		f := &fakeAccounts{byHub: map[string]Account{}, byEmail: map[string]Account{"a@x.test": c.compte}}
		acc, err := (&Handlers{Accounts: f}).resolve(context.Background(), &IDClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: moi}, Email: "a@x.test", EmailVerified: true})
		if c.refus == "" {
			require.NoError(t, err, nom)
			require.Equal(t, "u1", acc.UserID, nom)
		} else {
			var r *Refusal
			require.ErrorAs(t, err, &r, nom)
			require.Equal(t, c.refus, r.Reason, nom)
		}
		require.Empty(t, f.linked, nom)
	}
}

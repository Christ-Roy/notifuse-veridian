package huboidc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const jetonAlice = "JETON-alice@example.org"

// connecter joue une vraie connexion et rend l'id_token du Hub et les cookies que le navigateur garde.
func (e *env) connecter(t *testing.T, enPlus string) (string, []*http.Cookie) {
	t.Helper()
	e.hd.P.cfg.PostLogoutURI = "https://mail.example.org/console/signin"
	loc, cookie := e.depart(t, "next=/console")
	claims := e.hub.idClaims(loc.Query().Get("nonce"))
	if enPlus != "" {
		claims["remplissage"] = enPlus
	}
	e.hub.idToken = e.hub.sign(claims)
	rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}})
	if rec.Code != http.StatusOK {
		t.Fatalf("connexion : statut %d", rec.Code)
	}
	var gardes []*http.Cookie
	for _, c := range rec.Result().Cookies() {
		if strings.HasPrefix(c.Name, hintCookie) && c.MaxAge > 0 {
			if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != stateCookiePath || len(c.Value) > hintPieceMax {
				t.Fatalf("cookie de l'id_token mal protégé : %+v", c)
			}
			gardes = append(gardes, c)
		}
	}
	return e.hub.idToken, gardes
}

func (e *env) quitter(session string, cookies []*http.Cookie, entetes map[string]string) (*httptest.ResponseRecorder, url.Values) {
	req := httptest.NewRequest(http.MethodPost, logoutPath, strings.NewReader(url.Values{"session": {session}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range entetes {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if loc == nil {
		loc = &url.URL{}
	}
	return rec, loc.Query()
}

func TestLogout_FermeLeHubAvecLIdTokenDeLaSession(t *testing.T) {
	for nom, enPlus := range map[string]string{"compte simple": "", "compte de nombreuses organisations": strings.Repeat("o", 4000)} {
		e := newEnv(t)
		idToken, cookies := e.connecter(t, enPlus)
		if len(cookies) == 0 || (enPlus != "" && len(cookies) < 2) {
			t.Fatalf("%s : %d cookie(s) gardé(s)", nom, len(cookies))
		}
		rec, q := e.quitter(jetonAlice, cookies, map[string]string{"Sec-Fetch-Site": "same-origin"})
		if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), e.hub.srv.URL+"/oidc/session/end?") {
			t.Fatalf("%s : statut %d vers %s", nom, rec.Code, rec.Header().Get("Location"))
		}
		if q.Get("id_token_hint") != idToken || q.Get("client_id") != testClientID || q.Get("post_logout_redirect_uri") != "https://mail.example.org/console/signin" {
			t.Fatalf("%s : paramètres de fin de session faux", nom)
		}
		for i := 0; i < hintPieces; i++ {
			if c := cookieNamed(rec, hintCookie+string(rune('0'+i))); c == nil || c.MaxAge >= 0 || c.Value != "" {
				t.Fatalf("%s : morceau %d non effacé", nom, i)
			}
		}
		if c := cookieNamed(rec, logoutCookie); c == nil || c.Value != "1" || c.HttpOnly {
			t.Fatal("repère de déconnexion absent ou illisible par la console : elle se reconnecterait seule")
		}
	}
}

// Sans id_token à nous, le Hub demande confirmation : ni erreur, ni id_token d'un autre.
func TestLogout_SansIndiceSur(t *testing.T) {
	e := newEnv(t)
	_, cookies := e.connecter(t, strings.Repeat("o", 4000))
	for nom, c := range map[string]struct {
		session string
		cookies []*http.Cookie
	}{
		"session ouverte avant le correctif": {jetonAlice, nil},
		"session d'un autre compte":          {"JETON-bob@example.org", cookies},
		"session absente":                    {"", cookies},
		"cookie illisible":                   {jetonAlice, []*http.Cookie{{Name: hintCookie + "0", Value: "nimporte"}}},
	} {
		rec, q := e.quitter(c.session, c.cookies, nil)
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "/oidc/session/end?") {
			t.Fatalf("%s : statut %d", nom, rec.Code)
		}
		if q.Has("id_token_hint") {
			t.Fatalf("%s : un id_token est parti", nom)
		}
	}
}

func TestLogout_UnAutreSiteNeDeconnectePersonne(t *testing.T) {
	e := newEnv(t)
	_, cookies := e.connecter(t, "")
	for _, h := range []map[string]string{{"Sec-Fetch-Site": "cross-site"}, {"Sec-Fetch-Site": "same-site"}, {"Origin": "https://pirate.example"}, {"Origin": "null"}} {
		rec, _ := e.quitter(jetonAlice, cookies, h)
		if rec.Code != http.StatusForbidden || len(rec.Result().Cookies()) != 0 {
			t.Fatalf("%v : statut %d, %d cookie(s) touché(s)", h, rec.Code, len(rec.Result().Cookies()))
		}
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, logoutPath, nil))
	if rec.Code == http.StatusSeeOther {
		t.Fatal("un simple lien déconnecte")
	}
}

func TestLogout_HubMuetRamenneALaConnexion(t *testing.T) {
	e := newEnv(t)
	e.hub.srv.Close()
	rec, _ := e.quitter(jetonAlice, nil, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != loginPath || cookieNamed(rec, logoutCookie) == nil {
		t.Fatalf("statut %d vers %s", rec.Code, rec.Header().Get("Location"))
	}
}

// Trop long pour des cookies : rien n'est gardé, pas même un bout.
func TestSetHint_TropLongNeGardeRien(t *testing.T) {
	e := newEnv(t)
	rec := httptest.NewRecorder()
	e.hd.setHint(rec, jetonAlice, strings.Repeat("x", hintPieces*hintPieceMax))
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge >= 0 || c.Value != "" {
			t.Fatalf("morceau gardé : %s", c.Name)
		}
	}
	if u, err := e.hd.P.EndSessionURL(context.Background(), ""); err == nil {
		t.Fatalf("sans adresse de retour, aucune fin de session : %s", u)
	}
}

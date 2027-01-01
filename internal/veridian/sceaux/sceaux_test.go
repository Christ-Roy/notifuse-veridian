package sceaux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/pkg/crypto"
	"github.com/Notifuse/notifuse/pkg/sceau"
)

type amont struct {
	appels int
	corps  string
}

func (a *amont) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.appels++
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		a.corps = string(b)
	}
	w.WriteHeader(http.StatusTeapot)
}

func poser(t *testing.T) {
	sceau.Poser("secret-test")
	t.Cleanup(func() { sceau.Poser("") })
}

func TestTachesSansSignatureRefusees(t *testing.T) {
	poser(t)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/tasks.execute", `{"workspace_id":"w","id":"t"}`},
		{http.MethodPost, "/api/tasks.execute", `{}`},
		{http.MethodGet, "/api/cron", ""},
		{http.MethodGet, "/api/cron.status", ""},
	} {
		a := &amont{}
		w := httptest.NewRecorder()
		Taches(a).ServeHTTP(w, httptest.NewRequest(c.method, c.path, strings.NewReader(c.body)))
		if w.Code != http.StatusUnauthorized || a.appels != 0 || !strings.Contains(w.Body.String(), CodeTache) {
			t.Errorf("%s %s sans signature : code %d, amont appelé %d fois", c.method, c.path, w.Code, a.appels)
		}
	}
}

func TestTacheSigneePasseCorpsIntact(t *testing.T) {
	poser(t)
	body := `{"workspace_id":"w","id":"t"}`
	r := httptest.NewRequest(http.MethodPost, "/api/tasks.execute", strings.NewReader(body))
	r.Header.Set(sceau.EnTeteTache, sceau.SignerTache(http.MethodPost, "/api/tasks.execute", []byte(body), time.Now()))
	a := &amont{}
	w := httptest.NewRecorder()
	Taches(a).ServeHTTP(w, r)
	if a.appels != 1 || a.corps != body {
		t.Fatalf("appel signé : amont appelé %d fois, corps %q", a.appels, a.corps)
	}
	// Rejeu de la même signature sur un autre corps : refusé.
	r2 := httptest.NewRequest(http.MethodPost, "/api/tasks.execute", strings.NewReader(`{"workspace_id":"w","id":"autre"}`))
	r2.Header.Set(sceau.EnTeteTache, r.Header.Get(sceau.EnTeteTache))
	w2 := httptest.NewRecorder()
	Taches(&amont{}).ServeHTTP(w2, r2)
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("signature rejouée sur un autre corps : %d", w2.Code)
	}
}

func TestTachesLaissentLeResteTranquille(t *testing.T) {
	poser(t)
	a := &amont{}
	Taches(a).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/tasks.list", bytes.NewReader(nil)))
	if a.appels != 1 {
		t.Fatal("une autre route ne doit pas être gardée")
	}
}

func jetonR(t *testing.T, mid, wid, dest string) string {
	tok, err := crypto.EncryptTrackingToken(fmt.Sprintf("%s\n%s\n%d\n%s", mid, wid, 1700000000, dest))
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func ancienFixe(ok bool, err error, vu *[]string) Ancien {
	return func(_ context.Context, wid, mid, host string) (bool, error) {
		*vu = append(*vu, wid+"|"+mid+"|"+host)
		return ok, err
	}
}

func TestLiens(t *testing.T) {
	poser(t)
	forge := jetonR(t, "msg1", "ws1", "https://evil.example/")
	vrai := jetonR(t, "msg1", "ws1", "https://client.fr/offre")
	visitSigne := "/visit?mid=msg1&wid=ws1&ts=1700000000&url=" + url.QueryEscape("https://client.fr/") +
		"&s=" + sceau.SignerLien(sceau.CanonVisit("msg1", "ws1", "1700000000", "https://client.fr/"))
	cas := []struct {
		nom       string
		cible     string
		ancien    Ancien
		attendu   int // 0 = passe à l'amont
		interroge bool
	}{
		{"redirection ouverte de l'audit", "/visit?url=" + url.QueryEscape("https://example.org/"), nil, 403, false},
		{"/visit sans sceau, message inconnu", "/visit?mid=x&wid=ws1&url=" + url.QueryEscape("https://example.org/"), nil, 403, false},
		{"/visit scellé", visitSigne, nil, 0, false},
		{"/visit scellé, destination changée", strings.Replace(visitSigne, "client.fr", "evil.example", 1), nil, 403, false},
		{"/r/ forgé avec la clé publique de l'amont", "/r/" + forge, nil, 403, false},
		{"/r/ scellé", "/r/" + vrai + "?s=" + sceau.SignerLien(vrai), nil, 0, false},
		{"/r/ sceau d'un autre jeton", "/r/" + forge + "?s=" + sceau.SignerLien(vrai), nil, 403, false},
		{"/r/ ancien, hôte dans le modèle", "/r/" + vrai, ancienFixe(true, nil, new([]string)), 0, true},
		{"/r/ ancien, hôte hors du modèle", "/r/" + forge, ancienFixe(false, nil, new([]string)), 403, true},
		{"/r/ ancien, base en erreur", "/r/" + vrai, ancienFixe(true, errors.New("panne"), new([]string)), 403, true},
		{"destination javascript:", "/r/" + jetonR(t, "m", "ws1", "javascript:alert(1)"), ancienFixe(true, nil, new([]string)), 403, false},
		{"jeton illisible : l'amont répond 400 lui-même", "/r/abc", nil, 0, false},
		{"autre route", "/api/health", nil, 0, false},
		{"ancien lien vers nous (désinscription)", "/r/" + jetonR(t, "m", "ws1", "https://mail.exemple/notification-center?action=unsubscribe"), ancienFixe(false, nil, new([]string)), 0, false},
		{"ancien lien vers le domaine de l'espace", "/r/" + jetonR(t, "m", "ws1", "https://suivi.client.fr/preferences"), ancienFixe(false, nil, new([]string)), 0, false},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			a := &amont{}
			w := httptest.NewRecorder()
			var vu []string
			anc := c.ancien
			if anc != nil {
				anc = func(ctx context.Context, wid, mid, host string) (bool, error) {
					vu = append(vu, host)
					return c.ancien(ctx, wid, mid, host)
				}
			}
			req := httptest.NewRequest(http.MethodGet, c.cible, nil)
			req.Host = "mail.exemple:443"
			Liens(a, anc, func(context.Context, string) []string { return []string{"mail.exemple", "Suivi.Client.fr"} }, nil).ServeHTTP(w, req)
			if c.attendu == 0 {
				if a.appels != 1 {
					t.Fatalf("devait passer à l'amont : code %d", w.Code)
				}
			} else if w.Code != c.attendu || a.appels != 0 {
				t.Fatalf("code %d (attendu %d), amont appelé %d fois", w.Code, c.attendu, a.appels)
			}
			if c.interroge != (len(vu) > 0) {
				t.Fatalf("tolérance interrogée : %v (attendu %v)", vu, c.interroge)
			}
		})
	}
}

// Le motif d'hôte est borné : ni préfixe ni suffixe d'un autre hôte (vérifié ici en RE2, en PostgreSQL par ancien_pg_test).
func TestMotifHote(t *testing.T) {
	modele := `{"html":"<a href=\"https://www.client.fr/offre?x=1\">x</a> <a href='https://veridian.site'>y</a>"}`
	for host, attendu := range map[string]bool{
		"www.client.fr":          true,
		"veridian.site":          true,
		"client.fr":              false,
		"veridian.s":             false,
		"veridian.site.evil.com": false,
		"evil.example":           false,
	} {
		ok := regexp.MustCompile("(?i)" + MotifHote(host)).MatchString(modele)
		if ok != attendu {
			t.Errorf("%s : %v, attendu %v", host, ok, attendu)
		}
	}
}

// L'en-tête Host vient du client : il ne désigne jamais un de nos hôtes. Un lien forgé qui vise l'hôte de son propre
// en-tête doit être refusé, l'hôte de l'API et les domaines de l'espace étant seuls « chez nous ».
func TestLiensHoteDeLEnteteNeSuffitPas(t *testing.T) {
	poser(t)
	forge := jetonR(t, "msg1", "ws1", "https://evil.example/")
	a := &amont{}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/r/"+forge, nil)
	req.Host = "evil.example"
	propres := func(context.Context, string) []string { return []string{"mail.exemple"} }
	Liens(a, ancienFixe(false, nil, new([]string)), propres, nil).ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || a.appels != 0 {
		t.Fatalf("code %d, amont appelé %d fois : un hôte choisi par l'appelant ne doit pas passer", w.Code, a.appels)
	}
}

// Un espace inconnu n'atteint jamais l'amont : aucune connexion n'est ouverte pour lui.
func TestEspaceInconnuRefuse(t *testing.T) {
	poser(t)
	vrai := jetonR(t, "msg1", "ws-fantome", "https://client.fr/offre")
	visitSigne := "/visit?mid=msg1&wid=ws-fantome&ts=1700000000&url=" + url.QueryEscape("https://client.fr/") +
		"&s=" + sceau.SignerLien(sceau.CanonVisit("msg1", "ws-fantome", "1700000000", "https://client.fr/"))
	cas := []struct {
		nom     string
		cible   string
		existe  bool
		panne   error
		attendu int
	}{
		{"/r/ scellé, espace inconnu", "/r/" + vrai + "?s=" + sceau.SignerLien(vrai), false, nil, 403},
		{"/visit scellé, espace inconnu", visitSigne, false, nil, 403},
		{"/r/ scellé, espace connu", "/r/" + vrai + "?s=" + sceau.SignerLien(vrai), true, nil, 0},
		{"/r/ scellé, base illisible : le vrai lien passe", "/r/" + vrai + "?s=" + sceau.SignerLien(vrai), false, errors.New("base en panne"), 0},
		{"jeton illisible : pas de connexion", "/r/abc", false, nil, 0},
		{"autre route", "/api/health", false, nil, 0},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			a := &amont{}
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, c.cible, nil)
			req.Host = "mail.exemple"
			existe := func(context.Context, string) (bool, error) { return c.existe, c.panne }
			Espace(existe, nil)(a).ServeHTTP(w, req)
			if c.attendu == 0 {
				if a.appels != 1 {
					t.Fatalf("devait passer à l'amont : code %d", w.Code)
				}
			} else if w.Code != c.attendu || a.appels != 0 {
				t.Fatalf("code %d (attendu %d), amont appelé %d fois", w.Code, c.attendu, a.appels)
			}
		})
	}
}

// Un lien déjà envoyé avant les sceaux, vers le domaine de suivi aligné d'une infra, continue de marcher : le domaine
// de suivi est un hôte propre de l'espace, servi sans sceau.
func TestLiensDomaineDeSuiviDUneInfraServiLienAncien(t *testing.T) {
	poser(t)
	ancien := jetonR(t, "msg1", "ws1", "https://track.agences-veridian.fr/desinscription")
	a := &amont{}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/r/"+ancien, nil)
	req.Host = "mail.exemple"
	propres := func(context.Context, string) []string { return []string{"mail.exemple", "track.agences-veridian.fr"} }
	Liens(a, ancienFixe(false, nil, new([]string)), propres, nil).ServeHTTP(w, req)
	if a.appels != 1 {
		t.Fatalf("lien ancien vers le domaine de suivi refusé : code %d", w.Code)
	}
}

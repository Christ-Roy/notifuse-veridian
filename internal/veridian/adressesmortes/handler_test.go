package adressesmortes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/veridian/apinotfound"
	"github.com/Notifuse/notifuse/pkg/logger"
)

func hache(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func depotAdresse(empreintes ...string) string {
	var l []string
	for _, e := range empreintes {
		l = append(l, `{"genre":"adresse","empreinte":"`+e+`","motif":"piege","constate_le":"2026-12-28T10:00:00Z","retiree":false}`)
	}
	return `{"lignes":[` + strings.Join(l, ",") + `]}`
}

const service = "notifuse.notifuse.svc.cluster.local:8081"

func appel(h http.Handler, methode, hote, chemin, jeton, corps string, entetes ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(methode, "http://"+hote+chemin, strings.NewReader(corps))
	if jeton != "" {
		r.Header.Set("Authorization", "Bearer "+jeton)
	}
	for i := 0; i+1 < len(entetes); i += 2 {
		r.Header.Set(entetes[i], entetes[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func monter(s *Store) *http.ServeMux {
	h := &Handler{Store: s, JetonLecture: hache("lecture"), JetonPieges: hache("pieges"), Log: logger.NewLoggerWithLevel("disabled")}
	mux := http.NewServeMux()
	apinotfound.Mount(mux)
	mux.Handle(Route, h)
	return mux
}

// Par l'adresse publique, la route n'existe pas : même corps, même code qu'une route inventée, bon jeton ou pas.
func TestRoute_InvisibleDuPublic(t *testing.T) {
	mux := monter(nil)
	inventee := appel(mux, "GET", "notifuse.app.veridian.site", "/api/veridian/adresses-martes", "", "")
	require.Equal(t, 404, inventee.Code)
	for nom, w := range map[string]*httptest.ResponseRecorder{
		"nom public":                   appel(mux, "GET", "notifuse.app.veridian.site", Route, "lecture", ""),
		"nom du Service forgé":         appel(mux, "GET", service, Route, "lecture", "", "X-Forwarded-For", "203.0.113.9"),
		"frontal sans adresse":         appel(mux, "GET", service, Route, "lecture", "", "X-Forwarded-Host", "x"),
		"adresse IP du pod":            appel(mux, "GET", "10.42.0.7:8081", Route, "lecture", ""),
		"suffixe imité":                appel(mux, "GET", "notifuse.svc.pirate.com", Route, "lecture", ""),
		"autre méthode, du cluster":    appel(mux, "DELETE", service, Route, "lecture", ""),
		"dépôt par l'adresse publique": appel(mux, "POST", "notifuse.app.veridian.site", Route, "pieges", "{}"),
	} {
		assert.Equal(t, 404, w.Code, nom)
		var corps map[string]string
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &corps), nom)
		assert.Equal(t, apinotfound.Code, corps["code"], nom)
		assert.Equal(t, inventee.Header().Get("Content-Type"), w.Header().Get("Content-Type"), nom)
	}
	ferme := &Handler{Log: logger.NewLoggerWithLevel("disabled")}
	assert.Equal(t, 404, appel(ferme, "GET", service, Route, "lecture", "").Code, "aucun jeton configuré : fermé")
}

func TestRoute_Jetons(t *testing.T) {
	mux := monter(nil)
	for nom, w := range map[string]*httptest.ResponseRecorder{
		"sans jeton":                        appel(mux, "GET", service, Route, "", ""),
		"faux jeton":                        appel(mux, "GET", service, Route, "x", ""),
		"l'empreinte n'est pas le jeton":    appel(mux, "GET", service, Route, hache("lecture"), ""),
		"le jeton de lecture ne dépose pas": appel(mux, "POST", service, Route, "lecture", depotAdresse(hache("a"))),
		"le jeton des pièges ne lit pas":    appel(mux, "GET", service, Route, "pieges", ""),
	} {
		assert.Equal(t, 401, w.Code, nom)
	}
	for _, q := range []string{"?depuis=hier", "?limite=0", "?limite=5001", "?curseur=%21", "?curseur=YXx5"} {
		assert.Equal(t, 400, appel(mux, "GET", service, Route+q, "lecture", "").Code, q)
	}
	for _, c := range []string{"", "{}", depotAdresse("jean@x.fr"), depotAdresse(strings.ToUpper(hache("a"))),
		strings.Replace(depotAdresse(hache("a")), "piege", "boite_inexistante", 1),
		strings.Replace(depotAdresse(hache("a")), `"2026-12-28T10:00:00Z"`, `"hier"`, 1),
		`{"lignes":[{"genre":"adresse","empreinte":"` + hache("a") + `","motif":"piege"}]}`,
		`{"lignes":[{"genre":"domaine","motif":"piege","constate_le":"2026-12-28T10:00:00Z"}]}`,
		`{"lignes":[{"genre":"pays","domaine":"x.fr","motif":"piege","constate_le":"2026-12-28T10:00:00Z"}]}`} {
		assert.Equal(t, 400, appel(mux, "POST", service, Route, "pieges", c).Code, c)
	}
}

func TestRoute_Debit(t *testing.T) {
	h := &Handler{JetonLecture: hache("lecture"), Log: logger.NewLoggerWithLevel("disabled")}
	var dernier int
	for i := 0; i <= appelsMinute; i++ {
		dernier = appel(h, "GET", service, Route, "x", "").Code
		if h.minute != time.Now().Truncate(time.Minute) {
			t.Skip("changement de minute pendant l'épreuve")
		}
	}
	assert.Equal(t, 429, dernier)
}

func TestRoute_DepotPuisLecture(t *testing.T) {
	s := baseSysteme(t)
	mux := monter(s)
	w := appel(mux, "POST", service, Route, "pieges", depotAdresse(Empreinte("a@x.fr"), Empreinte("b@x.fr")))
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.JSONEq(t, `{"appliquees":2,"retirees":0,"inchangees":0,"a_relire":[]}`, w.Body.String())
	_, err := s.DB.ExecContext(context.Background(), `UPDATE veridian_adresse_morte SET maj_le = now() - interval '1 minute'`)
	require.NoError(t, err)

	var page struct {
		Adresses []map[string]any
		Curseur  *string
	}
	w = appel(mux, "GET", "notifuse.notifuse.svc", Route+"?limite=1", "lecture", "")
	require.Equal(t, 200, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.Len(t, page.Adresses, 1)
	assert.Len(t, page.Adresses[0], 5, "rien de plus que le contrat : empreinte, motif, constate_le, maj_le, retiree")
	require.NotNil(t, page.Curseur)
	premiere := page.Adresses[0]["empreinte"]
	w = appel(mux, "GET", service, Route+"?limite=5&curseur="+*page.Curseur, "lecture", "")
	page.Curseur = nil
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.Len(t, page.Adresses, 1)
	assert.NotEqual(t, premiere, page.Adresses[0]["empreinte"])
	assert.Nil(t, page.Curseur, "dernière page")
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
}

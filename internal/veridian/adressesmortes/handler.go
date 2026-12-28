package adressesmortes

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/pkg/logger"
)

// Routes. La première n'existe que pour un appelant du cluster ; la seconde est tenue par l'opérateur (HMAC du Hub).
const (
	Route      = "/api/veridian/adresses-mortes"
	RouteAdmin = "/api/veridian/admin/adresses-mortes"
)

const (
	limiteDefaut = 1000
	limiteMax    = 5000
	appelsMinute = 60
)

var empreinteRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Handler : lecture par ODH, dépôt des pièges par ODH. JetonLecture et JetonPieges sont les SHA-256 des deux jetons ; vide = fermé.
type Handler struct {
	Store        *Store
	JetonLecture string
	JetonPieges  string
	Present      Presence // contacts par domaine, tous espaces : garde des dépôts par domaine
	Log          logger.Logger

	mu     sync.Mutex
	minute time.Time
	appels int
}

// interne dit si l'appel vient du cluster par le Service k3s. Un appel public passe toujours par le frontal, qui pose X-Forwarded-* ; et
// son nom d'hôte n'est jamais celui du Service. Les deux signes sont exigés : dans le doute, la route n'existe pas.
func interne(r *http.Request) bool {
	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip", "Forwarded", "Cf-Connecting-Ip"} {
		if len(r.Header.Values(h)) > 0 {
			return false
		}
	}
	hote := r.Host
	if h, _, err := net.SplitHostPort(hote); err == nil {
		hote = h
	}
	hote = strings.ToLower(strings.TrimSuffix(hote, "."))
	return strings.HasSuffix(hote, ".svc") || strings.HasSuffix(hote, ".svc.cluster.local")
}

func ecrire(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func erreur(w http.ResponseWriter, code int, texte string) {
	ecrire(w, code, map[string]string{"error": texte})
}

// inconnue répond mot pour mot comme une route qui n'existe pas (internal/veridian/apinotfound).
func inconnue(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "unknown API route or method: " + r.Method + " " + r.URL.Path, "code": "route_not_found"})
}

func (h *Handler) jeton(r *http.Request, attendu string) bool {
	donne, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !empreinteRe.MatchString(attendu) {
		return false
	}
	s := sha256.Sum256([]byte(strings.TrimSpace(donne)))
	return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(s[:])), []byte(attendu)) == 1
}

func (h *Handler) debit() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m := time.Now().Truncate(time.Minute); !m.Equal(h.minute) {
		h.minute, h.appels = m, 0
	}
	h.appels++
	return h.appels <= appelsMinute
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	attendu := map[string]string{http.MethodGet: h.JetonLecture, http.MethodPost: h.JetonPieges}[r.Method]
	if !interne(r) || attendu == "" {
		inconnue(w, r)
		return
	}
	if !h.debit() {
		w.Header().Set("Retry-After", "60")
		erreur(w, http.StatusTooManyRequests, "60 appels par minute au plus")
		return
	}
	if !h.jeton(r, attendu) {
		erreur(w, http.StatusUnauthorized, "jeton absent ou faux")
		return
	}
	if r.Method == http.MethodPost {
		h.pieges(w, r)
		return
	}
	h.lire(w, r)
}

func (h *Handler) lire(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var depuis, maj time.Time
	var empreinte string
	limite := limiteDefaut
	var err error
	if v := q.Get("depuis"); v != "" {
		if depuis, err = time.Parse(time.RFC3339, v); err != nil {
			erreur(w, http.StatusBadRequest, "depuis : date ISO 8601 attendue")
			return
		}
	}
	if v := q.Get("limite"); v != "" {
		if limite, err = strconv.Atoi(v); err != nil || limite < 1 || limite > limiteMax {
			erreur(w, http.StatusBadRequest, "limite : 1 à 5000")
			return
		}
	}
	if v := q.Get("curseur"); v != "" {
		if maj, empreinte, err = lireCurseur(v); err != nil {
			erreur(w, http.StatusBadRequest, "curseur illisible")
			return
		}
	}
	lignes, err := h.Store.Page(r.Context(), depuis, maj, empreinte, limite)
	if err != nil {
		h.Log.WithField("error", err.Error()).Error("Adresses mortes : lecture impossible")
		erreur(w, http.StatusServiceUnavailable, "liste non lisible")
		return
	}
	var curseur *string
	if len(lignes) == limite {
		d := lignes[len(lignes)-1]
		c := base64.RawURLEncoding.EncodeToString([]byte(d.Maj.Format(time.RFC3339Nano) + "|" + d.Empreinte))
		curseur = &c
	}
	ecrire(w, http.StatusOK, map[string]any{"adresses": lignes, "curseur": curseur})
}

func lireCurseur(v string) (time.Time, string, error) {
	b, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return time.Time{}, "", err
	}
	date, emp, _ := strings.Cut(string(b), "|")
	if !empreinteRe.MatchString(emp) {
		return time.Time{}, "", strconv.ErrSyntax
	}
	t, err := time.Parse(time.RFC3339Nano, date)
	return t, emp, err
}

// pieges : ODH dépose ou lève des pièges, par adresse (empreinte) ou par domaine. Le jeton ne permet aucun autre motif. Une ligne mal
// formée fait refuser le lot entier : rien n'est appliqué à moitié.
func (h *Handler) pieges(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Lignes []Piege `json:"lignes"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		erreur(w, http.StatusBadRequest, "corps attendu : {\"lignes\": [{genre, empreinte ou domaine, motif, constate_le, retiree}]}")
		return
	}
	if n := len(req.Lignes); n == 0 || n > limiteMax {
		erreur(w, http.StatusBadRequest, "1 à 5000 lignes par appel")
		return
	}
	for i, l := range req.Lignes {
		raison := ""
		switch {
		case l.Motif != MotifPiege:
			raison = "motif : piege seulement"
		case l.Constate.IsZero() && !l.Retiree:
			raison = "constate_le : date ISO 8601 attendue"
		case l.Genre == "adresse" && (!empreinteRe.MatchString(l.Empreinte) || l.Domaine != ""):
			raison = "genre adresse : empreinte seule, 64 caractères hexadécimaux minuscules"
		case l.Genre == "domaine" && (l.Domaine == "" || l.Empreinte != ""):
			raison = "genre domaine : domaine seul"
		case l.Genre != "adresse" && l.Genre != "domaine":
			raison = "genre : adresse ou domaine"
		}
		if raison != "" {
			erreur(w, http.StatusBadRequest, "ligne "+strconv.Itoa(i)+" : "+raison)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	dep, err := h.Store.Deposer(ctx, req.Lignes, h.Present)
	if err != nil {
		h.Log.WithField("error", err.Error()).Error("Adresses mortes : dépôt des pièges impossible")
		erreur(w, http.StatusServiceUnavailable, "dépôt non enregistré, rien n'est appliqué")
		return
	}
	h.Log.WithFields(map[string]interface{}{"appliquees": dep.Appliquees, "retirees": dep.Retirees, "a_relire": len(dep.ARelire)}).Info("Adresses mortes : dépôt des pièges")
	ecrire(w, http.StatusOK, dep)
}

// Admin : l'opérateur regarde une adresse, ou la retire à la main. La réponse ne dit pas dans quel espace on l'a apprise : on ne le garde pas.
func (h *Handler) Admin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Adresse string `json:"adresse"`
		Retirer bool   `json:"retirer"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil || !strings.Contains(req.Adresse, "@") {
		erreur(w, http.StatusBadRequest, "corps attendu : {\"adresse\": \"…\", \"retirer\": false}")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	motif, err := h.Store.Morte(ctx, req.Adresse)
	retiree := false
	if err == nil && req.Retirer && motif != "" {
		var l []string
		l, err = h.Store.Retirer(ctx, []string{Empreinte(req.Adresse)}, nil, "main")
		retiree = len(l) == 1
	}
	if err != nil {
		erreur(w, http.StatusServiceUnavailable, "liste non lisible")
		return
	}
	ecrire(w, http.StatusOK, map[string]any{"empreinte": Empreinte(req.Adresse), "dans_la_liste": motif != "" && !retiree, "motif": motif, "retiree": retiree})
}

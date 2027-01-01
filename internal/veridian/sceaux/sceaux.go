// Package sceaux : gardes HTTP des routes que l'amont laissait ouvertes (audit du 21/12/2026, fiche 113).
//
//   - Taches : /api/tasks.execute, /api/cron et /api/cron.status exigent la signature serveur du planificateur
//     (pkg/sceau, en-tête X-Veridian-Tache). L'amont les montait sans garde : n'importe qui lançait une tâche par
//     identifiant ou le cron. Seul appelant légitime : le planificateur de Mail lui-même (mesuré : aucun cron externe).
//   - Liens : /r/<jeton> et /visit redirigent seulement un lien que Mail a scellé. Le jeton /r/ de l'amont est chiffré
//     par une clé écrite dans le code public : il ne prouve rien, et /visit redirigeait vers toute URL.
//     Tolérance des liens déjà envoyés (sans sceau) : le message existe dans l'espace ET l'hôte de destination figure
//     dans le modèle de ce message (« la liste blanche des domaines de la campagne », par message).
package sceaux

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/pkg/crypto"
	"github.com/Notifuse/notifuse/pkg/sceau"
)

// Codes stables des refus.
const (
	CodeTache = "tache_non_signee"
	CodeLien  = "lien_non_signe"
)

// RoutesTaches : route servie -> route signée (le planificateur signe la route logique, pas l'URL d'appel).
var RoutesTaches = map[string]bool{
	"/api/tasks.execute": true,
	"/api/cron":          true,
	"/api/cron.status":   true,
}

// corpsMax : un appel interne porte {workspace_id, id} ; au-delà, refus sans lire plus.
const corpsMax = 1 << 20

// Taches entoure le mux : un appel aux routes du planificateur sans signature valide reçoit 401.
func Taches(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !RoutesTaches[r.URL.Path] {
			next.ServeHTTP(w, r)
			return
		}
		var body []byte
		if r.Body != nil {
			b, err := io.ReadAll(io.LimitReader(r.Body, corpsMax+1))
			_ = r.Body.Close()
			if err != nil || len(b) > corpsMax {
				refuser(w, http.StatusUnauthorized, CodeTache, "internal signature required")
				return
			}
			body = b
		}
		if !sceau.VerifierTache(r.Header.Get(sceau.EnTeteTache), r.Method, r.URL.Path, body, time.Now()) {
			refuser(w, http.StatusUnauthorized, CodeTache, "internal signature required")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		next.ServeHTTP(w, r)
	})
}

// Ancien dit si un lien sans sceau, déjà envoyé, reste servi : le message existe dans l'espace et l'hôte figure
// dans son modèle. Une erreur vaut refus.
type Ancien func(ctx context.Context, workspaceID, messageID, host string) (bool, error)

// Propres rend nos propres hôtes pour un espace (domaine de Mail, domaine personnalisé de l'espace) : un lien de
// désinscription ou de centre de préférences, rendu par Liquid, mène chez nous et n'est écrit dans aucun modèle.
type Propres func(ctx context.Context, workspaceID string) []string

// Journal : trace d'un refus (nil = muet).
type Journal func(msg string, champs map[string]interface{})

// Clic : ce qu'un lien de suivi porte.
type Clic struct {
	Charge      string // ce que le sceau signe
	WorkspaceID string
	MessageID   string
	Destination string
}

// LireClic extrait le clic d'une requête /r/ ou /visit. ok=false : pas un lien de suivi, ou un lien que l'amont refuse
// déjà lui-même (jeton illisible, URL absente) : la garde le laisse passer à l'amont, qui répond 400.
func LireClic(r *http.Request) (Clic, bool) {
	switch {
	case r.URL.Path == "/visit":
		q := r.URL.Query()
		dest := q.Get("url")
		if dest == "" {
			return Clic{}, false
		}
		return Clic{
			Charge:      sceau.CanonVisit(q.Get("mid"), q.Get("wid"), q.Get("ts"), dest),
			WorkspaceID: q.Get("wid"), MessageID: q.Get("mid"), Destination: dest,
		}, true
	case strings.HasPrefix(r.URL.Path, "/r/"):
		tok := strings.TrimPrefix(r.URL.Path, "/r/")
		if tok == "" {
			return Clic{}, false
		}
		dec, err := crypto.DecryptTrackingToken(tok)
		if err != nil {
			return Clic{}, false
		}
		p := strings.SplitN(dec, "\n", 4)
		if len(p) != 4 || p[3] == "" {
			return Clic{}, false
		}
		return Clic{Charge: tok, WorkspaceID: p[1], MessageID: p[0], Destination: p[3]}, true
	}
	return Clic{}, false
}

var idEspace = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

// HoteHTTP rend l'hôte d'une URL absolue http(s), en minuscules, "" sinon.
func HoteHTTP(dest string) string {
	u, err := url.Parse(strings.TrimSpace(dest))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// Liens entoure le mux : une redirection de suivi n'est servie que scellée, ou tolérée comme lien déjà envoyé.
func Liens(next http.Handler, ancien Ancien, propres Propres, journal Journal) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/visit" && !strings.HasPrefix(r.URL.Path, "/r/") {
			next.ServeHTTP(w, r)
			return
		}
		clic, ok := LireClic(r)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		host := HoteHTTP(clic.Destination)
		if host == "" {
			refuserLien(w, journal, clic, "destination non http(s)")
			return
		}
		if sceau.VerifierLien(clic.Charge, r.URL.Query().Get(sceau.ParamLien)) {
			next.ServeHTTP(w, r)
			return
		}
		// Lien sans sceau : seul un lien réellement envoyé par un espace est toléré (l'amont produit toujours mid et wid).
		if clic.MessageID == "" || !idEspace.MatchString(clic.WorkspaceID) || ancien == nil {
			refuserLien(w, journal, clic, "sans sceau ni message")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		// Vers nous-mêmes : l'hôte de l'API ou un domaine de l'espace (fournis par propres, jamais par l'en-tête Host
		// que le client choisit). Aucune redirection ouverte possible.
		if propres != nil && contient(propres(ctx, clic.WorkspaceID), host) {
			next.ServeHTTP(w, r)
			return
		}
		garde, err := ancien(ctx, clic.WorkspaceID, clic.MessageID, host)
		if err != nil || !garde {
			raison := "hôte absent du modèle du message"
			if err != nil {
				raison = "vérification impossible : " + err.Error()
			}
			refuserLien(w, journal, clic, raison)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func contient(hotes []string, host string) bool {
	for _, h := range hotes {
		if h != "" && strings.EqualFold(h, host) {
			return true
		}
	}
	return false
}

func refuserLien(w http.ResponseWriter, journal Journal, c Clic, raison string) {
	if journal != nil {
		journal("lien de suivi refusé", map[string]interface{}{
			"code": CodeLien, "raison": raison, "workspace_id": c.WorkspaceID, "message_id": c.MessageID,
			"host": HoteHTTP(c.Destination),
		})
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	_, _ = io.WriteString(w, "Ce lien n'est pas un lien valide de Veridian Mail. / This link is not a valid Veridian Mail link.\n")
}

func refuser(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg, "code": code})
}

// Espace entoure le mux, en amont de Liens : un lien de suivi dont l'espace n'existe pas (ou dont l'identifiant est
// mal formé) est refusé avant tout accès à une base. Un jeton illisible passe : l'amont répond 400 sans rien ouvrir.
// Lecture en panne = réponse inconnue, pas « espace inconnu » : le lien d'un vrai destinataire passe, la garde Liens juge.
func Espace(existe func(context.Context, string) (bool, error), journal Journal) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/visit" && !strings.HasPrefix(r.URL.Path, "/r/") {
				next.ServeHTTP(w, r)
				return
			}
			clic, ok := LireClic(r)
			if !ok {
				next.ServeHTTP(w, r)
				return
			}
			if !idEspace.MatchString(clic.WorkspaceID) {
				refuserLien(w, journal, clic, "identifiant d'espace mal formé")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			if existe == nil {
				refuserLien(w, journal, clic, "espace inconnu")
				return
			}
			connu, err := existe(ctx, clic.WorkspaceID)
			if err != nil && journal != nil {
				journal("lien de suivi : espace illisible, lien laissé à la garde suivante", map[string]interface{}{
					"workspace_id": clic.WorkspaceID, "error": err.Error(),
				})
			}
			if err == nil && !connu {
				refuserLien(w, journal, clic, "espace inconnu")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

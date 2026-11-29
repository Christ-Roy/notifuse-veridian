// Package hubsignin ferme la connexion locale de Mail (code par mail) à un compte relié au Hub (CONTRAT-HUB §6bis.8.0.1, parente
// 29/11/2026, règle de Robert du 06/11 : les humains entrent par le rebond, le Hub est la seule source).
//
// Pourquoi : le code par mail de l'upstream ouvre une session sans passer par le Hub, donc sans lire la connexion obligatoire d'une
// organisation (§5.19.6). Un compte qui porte un `hub_user_id` n'a plus qu'une porte : le rebond, où le Hub lit cette obligation.
//
// Ce qui est fermé : POST /api/user.signin (demande du code) et POST /api/user.verify (saisie du code) pour une adresse dont le compte
// porte un hub_user_id : 403 {"error":"connexion_par_le_hub"}, AVANT le handler d'origine, donc avant de lire le code et sans envoyer de
// mail. Ce qui reste ouvert : un compte non relié (comptes de service et de test, clients d'avant le Hub dont l'adresse n'est pas encore
// prouvée : leur lien s'écrit au prochain rebond, et la porte se ferme alors d'elle-même), une adresse inconnue (l'upstream répond
// comme avant). Base injoignable : 503, jamais un code envoyé par défaut. Coupe-circuit : VERIDIAN_HUB_ONLY_SIGNIN=off.
package hubsignin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// OffVar : coupe-circuit. « off » rouvre la connexion locale à tous les comptes.
const OffVar = "VERIDIAN_HUB_ONLY_SIGNIN"

// ErrorCode : le code d'erreur du contrat (§6bis.8.0.1), lu par la console et par la batterie du Hub (cas 61).
const ErrorCode = "connexion_par_le_hub"

const maxBody = 64 << 10

// Lookup dit si une adresse appartient à un compte humain relié au Hub.
type Lookup interface {
	Linked(ctx context.Context, email string) (bool, error)
}

// SQLLookup lit la table système `users`.
type SQLLookup struct{ DB *sql.DB }

// Linked : vrai si un compte humain de cette adresse (casse ignorée) porte un hub_user_id. Adresse inconnue : faux.
func (s SQLLookup) Linked(ctx context.Context, email string) (bool, error) {
	var linked bool
	err := s.DB.QueryRowContext(ctx, `SELECT hub_user_id IS NOT NULL FROM users
		WHERE type = 'user' AND lower(email) = lower($1) ORDER BY (hub_user_id IS NOT NULL) DESC LIMIT 1`, strings.TrimSpace(email)).Scan(&linked)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return linked, err
}

// Gated : les routes de la connexion locale fermées à un compte relié.
func Gated(path string) bool {
	return path == "/api/user.signin" || path == "/api/user.verify"
}

func writeJSON(w http.ResponseWriter, status int, body map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// Middleware pose la fermeture devant le handler d'origine. Toute autre route, et toute méthode autre que POST, passe sans lecture.
func Middleware(l Lookup, warn func(msg string, err error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || !Gated(r.URL.Path) || l == nil {
				next.ServeHTTP(w, r)
				return
			}
			raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
			_ = r.Body.Close()
			if err != nil || len(raw) > maxBody {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_body"})
				return
			}
			// Le handler d'origine relit le corps intact.
			r.Body = io.NopCloser(bytes.NewReader(raw))
			var in struct {
				Email string `json:"email"`
			}
			if json.Unmarshal(raw, &in) != nil || strings.TrimSpace(in.Email) == "" {
				next.ServeHTTP(w, r) // l'upstream répond son 400 habituel
				return
			}
			linked, err := l.Linked(r.Context(), in.Email)
			if err != nil {
				if warn != nil {
					warn("hubsignin : compte illisible, connexion locale refusée", err)
				}
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connexion_indisponible",
					"message": "La connexion est momentanément indisponible. Réessayez dans un instant."})
				return
			}
			if linked {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": ErrorCode,
					"message": "Ce compte se connecte par Veridian : utilisez « Continuer avec Veridian »."})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

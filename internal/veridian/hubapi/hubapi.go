// Package hubapi accepte, sur les routes /api/*, un JWT d'app du Hub (ES256, contrat docs/CONTRAT-CLI.md, aud = notifuse)
// comme identité d'une PERSONNE : l'utilisateur est retrouvé par hub_user_id (sub), ses droits sont ceux de l'upstream
// (session courte, même calcul que AuthenticateUserForWorkspace). Les routes d'administration plateforme ne s'ouvrent
// qu'à une personne portant veridian_role = admin_plateforme.
//
// Règles dures : un jeton non ES256 n'est jamais une identité du Hub (HS256 et alg none tombent sur l'authentification
// de l'application, qui les refuse) ; un JWT ES256 invalide est refusé sans repli ; la super-clé HMAC reste le seul accès
// des machines, jamais remplacée par ce chemin.
package hubapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mcp"
)

// sessionTTL : durée de la session ouverte pour une requête (fermée dès la fin de la requête).
const sessionTTL = 2 * time.Minute

// appKey : la clé de cette app dans le registre du Hub (contrat §2). Portées : apps:lecture:notifuse, apps:ecriture:notifuse.
const appKey = "notifuse"

// ErrUnknownUser : hub_user_id inconnu ou supprimé ici. Jamais de création sur ce chemin.
var ErrUnknownUser = errors.New("hubapi: utilisateur inconnu")

// Users retrouve l'id local d'une personne à partir de son hub_user_id.
type Users interface {
	UserIDByHubID(ctx context.Context, hubUserID string) (string, error)
}

// Sessions ouvre et ferme la session courte d'une requête (la vérification de session de l'upstream la lit).
type Sessions interface {
	Open(ctx context.Context, id, userID string, expires time.Time) error
	Close(ctx context.Context, id string) error
}

// Verifier vérifie un JWT d'app du Hub (mcp.Verifier.VerifyApp).
type Verifier interface {
	VerifyApp(ctx context.Context, token string) (*mcp.Claims, error)
}

// Gate porte les règles d'accès Hub pour cette application.
type Gate struct {
	Verifier Verifier
	Users    Users
	Sessions Sessions
	// Admins : hub_user_id des administrateurs plateforme, repli de la voie par claim. LISTE LOCALE, à retirer quand le Hub
	// aura montré le claim veridian_role dans un JWT réel (VER-282 et VER-283 : deux JWT décodés, un admin, un ordinaire).
	Admins map[string]bool
	// HMAC : garde HMAC existant (signature du Hub), repli des routes admin quand le jeton n'est pas un ES256.
	HMAC func(http.Handler) http.Handler
}

// isPlatformAdmin : administrateur plateforme par le claim du Hub (voie 1) OU par hub_user_id dans la liste locale
// (voie 2, repli). Un compte ordinaire, sans claim et hors liste, n'est jamais admin.
func (g *Gate) isPlatformAdmin(c *mcp.Claims) bool {
	return c.VeridianRole == "admin_plateforme" || g.Admins[strings.ToLower(c.Subject)]
}

// bearerES256 rend le jeton porté par un en-tête Bearer s'il s'agit d'un JWT ES256. Tout autre en-tête ou alg n'est
// pas du ressort de ce garde : il revient à l'authentification existante.
func bearerES256(r *http.Request) (string, bool) {
	parts := strings.Split(r.Header.Get("Authorization"), " ")
	if len(parts) != 2 || parts[0] != "Bearer" {
		return "", false
	}
	tok, _, err := jwt.NewParser().ParseUnverified(parts[1], jwt.MapClaims{})
	if err != nil {
		return "", false
	}
	alg, _ := tok.Header["alg"].(string)
	return parts[1], alg == "ES256"
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// scopeFor : la portée exigée par la méthode (contrat §5) : une écriture exige apps:ecriture, une lecture apps:lecture.
func scopeFor(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return "apps:lecture:" + appKey
	}
	return "apps:ecriture:" + appKey
}

// check applique le contrat dans son ordre (§1, §4, §5) : signature, iss, aud, exp (VerifyApp), puis sujet, puis portée.
// Rend les claims d'une personne, ou un statut HTTP et un message de refus.
func (g *Gate) check(ctx context.Context, tok, method string) (*mcp.Claims, int, string) {
	claims, err := g.Verifier.VerifyApp(ctx, tok)
	if err != nil {
		return nil, http.StatusUnauthorized, "jeton du Hub refusé"
	}
	switch claims.VeridianSujet {
	case "personne":
		if !claims.EmailVerified {
			return nil, http.StatusUnauthorized, "adresse non prouvée"
		}
	case "service":
		// Les comptes de service ne sont pas encore servis par Mail (fiche 109) : refus net, jamais de repli.
		return nil, http.StatusForbidden, "compte de service non servi par cette application"
	default:
		return nil, http.StatusUnauthorized, "sujet du jeton inconnu"
	}
	need := scopeFor(method)
	for _, s := range strings.Fields(claims.Scope) {
		if s == need {
			return claims, 0, ""
		}
	}
	return nil, http.StatusForbidden, "portée insuffisante : " + need + " requise"
}

// RequireAuth : pour les routes applicatives. Un ES256 est un JWT d'app du Hub (refusé sans repli s'il est invalide) ;
// tout le reste va à l'authentification de l'application, inchangée.
func (g *Gate) RequireAuth(upstream func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		up := upstream(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tok, hub := bearerES256(r)
			if !hub {
				up.ServeHTTP(w, r)
				return
			}
			claims, status, msg := g.check(r.Context(), tok, r.Method)
			if claims == nil {
				writeError(w, status, msg)
				return
			}
			userID, err := g.Users.UserIDByHubID(r.Context(), claims.Subject)
			if errors.Is(err, ErrUnknownUser) {
				writeError(w, http.StatusUnauthorized, "hub_user_unknown")
				return
			}
			if err != nil {
				writeError(w, http.StatusInternalServerError, "identité Hub indisponible")
				return
			}
			sessionID := uuid.NewString()
			if err := g.Sessions.Open(r.Context(), sessionID, userID, time.Now().Add(sessionTTL)); err != nil {
				writeError(w, http.StatusInternalServerError, "session indisponible")
				return
			}
			defer func() {
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
				defer cancel()
				_ = g.Sessions.Close(cleanup, sessionID)
			}()
			ctx := context.WithValue(r.Context(), domain.UserIDKey, userID)
			ctx = context.WithValue(ctx, domain.UserTypeKey, string(domain.UserTypeUser))
			ctx = context.WithValue(ctx, domain.SessionIDKey, sessionID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// AdminOrHMAC : pour les routes d'administration plateforme. Un JWT d'app n'ouvre la route qu'à une personne portant
// veridian_role = admin_plateforme ; sans ES256, le garde HMAC existant décide seul (la super-clé reste un accès de
// machine, jamais remplacée).
func (g *Gate) AdminOrHMAC() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		hmacNext := g.HMAC(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tok, hub := bearerES256(r)
			if !hub {
				hmacNext.ServeHTTP(w, r)
				return
			}
			claims, status, msg := g.check(r.Context(), tok, r.Method)
			if claims == nil {
				writeError(w, status, msg)
				return
			}
			if !g.isPlatformAdmin(claims) {
				writeError(w, http.StatusForbidden, "administrateur plateforme requis")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// SQLUsers : personnes de la base système. Même critère que le serveur MCP (utilisateur actif, porteur du hub_user_id).
type SQLUsers struct{ DB *sql.DB }

// UserIDByHubID rend l'id local de l'utilisateur actif porteur de ce hub_user_id.
func (s SQLUsers) UserIDByHubID(ctx context.Context, hubUserID string) (string, error) {
	var id string
	err := s.DB.QueryRowContext(ctx,
		`SELECT id FROM users WHERE hub_user_id = $1 AND type = 'user' AND hub_deleted_at IS NULL`, hubUserID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnknownUser
	}
	return id, err
}

// SQLSessions : sessions de la base système (table lue par la vérification de session de l'upstream).
type SQLSessions struct{ DB *sql.DB }

// Open crée la session courte d'une requête.
func (s SQLSessions) Open(ctx context.Context, id, userID string, expires time.Time) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO user_sessions (id, user_id, expires_at, created_at) VALUES ($1, $2, $3, NOW())`, id, userID, expires)
	return err
}

// Close supprime la session à la fin de la requête.
func (s SQLSessions) Close(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM user_sessions WHERE id = $1`, id)
	return err
}

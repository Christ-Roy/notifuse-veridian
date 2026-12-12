package http

// === Veridian patch ===
// VeridianAutoLoginHandler — endpoint GET /veridian/auto-login?token=<HMAC>
// qui transforme un token HMAC signé par le Hub en session Notifuse + JWT,
// puis renvoie une page HTML inline qui stocke l'auth_token dans localStorage
// (Notifuse frontend natif lit l'auth depuis localStorage, pas un cookie)
// et redirect vers /console/{workspace_id}.
//
// Le flow :
//   1. Hub appelle Provision (HMAC) → reçoit `auto_login_url` self-contained
//   2. Hub redirect le user sur cette URL
//   3. Cet endpoint vérifie le token HMAC, crée une session JWT
//   4. Page HTML stocke le token + redirect — user est immédiatement loggé
//
// Sécurité :
//   - Token HMAC signé avec HUB_API_SECRET (même secret que /api/tenants/*)
//   - TTL court (60s) → minimal window pour replay si l'URL fuit
//   - Une fois consommé, redirect 302 — l'URL avec token n'apparaît pas dans
//     l'historique navigateur du user (replace cote frontend)
//
// Le seul endpoint Veridian non-protégé par middleware HMAC standard car le
// token EST l'auth (signature dans l'URL, pas dans les headers).

import (
	"context"
	"html/template"
	"net/http"
	"net/url"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// === Veridian patch ===
// Logique HMAC token (BuildAutoLoginURL, VerifyAutoLoginToken,
// AutoLoginPayload, AutoLoginTokenTTL) extraite dans
// internal/domain/veridian_token.go pour partage avec le service. Voir la
// section "extraction" dans le commit f43ce239..718c976d.

// Re-exports pour minimiser le delta avec le code existant qui peut encore
// references domain.AutoLoginTokenTTL etc.
const AutoLoginTokenTTL = domain.AutoLoginTokenTTL

// AutoLoginPayload est un alias de type vers domain.AutoLoginPayload pour
// preserver les references existantes au sein du package http (handlers,
// tests). Toute nouvelle utilisation devrait directement importer le type
// domain.AutoLoginPayload.
type AutoLoginPayload = domain.AutoLoginPayload

// BuildAutoLoginURL est l'API publique exportee historiquement par ce
// package. Delegue au domain. Conserve pour compat avec d'autres callers
// qui pourraient l'avoir importe (ex: tests).
func BuildAutoLoginURL(apiEndpoint, hubSecret, workspaceID, email string) (string, time.Time, error) {
	return domain.BuildAutoLoginURL(apiEndpoint, hubSecret, workspaceID, email)
}

// VerifyAutoLoginToken est l'API publique historiquement exportee par
// ce package. Delegue au domain.
func VerifyAutoLoginToken(token, hubSecret string) (*AutoLoginPayload, error) {
	return domain.VerifyAutoLoginToken(token, hubSecret)
}

// autoLoginSessionBornee : session d'emprunt bornée (service.UserService.CreateAutoLoginSessionUntil).
type autoLoginSessionBornee interface {
	CreateAutoLoginSessionUntil(ctx context.Context, email string, until time.Time) (*domain.AuthResponse, error)
}

// VeridianAutoLoginHandler regroupe les helpers + handler GET /veridian/auto-login.
type VeridianAutoLoginHandler struct {
	userService domain.UserServiceInterface
	hubSecret   string
	apiEndpoint string
	logger      logger.Logger
	// tokenConsumer marque un lien comme utilise. Absent, le handler refuse
	// (fail closed) : sans lui un lien fuite ouvrirait autant de sessions qu'on veut.
	tokenConsumer func(ctx context.Context, key string, expiresAt time.Time) (bool, error)
}

// SetTokenConsumer branche le stockage d'usage unique des liens.
func (h *VeridianAutoLoginHandler) SetTokenConsumer(fn func(ctx context.Context, key string, expiresAt time.Time) (bool, error)) {
	h.tokenConsumer = fn
}

// NewVeridianAutoLoginHandler construit un handler. hubSecret = HUB_API_SECRET.
func NewVeridianAutoLoginHandler(
	userService domain.UserServiceInterface,
	hubSecret, apiEndpoint string,
	log logger.Logger,
) *VeridianAutoLoginHandler {
	return &VeridianAutoLoginHandler{
		userService: userService,
		hubSecret:   hubSecret,
		apiEndpoint: apiEndpoint,
		logger:      log,
	}
}

// RegisterRoutes attache le handler au mux racine.
func (h *VeridianAutoLoginHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /veridian/auto-login", h.handleAutoLogin)
}

// autoLoginPageTemplate est la page HTML inline qui stocke le JWT dans
// localStorage et redirect immediatement vers /console.
//
// On utilise location.replace au lieu de location.href pour pas laisser
// le token dans l'historique navigateur (clic Back).
var autoLoginPageTemplate = template.Must(template.New("autologin").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Signing you in…</title>
  <meta name="robots" content="noindex,nofollow">
  <meta http-equiv="X-Frame-Options" content="DENY">
  <style>
    body { font-family: -apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;
           display:flex; align-items:center; justify-content:center; min-height:100vh;
           margin:0; background:#0f172a; color:#cbd5e1; }
    .box { text-align:center; padding:24px 32px; border-radius:8px; background:#1e293b; }
    .spinner { display:inline-block; width:28px; height:28px; border:3px solid #334155;
               border-top-color:#3b82f6; border-radius:50%; animation:spin 0.8s linear infinite; }
    @keyframes spin { to { transform: rotate(360deg); } }
    p { margin:16px 0 0; font-size:14px; }
    noscript { color:#fbbf24; }
  </style>
</head>
<body>
  <div class="box">
    <div class="spinner"></div>
    <p>Signing you in…</p>
    <noscript>JavaScript required for sign-in.</noscript>
  </div>
  <script nonce="{{ .Nonce }}">
    (function() {
      try {
        localStorage.setItem('auth_token', {{ .Token }});
      } catch (e) {
        document.querySelector('.box p').textContent = 'localStorage unavailable. Cannot sign in.';
        return;
      }
      // Connexion réussie : lève les repères de rebond (déconnexion explicite, essai automatique).
      document.cookie = 'veridian-logout=; Max-Age=0; path=/; SameSite=Lax';
      document.cookie = 'veridian-auto-bounce=; Max-Age=0; path=/; SameSite=Lax';
      window.location.replace({{ .RedirectURL }});
    })();
  </script>
</body>
</html>`))

// handleAutoLogin est le endpoint GET /veridian/auto-login?token=...
func (h *VeridianAutoLoginHandler) handleAutoLogin(w http.ResponseWriter, r *http.Request) {
	// Le motif "GET" du mux couvre aussi HEAD : une sonde ne doit ni brûler le
	// lien ni ouvrir de session.
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		h.respondError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token := r.URL.Query().Get("token")
	if token == "" {
		h.respondError(w, "Missing token", http.StatusBadRequest)
		return
	}
	if h.hubSecret == "" {
		h.logger.Error("VeridianAutoLogin: HUB_API_SECRET not configured")
		h.respondError(w, "Service misconfigured", http.StatusServiceUnavailable)
		return
	}

	payload, err := VerifyAutoLoginToken(token, h.hubSecret)
	if err != nil {
		h.logger.WithFields(map[string]interface{}{
			"error": err.Error(),
		}).Warn("VeridianAutoLogin: invalid token")
		h.respondError(w, "Invalid or expired sign-in link", http.StatusUnauthorized)
		return
	}

	// Usage unique, consommé AVANT de créer la session. Si la session échoue
	// ensuite, le Hub émet un nouveau lien au clic suivant.
	if h.tokenConsumer == nil {
		h.logger.Error("VeridianAutoLogin: token consumer not configured")
		h.respondError(w, "Service misconfigured", http.StatusServiceUnavailable)
		return
	}
	first, err := h.tokenConsumer(r.Context(), domain.AutoLoginTokenKey(token), time.UnixMilli(payload.ExpiresAt))
	if err != nil {
		h.logger.WithField("error", err.Error()).Error("VeridianAutoLogin: failed to consume token")
		h.respondError(w, "Sign-in temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	if !first {
		h.logger.WithField("workspace_id", payload.WorkspaceID).Warn("VeridianAutoLogin: replayed token refused")
		h.respondError(w, "This sign-in link has already been used", http.StatusUnauthorized)
		return
	}

	// Crée la session + JWT pour le user (doit déjà exister, créé au Provision). Lien d'emprunt (§6bis.8.3) : session
	// bornée à la fin signée dans le lien ; un service qui ne sait pas borner refuse (fail closed).
	var authResp *domain.AuthResponse
	if payload.SessionUntil > 0 {
		borne, ok := h.userService.(autoLoginSessionBornee)
		if !ok {
			h.logger.Error("VeridianAutoLogin: emprunt refusé, session non bornable")
			h.respondError(w, "Sign-in failed", http.StatusServiceUnavailable)
			return
		}
		authResp, err = borne.CreateAutoLoginSessionUntil(r.Context(), payload.Email, time.UnixMilli(payload.SessionUntil))
		if err == nil {
			h.logger.WithFields(map[string]interface{}{
				"evenement":    "sso.emprunt.entree",
				"emprunt_id":   payload.EmpruntID,
				"par":          payload.EmpruntPar,
				"workspace_id": payload.WorkspaceID,
				"user_id":      authResp.User.ID,
				"expire_le":    authResp.ExpiresAt.UTC().Format(time.RFC3339),
			}).Info("emprunt : administrateur entré chez le client")
		}
	} else {
		authResp, err = h.userService.CreateAutoLoginSession(r.Context(), payload.Email)
	}
	if err != nil {
		h.logger.WithFields(map[string]interface{}{
			"email":        payload.Email,
			"workspace_id": payload.WorkspaceID,
			"error":        err.Error(),
		}).Error("VeridianAutoLogin: failed to create session")
		h.respondError(w, "Sign-in failed: user not found", http.StatusUnauthorized)
		return
	}

	// Page HTML qui stocke le token et redirect, directement dans le workspace
	// du lien : /console seul afficherait l'écran « Select workspace ».
	redirectURL := "/console/workspace/" + url.PathEscape(payload.WorkspaceID)
	// Page demandée avant le rebond (CONTRAT-HUB 6bis.8.0) : chemin de la console seulement, jamais une
	// autre origine (le paramètre n'est pas signé, on le revalide ici).
	if nextPath := domain.ConsoleNextPath("", r.URL.Query().Get("next")); nextPath != "" {
		redirectURL = nextPath
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	// CSP propre à la page (VER-265) : son seul script, inline, autorisé par un nonce neuf. Rien d'autre ne charge.
	nonce := middleware.VeridianCSPNonce()
	middleware.VeridianSetPageCSP(w, "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'unsafe-inline'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusOK)

	if err := autoLoginPageTemplate.Execute(w, map[string]interface{}{
		"Token":       authResp.Token,
		"RedirectURL": redirectURL,
		"Nonce":       nonce,
	}); err != nil {
		h.logger.WithField("error", err.Error()).Error("VeridianAutoLogin: template execute failed")
	}
}

func (h *VeridianAutoLoginHandler) respondError(w http.ResponseWriter, msg string, status int) {
	// On retourne du HTML plutot que JSON car cet endpoint est consommé par
	// un navigateur (redirect target). Page minimale lisible humaine.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	body := `<!DOCTYPE html><html><head><meta charset="utf-8"><title>Sign-in error</title>
<style>body{font-family:sans-serif;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0;background:#1e293b;color:#fbbf24;}
.box{text-align:center;padding:24px 32px;background:#0f172a;border-radius:8px;}
a{color:#3b82f6;}</style></head><body><div class="box"><h2>Sign-in error</h2><p>` +
		template.HTMLEscapeString(msg) +
		`</p><p><a href="/console/signin">Try again</a></p></div></body></html>`
	_, _ = w.Write([]byte(body))
}

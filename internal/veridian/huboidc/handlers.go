package huboidc

import (
	"context"
	"crypto/hmac"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
)

const (
	stateCookie      = "veridian_oidc_state"
	stateCookiePath  = "/veridian/oidc"
	autoBounceCookie = "veridian-auto-bounce" // repère du console : un seul essai silencieux, levé à la connexion
	logoutCookie     = "veridian-logout"      // repère du console : déconnexion explicite, plus de rebond
	autoBounceTTL    = 300
	loginPath        = "/console/signin"
	defaultNextPath  = "/console?rebond=1" // espace du dernier accès, ou le choix (fiche 80)
)

// ErrNoAccount : aucun compte Mail ne peut être relié à cette personne. Jamais une création (fiche 80, 89).
var ErrNoAccount = errors.New("huboidc: aucun compte Mail relié")

// Account : un compte local, vu par son identifiant Hub ou par son adresse.
type Account struct {
	UserID    string
	Email     string
	HubUserID string
	Closed    bool // hub_deleted_at posé : compte supprimé au Hub
}

// Accounts : accès aux comptes locaux (base système). Implémenté par SQLAccounts.
type Accounts interface {
	ByHubUserID(ctx context.Context, hubUserID string) (Account, error)
	ByEmail(ctx context.Context, email string) (Account, error)
	// Link écrit hub_user_id sur un compte non relié seulement. Appelé uniquement avec une adresse que le Hub atteste.
	Link(ctx context.Context, userID, hubUserID string) error
	RevokeSessions(ctx context.Context, userID string) error
	// Workspaces : les espaces actifs de ces comptes.
	Workspaces(ctx context.Context, userIDs []string) ([]string, error)
}

// Handlers : les quatre routes de Mail côté OIDC.
type Handlers struct {
	P        *Provider
	Accounts Accounts
	// Mint ouvre la session Notifuse habituelle pour cette adresse et rend son jeton (même chemin que le rebond).
	Mint func(ctx context.Context, email string) (string, error)
	// Attester garde l'adresse que le Hub vient de prouver pour ce compte (fiche 139). nil : rien n'est gardé.
	Attester func(ctx context.Context, userID, email string)
	// Secure : cookies Secure (https seulement).
	Secure bool
	Log    logger.Logger
}

// Mount pose les routes sur le mux racine.
func (h *Handlers) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /veridian/oidc/start", h.Start)
	mux.HandleFunc("GET /veridian/oidc/callback", h.Callback)
	mux.HandleFunc("POST /veridian/oidc/backchannel-logout", h.Backchannel)
	mux.HandleFunc("POST "+logoutPath, h.Logout)
}

func (h *Handlers) stateCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     stateCookie,
		Value:    value,
		Path:     stateCookiePath,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.Secure,
		SameSite: http.SameSiteLaxMode,
	}
}

// Start : GET /veridian/oidc/start?next=<chemin>&prompt=none|absent. Pose le cookie d'état, envoie au Hub.
func (h *Handlers) Start(w http.ResponseWriter, r *http.Request) {
	prompt := r.URL.Query().Get("prompt")
	if prompt != "" && prompt != "none" {
		writePage(w, http.StatusBadRequest, "Demande de connexion invalide.")
		return
	}
	next := domain.ConsoleNextPath("", r.URL.Query().Get("next"))
	st, err := h.P.NewFlow(next, prompt)
	if err != nil {
		writePage(w, http.StatusInternalServerError, "La connexion n'a pas pu démarrer. Réessayez.")
		return
	}
	if hint := strings.TrimSpace(r.URL.Query().Get("login_hint")); hint != "" && len(hint) <= 254 && strings.Contains(hint, "@") {
		st.LoginHint = hint
	}
	sealed, err := h.P.SealState(st)
	if err != nil {
		writePage(w, http.StatusInternalServerError, "La connexion n'a pas pu démarrer. Réessayez.")
		return
	}
	target, err := h.P.AuthorizeURL(r.Context(), st)
	if err != nil {
		h.warn("huboidc: Hub injoignable au départ", err)
		writePage(w, http.StatusServiceUnavailable, "Le compte Veridian est momentanément injoignable. Réessayez dans un instant.")
		return
	}
	http.SetCookie(w, h.stateCookie(sealed, int(stateTTL.Seconds())))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target, http.StatusFound)
}

// Callback : GET /veridian/oidc/callback. Retour du Hub : état, code, jeton, session.
func (h *Handlers) Callback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// Le cookie d'état ne sert qu'une fois, quelle que soit l'issue.
	http.SetCookie(w, h.stateCookie("", -1))
	c, err := r.Cookie(stateCookie)
	if err != nil {
		writePage(w, http.StatusBadRequest, "La connexion a expiré. Recommencez depuis Mail.")
		return
	}
	st, err := h.P.OpenState(c.Value)
	if err != nil {
		writePage(w, http.StatusBadRequest, "La connexion a expiré. Recommencez depuis Mail.")
		return
	}
	q := r.URL.Query()
	if !hmac.Equal([]byte(q.Get("state")), []byte(st.State)) {
		writePage(w, http.StatusBadRequest, "La connexion a expiré. Recommencez depuis Mail.")
		return
	}
	if q.Get("error") != "" {
		if st.Prompt == "none" {
			// Pas de session Hub ouverte : on montre la page de connexion, sans reboucler (un seul essai silencieux).
			setBounceMark(w)
			http.Redirect(w, r, loginPath, http.StatusFound)
			return
		}
		writePage(w, http.StatusForbidden, "La connexion Veridian a été refusée.")
		return
	}
	code := q.Get("code")
	if code == "" {
		writePage(w, http.StatusBadRequest, "La connexion Veridian n'a pas abouti.")
		return
	}
	idToken, err := h.P.Exchange(ctx, code, st.Verifier)
	if err != nil {
		writePage(w, http.StatusUnauthorized, "La connexion Veridian n'a pas abouti.")
		h.logFailed(ctx, "", &Refusal{Reason: ReasonTechnicalErr}, fmt.Errorf("échange du code refusé : %w", err))
		return
	}
	claims, err := h.P.VerifyIDToken(ctx, idToken, st.Nonce)
	if err != nil {
		writePage(w, http.StatusUnauthorized, "La connexion Veridian n'a pas abouti.")
		h.logFailed(ctx, "", &Refusal{Reason: ReasonTechnicalErr}, fmt.Errorf("jeton d'identité refusé : %w", err))
		return
	}
	acc, err := h.resolve(ctx, claims)
	if err != nil {
		h.failed(w, r, claims.Subject, err)
		return
	}
	token, err := h.Mint(ctx, acc.Email)
	if err != nil {
		h.failed(w, r, claims.Subject, fmt.Errorf("ouverture de session : %w", err))
		return
	}
	if claims.EmailVerified && h.Attester != nil {
		h.Attester(ctx, acc.UserID, claims.Email)
	}
	next := st.Next
	if next == "" {
		next = defaultNextPath
	}
	h.setHint(w, token, idToken)
	writeSession(w, token, next)
}

// linked : le compte déjà relié à cette personne. ErrNoAccount : aucun.
func (h *Handlers) linked(ctx context.Context, hubUserID string) (Account, error) {
	acc, err := h.Accounts.ByHubUserID(ctx, hubUserID)
	if err == nil && acc.Closed {
		return Account{}, &Refusal{Reason: ReasonDeleted, UserIDs: []string{acc.UserID}}
	}
	return acc, err
}

// resolve : le compte est trouvé par hub_user_id (sub). Sans lui, une adresse PROUVÉE par le Hub peut relier un compte
// local non relié (même adresse, pas de lien ailleurs). Jamais de création.
func (h *Handlers) resolve(ctx context.Context, c *IDClaims) (Account, error) {
	acc, err := h.linked(ctx, c.Subject)
	if !errors.Is(err, ErrNoAccount) {
		return acc, err
	}
	if !c.EmailVerified || c.Email == "" {
		return Account{}, &Refusal{Reason: ReasonUnproven}
	}
	local, err := h.Accounts.ByEmail(ctx, c.Email)
	switch {
	case errors.Is(err, ErrNoAccount):
		return Account{}, &Refusal{Reason: ReasonNoAccount}
	case err != nil:
		return Account{}, err
	case local.Closed:
		return Account{}, &Refusal{Reason: ReasonDeleted, UserIDs: []string{local.UserID}}
	case strings.EqualFold(local.HubUserID, c.Subject): // un autre onglet vient de poser NOTRE lien, entre les deux lectures : la personne entre
		return local, nil
	case local.HubUserID != "": // relié à une autre personne du Hub : un lien ne se remplace jamais
		return Account{}, &Refusal{Reason: ReasonOtherPerson, UserIDs: []string{local.UserID}}
	}
	if err := h.Accounts.Link(ctx, local.UserID, c.Subject); err != nil {
		// Une autre connexion vient de poser un lien. Le nôtre : la personne entre. Celui d'une autre : refus.
		if acc, again := h.linked(ctx, c.Subject); again == nil {
			return acc, nil
		}
		if errors.Is(err, ErrNoAccount) {
			return Account{}, &Refusal{Reason: ReasonOtherPerson, UserIDs: []string{local.UserID}}
		}
		return Account{}, err
	}
	local.HubUserID = c.Subject
	h.info("huboidc: compte non relié relié par adresse prouvée par le Hub")
	return local, nil
}

// Backchannel : POST /veridian/oidc/backchannel-logout (logout token). Coupe les sessions de la personne.
func (h *Handlers) Backchannel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	raw := r.PostFormValue("logout_token")
	if raw == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	claims, err := h.P.VerifyLogoutToken(r.Context(), raw)
	if err != nil {
		h.warn("huboidc: logout token refusé", err)
		writeJSONError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	acc, err := h.Accounts.ByHubUserID(r.Context(), claims.Subject)
	if errors.Is(err, ErrNoAccount) {
		w.WriteHeader(http.StatusOK) // rien à couper : compte inconnu ici
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "server_error")
		return
	}
	if err := h.Accounts.RevokeSessions(r.Context(), acc.UserID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "server_error")
		return
	}
	h.info("huboidc: déconnexion back-channel appliquée")
	w.WriteHeader(http.StatusOK)
}

func writeJSONError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":"` + code + `"}`))
}

func setBounceMark(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: autoBounceCookie, Value: "1", Path: "/", MaxAge: autoBounceTTL, SameSite: http.SameSiteLaxMode})
}

func (h *Handlers) info(msg string) {
	if h.Log != nil {
		h.Log.Info(msg)
	}
}

func (h *Handlers) warn(msg string, err error) {
	if h.Log != nil {
		h.Log.WithField("error", err.Error()).Warn(msg)
	}
}

var sessionPageTemplate = template.Must(template.New("session").Parse(`<!DOCTYPE html>
<html lang="fr">
<head>
  <meta charset="utf-8">
  <title>Connexion</title>
  <meta name="robots" content="noindex,nofollow">
  <style>body{font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0;background:#0f172a;color:#cbd5e1}</style>
</head>
<body>
  <p>Connexion en cours…</p>
  <script nonce="{{ .Nonce }}">
    (function() {
      try {
        localStorage.setItem('auth_token', {{ .Token }});
      } catch (e) {
        document.body.textContent = 'Le navigateur bloque le stockage local. Connexion impossible.';
        return;
      }
      window.location.replace({{ .RedirectURL }});
    })();
  </script>
</body>
</html>`))

var errorPageTemplate = template.Must(template.New("error").Parse(`<!DOCTYPE html>
<html lang="fr">
<head>
  <meta charset="utf-8">
  <title>Connexion</title>
  <meta name="robots" content="noindex,nofollow">
  <style>body{font-family:sans-serif;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0;background:#1e293b;color:#fbbf24}.box{text-align:center;padding:24px 32px;background:#0f172a;border-radius:8px;max-width:420px}a{color:#3b82f6}</style>
</head>
<body><div class="box"><p>{{ .Message }}</p>{{ if .Link }}<p><a href="{{ .Link }}">Ouvrir mon tableau de bord Veridian</a></p>{{ end }}<p><a href="/console/signin">Retour à la connexion</a></p></div></body>
</html>`))

// writeSession rend la page qui pose le jeton (comme /veridian/auto-login) puis redirige. Les repères du console tombent.
func writeSession(w http.ResponseWriter, token, next string) {
	http.SetCookie(w, &http.Cookie{Name: logoutCookie, Value: "", Path: "/", MaxAge: -1, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: autoBounceCookie, Value: "", Path: "/", MaxAge: -1, SameSite: http.SameSiteLaxMode})
	nonce := middleware.VeridianCSPNonce()
	middleware.VeridianSetPageCSP(w, "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.WriteHeader(http.StatusOK)
	_ = sessionPageTemplate.Execute(w, map[string]interface{}{"Token": token, "RedirectURL": next, "Nonce": nonce})
}

func writePage(w http.ResponseWriter, status int, message string) {
	writePageWithLink(w, status, message, "")
}

// writePageWithLink : link mène au tableau de bord du Hub, vide s'il n'y a rien à y faire.
func writePageWithLink(w http.ResponseWriter, status int, message, link string) {
	middleware.VeridianSetPageCSP(w, "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.WriteHeader(status)
	_ = errorPageTemplate.Execute(w, map[string]string{"Message": message, "Link": link})
}

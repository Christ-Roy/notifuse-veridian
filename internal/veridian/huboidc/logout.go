package huboidc

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Fin de session du Hub (28/12/2026, fiche 109) : « Se déconnecter » ferme Mail ET le compte Veridian, comme Prospection, le CRM et
// Academy. L'id_token de la connexion est gardé en cookie HttpOnly et rendu au Hub (id_token_hint), qui conclut alors sans écran. Sans
// lui (session ouverte avant, emprunt, autre compte), le Hub demande confirmation : jamais une erreur.

const (
	logoutPath     = "/veridian/oidc/logout"
	hintCookie     = "veridian_oidc_indice."
	hintPieces     = 3
	hintPieceMax   = 3000            // un navigateur refuse un cookie de plus de 4096 octets, attributs compris
	hintMaxAge     = 30 * 24 * 3600  // la durée d'une session de Mail
	logoutMarkTTL  = 365 * 24 * 3600 // comme LOGOUT_TTL_SECONDS de la console
	sessionTagSize = sha256.Size     // la moitié de l'empreinte, en hexadécimal
)

var errNoEndSession = errors.New("huboidc: le Hub n'annonce pas de fin de session")

// sessionTag lie l'id_token gardé au jeton de la session qu'il a ouverte : celui d'un autre compte n'est jamais rendu au Hub.
func sessionTag(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])[:sessionTagSize]
}

// setHint garde l'id_token en morceaux (un compte de nombreuses organisations dépasse un cookie). Trop long ou vide : tout est effacé.
func (h *Handlers) setHint(w http.ResponseWriter, token, idToken string) {
	value := ""
	if token != "" && idToken != "" {
		value = sessionTag(token) + "." + idToken
	}
	if len(value) > hintPieces*hintPieceMax {
		h.info("huboidc: id_token trop long pour être gardé, la déconnexion passera par la confirmation du Hub")
		value = ""
	}
	for i := 0; i < hintPieces; i++ {
		piece := value
		if len(piece) > hintPieceMax {
			piece = piece[:hintPieceMax]
		}
		value = value[len(piece):]
		age := hintMaxAge
		if piece == "" {
			age = -1
		}
		http.SetCookie(w, &http.Cookie{Name: hintCookie + strconv.Itoa(i), Value: piece, Path: stateCookiePath, MaxAge: age,
			HttpOnly: true, Secure: h.Secure, SameSite: http.SameSiteStrictMode})
	}
}

// readHint rend l'id_token de CETTE session, ou "".
func readHint(r *http.Request, token string) string {
	var b strings.Builder
	for i := 0; i < hintPieces; i++ {
		c, err := r.Cookie(hintCookie + strconv.Itoa(i))
		if err != nil {
			break
		}
		b.WriteString(c.Value)
	}
	tag, idToken, ok := strings.Cut(b.String(), ".")
	if !ok || token == "" || !hmac.Equal([]byte(tag), []byte(sessionTag(token))) {
		return ""
	}
	return idToken
}

// EndSessionURL : la fin de session du Hub, qui revient sur la page de connexion de Mail.
func (p *Provider) EndSessionURL(ctx context.Context, idTokenHint string) (string, error) {
	d, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	if d.EndSessionEndpoint == "" || p.cfg.PostLogoutURI == "" {
		return "", errNoEndSession
	}
	v := url.Values{"client_id": {p.cfg.ClientID}, "post_logout_redirect_uri": {p.cfg.PostLogoutURI}}
	if idTokenHint != "" {
		v.Set("id_token_hint", idTokenHint)
	}
	return d.EndSessionEndpoint + "?" + v.Encode(), nil
}

// sameOrigin : la demande vient d'une page de Mail. Un autre site ne déconnecte personne.
func (h *Handlers) sameOrigin(r *http.Request) bool {
	if s := r.Header.Get("Sec-Fetch-Site"); s != "" {
		return s == "same-origin"
	}
	o := r.Header.Get("Origin")
	u, err := url.Parse(h.P.cfg.RedirectURI)
	return o == "" || (err == nil && o == u.Scheme+"://"+u.Host)
}

// Logout : POST /veridian/oidc/logout (formulaire de la console, champ `session` = jeton de la session que la console vient de fermer).
// Hub muet : page de connexion de Mail, déjà déconnecté ici.
func (h *Handlers) Logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.sameOrigin(r) {
		writePage(w, http.StatusForbidden, "Demande de déconnexion invalide.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	hint := readHint(r, r.PostFormValue("session"))
	h.setHint(w, "", "")
	http.SetCookie(w, &http.Cookie{Name: logoutCookie, Value: "1", Path: "/", MaxAge: logoutMarkTTL, SameSite: http.SameSiteLaxMode})
	target, err := h.P.EndSessionURL(r.Context(), hint)
	if err != nil {
		h.warn("huboidc: fin de session du Hub indisponible", err)
		target = loginPath
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

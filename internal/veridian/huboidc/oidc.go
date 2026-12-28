// Package huboidc fait de Mail un client OpenID Connect du Hub (VER-275, fiche 108) : code + PKCE S256, state et nonce, jeton
// d'identité ES256 vérifié sur le JWKS du Hub, déconnexion back-channel. Le contrat du fournisseur vit dans
// veridian-hub/docs/OIDC-FOURNISSEUR.md ; ce paquet n'invente aucune règle d'identité : il lit `sub` (= hub_user_id).
package huboidc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// scopes demandés au Hub : identité, adresse, nom, et les organisations (claim veridian_orgs).
	scopes = "openid email profile veridian"
	// EventBackchannelLogout : clé de l'événement d'un logout token (OIDC Back-Channel Logout 1.0).
	EventBackchannelLogout = "http://schemas.openid.net/event/backchannel-logout"

	stateTTL     = 10 * time.Minute
	cacheTTL     = time.Hour
	refetchMin   = 30 * time.Second
	maxBody      = 64 << 10
	clockLeeway  = 30 * time.Second
	logoutMaxAge = 5 * time.Minute // un logout token plus vieux que ça est refusé (la spec n'exige pas d'exp)
)

var (
	// ErrState : état de connexion absent, falsifié ou expiré.
	ErrState = errors.New("huboidc: état de connexion absent, falsifié ou expiré")
	// ErrToken : jeton du Hub refusé (signature, émetteur, audience, nonce, expiration, événement).
	ErrToken = errors.New("huboidc: jeton refusé")
)

// Config : client OIDC inscrit au Hub (hub oidc-client add). Le secret ne sort jamais de cette structure.
type Config struct {
	Issuer       string // https://app.veridian.site/oidc
	ClientID     string
	ClientSecret string
	RedirectURI  string // https://notifuse.app.veridian.site/veridian/oidc/callback
	// PostLogoutURI : où le Hub ramène après sa fin de session (https://notifuse.app.veridian.site/console/signin).
	PostLogoutURI string
	HTTP          *http.Client
	Now           func() time.Time
}

// Provider parle au Hub : découverte, JWKS (cache), échange de code, vérification des jetons.
type Provider struct {
	cfg      Config
	stateKey []byte

	mu     sync.Mutex
	disc   *discovery
	discAt time.Time
	keys   map[string]*ecdsa.PublicKey
	keysAt time.Time
}

type discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	EndSessionEndpoint    string `json:"end_session_endpoint"`
}

// NewProvider valide la configuration. Le secret dérive la clé qui scelle le cookie d'état (aucune variable de plus).
func NewProvider(cfg Config) (*Provider, error) {
	if cfg.Issuer == "" || cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.RedirectURI == "" {
		return nil, errors.New("huboidc: émetteur, client, secret ou redirect_uri absent")
	}
	if !strings.HasPrefix(cfg.Issuer, "https://") && !strings.HasPrefix(cfg.Issuer, "http://127.0.0.1") {
		return nil, errors.New("huboidc: l'émetteur doit être en https")
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	mac := hmac.New(sha256.New, []byte(cfg.ClientSecret))
	mac.Write([]byte("veridian-mail-oidc-state"))
	return &Provider{cfg: cfg, stateKey: mac.Sum(nil)}, nil
}

// FlowState : ce qui relie un départ à son retour. Scellé dans un cookie HttpOnly, rien côté serveur.
type FlowState struct {
	State     string `json:"s"`
	Nonce     string `json:"n"`
	Verifier  string `json:"v"`
	Next      string `json:"x,omitempty"`
	Prompt    string `json:"p,omitempty"` // "none" = connexion silencieuse
	LoginHint string `json:"h,omitempty"` // adresse suggérée au Hub (non sensible, bornée à 254 car.)
	Exp       int64  `json:"e"`
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// NewFlow crée un départ : state, nonce, verifier PKCE (envoyé en S256).
func (p *Provider) NewFlow(next, prompt string) (FlowState, error) {
	var st FlowState
	var err error
	if st.State, err = randomToken(); err != nil {
		return st, err
	}
	if st.Nonce, err = randomToken(); err != nil {
		return st, err
	}
	if st.Verifier, err = randomToken(); err != nil {
		return st, err
	}
	st.Next, st.Prompt = next, prompt
	st.Exp = p.cfg.Now().Add(stateTTL).Unix()
	return st, nil
}

func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// SealState : base64url(json) "." base64url(HMAC).
func (p *Provider) SealState(st FlowState) (string, error) {
	payload, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, p.stateKey)
	mac.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// OpenState vérifie la signature et l'expiration du cookie d'état.
func (p *Provider) OpenState(raw string) (FlowState, error) {
	var st FlowState
	parts := strings.Split(raw, ".")
	if len(parts) != 2 {
		return st, ErrState
	}
	mac := hmac.New(sha256.New, p.stateKey)
	mac.Write([]byte(parts[0]))
	got, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(got, mac.Sum(nil)) {
		return st, ErrState
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(payload, &st) != nil {
		return st, ErrState
	}
	if st.Exp < p.cfg.Now().Unix() {
		return st, ErrState
	}
	return st, nil
}

// discover lit la découverte du Hub (cache 1 h). L'émetteur doit être celui configuré.
func (p *Provider) discover(ctx context.Context) (*discovery, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.disc != nil && p.cfg.Now().Sub(p.discAt) < cacheTTL {
		return p.disc, nil
	}
	var d discovery
	if err := p.getJSON(ctx, strings.TrimSuffix(p.cfg.Issuer, "/")+"/.well-known/openid-configuration", &d); err != nil {
		return nil, err
	}
	if d.Issuer != p.cfg.Issuer || d.AuthorizationEndpoint == "" || d.TokenEndpoint == "" || d.JWKSURI == "" {
		return nil, errors.New("huboidc: découverte incohérente avec l'émetteur configuré")
	}
	p.disc, p.discAt = &d, p.cfg.Now()
	return p.disc, nil
}

func (p *Provider) getJSON(ctx context.Context, u string, into interface{}) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := p.cfg.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("huboidc: %s répond %d", u, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(into)
}

type jwkSet struct {
	Keys []struct {
		Kty string `json:"kty"`
		Crv string `json:"crv"`
		Kid string `json:"kid"`
		X   string `json:"x"`
		Y   string `json:"y"`
	} `json:"keys"`
}

// loadKeys relit le JWKS du Hub : seules les clés EC P-256 (ES256) sont retenues.
func (p *Provider) loadKeys(ctx context.Context) error {
	d, err := p.discover(ctx)
	if err != nil {
		return err
	}
	var set jwkSet
	if err := p.getJSON(ctx, d.JWKSURI, &set); err != nil {
		return err
	}
	keys := map[string]*ecdsa.PublicKey{}
	for _, j := range set.Keys {
		if j.Kty != "EC" || j.Crv != "P-256" || j.Kid == "" {
			continue
		}
		x, errX := base64.RawURLEncoding.DecodeString(j.X)
		y, errY := base64.RawURLEncoding.DecodeString(j.Y)
		if errX != nil || errY != nil {
			continue
		}
		keys[j.Kid] = &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
	}
	p.mu.Lock()
	p.keys, p.keysAt = keys, p.cfg.Now()
	p.mu.Unlock()
	return nil
}

// keyFor rend la clé ES256 de ce kid. Un kid inconnu relance le JWKS, au plus toutes les 30 s.
func (p *Provider) keyFor(ctx context.Context, kid string) (*ecdsa.PublicKey, error) {
	p.mu.Lock()
	k, ok := p.keys[kid]
	age := p.cfg.Now().Sub(p.keysAt)
	p.mu.Unlock()
	if ok && age < cacheTTL {
		return k, nil
	}
	if !ok && p.keysLoaded() && age < refetchMin {
		return nil, ErrToken
	}
	if err := p.loadKeys(ctx); err != nil {
		if ok {
			return k, nil
		}
		return nil, err
	}
	p.mu.Lock()
	k, ok = p.keys[kid]
	p.mu.Unlock()
	if !ok {
		return nil, ErrToken
	}
	return k, nil
}

func (p *Provider) keysLoaded() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.keys != nil
}

// Exchange échange le code (PKCE) contre le jeton d'identité (client_secret_basic).
func (p *Provider) Exchange(ctx context.Context, code, verifier string) (string, error) {
	d, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", p.cfg.RedirectURI)
	form.Set("code_verifier", verifier)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	basic := base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(p.cfg.ClientID) + ":" + url.QueryEscape(p.cfg.ClientSecret)))
	req.Header.Set("Authorization", "Basic "+basic)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.cfg.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var body struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&body); err != nil {
		return "", ErrToken
	}
	if resp.StatusCode != http.StatusOK || body.IDToken == "" {
		return "", fmt.Errorf("%w: %s", ErrToken, body.Error)
	}
	return body.IDToken, nil
}

// IDClaims : revendications lues d'un jeton d'identité du Hub.
type IDClaims struct {
	jwt.RegisteredClaims
	Nonce         string `json:"nonce"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
}

// LogoutClaims : revendications d'un logout token (back-channel).
type LogoutClaims struct {
	jwt.RegisteredClaims
	Sid    string                     `json:"sid"`
	Nonce  string                     `json:"nonce"`
	Events map[string]json.RawMessage `json:"events"`
}

// parse vérifie signature ES256 (kid du JWKS), émetteur, audience et date d'émission.
func (p *Provider) parse(ctx context.Context, raw string, claims jwt.Claims, withExp bool) error {
	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{"ES256"}),
		jwt.WithIssuer(p.cfg.Issuer),
		jwt.WithAudience(p.cfg.ClientID),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(p.cfg.Now),
		jwt.WithLeeway(clockLeeway),
	}
	if withExp {
		opts = append(opts, jwt.WithExpirationRequired())
	}
	_, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (interface{}, error) {
		kid, _ := t.Header["kid"].(string)
		if kid == "" {
			return nil, ErrToken
		}
		return p.keyFor(ctx, kid)
	}, opts...)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrToken, err)
	}
	return nil
}

// VerifyIDToken : signature, émetteur, audience, expiration, nonce et sub. Ne relie rien : c'est le rôle du gestionnaire.
func (p *Provider) VerifyIDToken(ctx context.Context, raw, nonce string) (*IDClaims, error) {
	c := &IDClaims{}
	if err := p.parse(ctx, raw, c, true); err != nil {
		return nil, err
	}
	if nonce == "" || !hmac.Equal([]byte(c.Nonce), []byte(nonce)) {
		return nil, fmt.Errorf("%w: nonce", ErrToken)
	}
	if c.Subject == "" {
		return nil, fmt.Errorf("%w: sub absent", ErrToken)
	}
	return c, nil
}

// VerifyLogoutToken : logout token du Hub. Événement back-channel, sans nonce, émis récemment.
func (p *Provider) VerifyLogoutToken(ctx context.Context, raw string) (*LogoutClaims, error) {
	c := &LogoutClaims{}
	if err := p.parse(ctx, raw, c, false); err != nil {
		return nil, err
	}
	if _, ok := c.Events[EventBackchannelLogout]; !ok {
		return nil, fmt.Errorf("%w: événement absent", ErrToken)
	}
	if c.Nonce != "" {
		return nil, fmt.Errorf("%w: nonce interdit dans un logout token", ErrToken)
	}
	if c.Subject == "" {
		return nil, fmt.Errorf("%w: sub absent", ErrToken)
	}
	if c.IssuedAt == nil || p.cfg.Now().Sub(c.IssuedAt.Time) > logoutMaxAge {
		return nil, fmt.Errorf("%w: iat absent ou trop ancien", ErrToken)
	}
	return c, nil
}

// AuthorizeURL : adresse d'autorisation du Hub. prompt=none = connexion silencieuse (session Hub ouverte, sinon erreur).
func (p *Provider) AuthorizeURL(ctx context.Context, st FlowState) (string, error) {
	d, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	v := url.Values{}
	v.Set("response_type", "code")
	v.Set("client_id", p.cfg.ClientID)
	v.Set("redirect_uri", p.cfg.RedirectURI)
	v.Set("scope", scopes)
	v.Set("state", st.State)
	v.Set("nonce", st.Nonce)
	v.Set("code_challenge", challenge(st.Verifier))
	v.Set("code_challenge_method", "S256")
	if st.Prompt == "none" {
		v.Set("prompt", "none")
	}
	if st.LoginHint != "" {
		v.Set("login_hint", st.LoginHint)
	}
	return d.AuthorizationEndpoint + "?" + v.Encode(), nil
}

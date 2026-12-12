package http

// === Veridian patch ===
// Tests unitaires du VeridianAutoLoginHandler — endpoint
// GET /veridian/auto-login?token=<HMAC>.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeAutologinTokenForTest(t *testing.T, hubSecret, ws, email string) string {
	t.Helper()
	url, _, err := domain.BuildAutoLoginURL("https://api.example.com", hubSecret, ws, email)
	require.NoError(t, err)
	return url[strings.Index(url, "token=")+len("token="):]
}

func newAutologinHandler(svc domain.UserServiceInterface, hubSecret string) *VeridianAutoLoginHandler {
	h := NewVeridianAutoLoginHandler(svc, hubSecret, "https://api.example.com", logger.NewLogger())
	seen := map[string]bool{}
	h.SetTokenConsumer(func(_ context.Context, key string, _ time.Time) (bool, error) {
		if seen[key] {
			return false, nil
		}
		seen[key] = true
		return true, nil
	})
	return h
}

func TestVeridianAutoLogin_OK_ReturnsHTMLWithToken(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	svc := mocks.NewMockUserServiceInterface(ctrl)
	svc.EXPECT().CreateAutoLoginSession(gomock.Any(), "u@x.test").Return(&domain.AuthResponse{
		Token:     "fake-jwt-token-1234567890",
		ExpiresAt: time.Now().Add(time.Hour),
	}, nil)

	h := newAutologinHandler(svc, "secret-1")
	token := makeAutologinTokenForTest(t, "secret-1", "ws-1", "u@x.test")

	req := httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+token, nil)
	rec := httptest.NewRecorder()
	h.handleAutoLogin(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, "fake-jwt-token-1234567890")
	assert.Contains(t, body, `"/console/workspace/ws-1"`, "arrivee dans le workspace du lien, pas sur Select workspace")
	assert.Contains(t, body, "localStorage.setItem")
	// Anti-XSS : le redirect URL doit etre encode (ici /console → safe)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	assert.Equal(t, "noindex, nofollow", rec.Header().Get("X-Robots-Tag"))
}

func TestVeridianAutoLogin_MissingToken_400(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockUserServiceInterface(ctrl)
	h := newAutologinHandler(svc, "secret-1")

	req := httptest.NewRequest(http.MethodGet, "/veridian/auto-login", nil)
	rec := httptest.NewRecorder()
	h.handleAutoLogin(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "Missing token")
}

func TestVeridianAutoLogin_NoHubSecret_503(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockUserServiceInterface(ctrl)
	h := newAutologinHandler(svc, "") // secret vide

	req := httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token=anything", nil)
	rec := httptest.NewRecorder()
	h.handleAutoLogin(rec, req)

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), "Service misconfigured")
}

func TestVeridianAutoLogin_InvalidToken_401(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockUserServiceInterface(ctrl)
	h := newAutologinHandler(svc, "secret-1")

	req := httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token=garbage.0000", nil)
	rec := httptest.NewRecorder()
	h.handleAutoLogin(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "Invalid or expired sign-in link")
}

func TestVeridianAutoLogin_TokenSignedWithDifferentSecret_401(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockUserServiceInterface(ctrl)
	h := newAutologinHandler(svc, "secret-deployed")

	// Token signe avec un autre secret
	token := makeAutologinTokenForTest(t, "wrong-secret", "ws-1", "u@x.test")
	req := httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+token, nil)
	rec := httptest.NewRecorder()
	h.handleAutoLogin(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestVeridianAutoLogin_UserServiceError_401(t *testing.T) {
	// Token valide MAIS le user n'existe pas (provision n'a pas cree l'user
	// pour une raison donnee). Service retourne erreur.
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	svc := mocks.NewMockUserServiceInterface(ctrl)
	svc.EXPECT().CreateAutoLoginSession(gomock.Any(), "ghost@x.test").Return(nil, errors.New("user not found"))

	h := newAutologinHandler(svc, "secret-1")
	token := makeAutologinTokenForTest(t, "secret-1", "ws-1", "ghost@x.test")
	req := httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+token, nil)
	rec := httptest.NewRecorder()
	h.handleAutoLogin(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "user not found")
}

func TestVeridianAutoLogin_HTMLEscapesError(t *testing.T) {
	// L'erreur respondError doit HTML-escape le message pour eviter XSS.
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockUserServiceInterface(ctrl)
	h := newAutologinHandler(svc, "secret-1")

	// On utilise respondError directement pour tester le path
	rec := httptest.NewRecorder()
	h.respondError(rec, "<script>alert(1)</script>", http.StatusBadRequest)

	body := rec.Body.String()
	assert.NotContains(t, body, "<script>alert(1)</script>")
	assert.Contains(t, body, "&lt;script&gt;alert(1)&lt;/script&gt;")
}

func TestVeridianAutoLogin_RegisterRoutes_GetMounted(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockUserServiceInterface(ctrl)
	h := newAutologinHandler(svc, "secret-1")

	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token=", nil)
	_, pattern := mux.Handler(req)
	assert.NotEmpty(t, pattern, "GET /veridian/auto-login should be mounted")
}

// Re-export delegation : verifie que les helpers exportes par le package http
// (BuildAutoLoginURL, VerifyAutoLoginToken, AutoLoginPayload alias) renvoient
// les memes valeurs que ceux de domain/.
func TestVeridianAutoLogin_BuildAutoLoginURL_DelegatesToDomain(t *testing.T) {
	urlPkg, _, errPkg := BuildAutoLoginURL("https://api.example.com", "secret-1", "ws-1", "u@x.test")
	require.NoError(t, errPkg)
	urlDom, _, errDom := domain.BuildAutoLoginURL("https://api.example.com", "secret-1", "ws-1", "u@x.test")
	require.NoError(t, errDom)
	// URLs different sur le payload (timestamp), mais structure identique
	assert.Contains(t, urlPkg, "https://api.example.com/veridian/auto-login?token=")
	assert.Contains(t, urlDom, "https://api.example.com/veridian/auto-login?token=")
}

func TestVeridianAutoLogin_VerifyAutoLoginToken_DelegatesToDomain(t *testing.T) {
	token := makeAutologinTokenForTest(t, "secret-1", "ws-1", "u@x.test")
	pPkg, errPkg := VerifyAutoLoginToken(token, "secret-1")
	pDom, errDom := domain.VerifyAutoLoginToken(token, "secret-1")
	require.NoError(t, errPkg)
	require.NoError(t, errDom)
	assert.Equal(t, pPkg, pDom)
	assert.Equal(t, "ws-1", pPkg.WorkspaceID)
}

func TestVeridianAutoLogin_ReplayRefused(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockUserServiceInterface(ctrl)
	// Times(1) : le rejeu ne doit jamais ouvrir de seconde session.
	svc.EXPECT().CreateAutoLoginSession(gomock.Any(), "u@x.test").Times(1).Return(&domain.AuthResponse{Token: "jwt", ExpiresAt: time.Now().Add(time.Hour)}, nil)

	h := newAutologinHandler(svc, "secret-1")
	token := makeAutologinTokenForTest(t, "secret-1", "ws-1", "u@x.test")

	first := httptest.NewRecorder()
	h.handleAutoLogin(first, httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+token, nil))
	require.Equal(t, http.StatusOK, first.Code)

	second := httptest.NewRecorder()
	h.handleAutoLogin(second, httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+token, nil))
	assert.Equal(t, http.StatusUnauthorized, second.Code)
	assert.Contains(t, second.Body.String(), "already been used")

	// Meme lien, signature hex en majuscules : memes octets, donc toujours un rejeu.
	encoded, sig, _ := strings.Cut(token, ".")
	upper := httptest.NewRecorder()
	h.handleAutoLogin(upper, httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+encoded+"."+strings.ToUpper(sig), nil))
	assert.Equal(t, http.StatusUnauthorized, upper.Code)
}

func TestVeridianAutoLogin_NoConsumer_FailsClosed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockUserServiceInterface(ctrl)
	h := NewVeridianAutoLoginHandler(svc, "secret-1", "https://api.example.com", logger.NewLogger())
	token := makeAutologinTokenForTest(t, "secret-1", "ws-1", "u@x.test")

	rec := httptest.NewRecorder()
	h.handleAutoLogin(rec, httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+token, nil))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestVeridianAutoLogin_ConsumerError_FailsClosed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockUserServiceInterface(ctrl)
	h := newAutologinHandler(svc, "secret-1")
	h.SetTokenConsumer(func(context.Context, string, time.Time) (bool, error) { return false, errors.New("db down") })
	token := makeAutologinTokenForTest(t, "secret-1", "ws-1", "u@x.test")

	rec := httptest.NewRecorder()
	h.handleAutoLogin(rec, httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+token, nil))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestVeridianAutoLogin_Head_DoesNotBurnToken(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockUserServiceInterface(ctrl)
	svc.EXPECT().CreateAutoLoginSession(gomock.Any(), "u@x.test").Times(1).Return(&domain.AuthResponse{Token: "jwt", ExpiresAt: time.Now().Add(time.Hour)}, nil)
	h := newAutologinHandler(svc, "secret-1")
	token := makeAutologinTokenForTest(t, "secret-1", "ws-1", "u@x.test")

	head := httptest.NewRecorder()
	h.handleAutoLogin(head, httptest.NewRequest(http.MethodHead, "/veridian/auto-login?token="+token, nil))
	assert.Equal(t, http.StatusMethodNotAllowed, head.Code)

	get := httptest.NewRecorder()
	h.handleAutoLogin(get, httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+token, nil))
	assert.Equal(t, http.StatusOK, get.Code, "le lien reste valable apres une sonde HEAD")
}

// next valide => arrivee sur la page demandee ; next hors console ou piege => workspace du lien.
func TestVeridianAutoLogin_Next(t *testing.T) {
	for _, tc := range []struct{ next, want string }{
		{"/console/workspace/ws-1/contacts", `"/console/workspace/ws-1/contacts"`},
		{"https://evil.example/x", `"/console/workspace/ws-1"`},
		{"//evil.example", `"/console/workspace/ws-1"`},
		{"/console/signin", `"/console/workspace/ws-1"`},
	} {
		ctrl := gomock.NewController(t)
		svc := mocks.NewMockUserServiceInterface(ctrl)
		svc.EXPECT().CreateAutoLoginSession(gomock.Any(), "u@x.test").Return(&domain.AuthResponse{Token: "jwt"}, nil)
		h := newAutologinHandler(svc, "secret-1")
		token := makeAutologinTokenForTest(t, "secret-1", "ws-1", "u@x.test")
		req := httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+token+"&next="+url.QueryEscape(tc.next), nil)
		rec := httptest.NewRecorder()
		h.handleAutoLogin(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, tc.next)
		assert.Contains(t, rec.Body.String(), tc.want, tc.next)
		ctrl.Finish()
	}
}

// Une connexion reussie leve les repères de rebond (deconnexion explicite, essai automatique).
func TestVeridianAutoLogin_ClearsBounceMarks(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	svc := mocks.NewMockUserServiceInterface(ctrl)
	svc.EXPECT().CreateAutoLoginSession(gomock.Any(), "u@x.test").Return(&domain.AuthResponse{Token: "jwt"}, nil)
	h := newAutologinHandler(svc, "secret-1")
	token := makeAutologinTokenForTest(t, "secret-1", "ws-1", "u@x.test")
	rec := httptest.NewRecorder()
	h.handleAutoLogin(rec, httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+token, nil))
	assert.Contains(t, rec.Body.String(), "veridian-logout=; Max-Age=0")
	assert.Contains(t, rec.Body.String(), "veridian-auto-bounce=; Max-Age=0")
}

// VER-265 (26/11/2026) : la page pose le jeton par un script inline ; sous la CSP de la console en enforce, la connexion
// par le Hub a été coupée 3 min. La page remplace la CSP générique par la sienne, son script autorisé par un nonce neuf.
func TestVeridianAutoLogin_CSPPropreAvecNonce(t *testing.T) {
	t.Setenv("VERIDIAN_CSP_MODE", "enforce")
	nonces := map[string]bool{}
	for i := 0; i < 2; i++ {
		ctrl := gomock.NewController(t)
		svc := mocks.NewMockUserServiceInterface(ctrl)
		svc.EXPECT().CreateAutoLoginSession(gomock.Any(), "u@x.test").Return(&domain.AuthResponse{Token: "jwt-csp", ExpiresAt: time.Now().Add(time.Hour)}, nil)
		h := newAutologinHandler(svc, "secret-1")
		req := httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+makeAutologinTokenForTest(t, "secret-1", "ws-1", "u@x.test"), nil)
		rec := httptest.NewRecorder()
		rec.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'") // posée avant par le middleware
		h.handleAutoLogin(rec, req)
		ctrl.Finish()

		csp := rec.Header().Get("Content-Security-Policy")
		m := regexp.MustCompile(`script-src 'nonce-([A-Za-z0-9_-]{20,})'`).FindStringSubmatch(csp)
		require.NotNil(t, m, "CSP sans nonce : %q", csp)
		assert.Contains(t, csp, "default-src 'none'")
		assert.Contains(t, csp, "frame-ancestors 'none'")
		assert.Contains(t, csp, "img-src 'self'", "favicon : sans img-src, Firefox rapportait un img-src bloqué (26/11)")
		for _, d := range strings.Split(csp, ";") {
			if d = strings.TrimSpace(d); strings.HasPrefix(d, "script-src") {
				assert.Equal(t, "script-src 'nonce-"+m[1]+"'", d, "script-src : le nonce seul, jamais unsafe-inline")
			}
		}
		assert.Empty(t, rec.Header().Get("Content-Security-Policy-Report-Only"))
		scripts := regexp.MustCompile(`<script\b[^>]*>`).FindAllString(rec.Body.String(), -1)
		require.NotEmpty(t, scripts)
		for _, s := range scripts {
			assert.Equal(t, `<script nonce="`+m[1]+`">`, s, "chaque script porte le nonce de l'en-tête")
		}
		nonces[m[1]] = true
	}
	assert.Len(t, nonces, 2, "un nonce neuf par requête")
}

// serviceBorne : le service réel sait borner une session d'emprunt (service.UserService.CreateAutoLoginSessionUntil).
type serviceBorne struct {
	domain.UserServiceInterface
	recu time.Time
}

func (s *serviceBorne) CreateAutoLoginSessionUntil(_ context.Context, _ string, until time.Time) (*domain.AuthResponse, error) {
	s.recu = until
	return &domain.AuthResponse{Token: "jwt-emprunt", User: domain.User{ID: "u-c"}, ExpiresAt: until}, nil
}

// Lien d'emprunt (§6bis.8.3) : la session s'ouvre par le chemin borné, à la fin signée ; jamais par l'entrée ordinaire.
func TestVeridianAutoLogin_EmpruntOuvreUneSessionBornee(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mock := mocks.NewMockUserServiceInterface(ctrl) // CreateAutoLoginSession non attendu : un appel ferait échouer
	svc := &serviceBorne{UserServiceInterface: mock}
	fin := time.Now().Add(15 * time.Minute).Truncate(time.Millisecond)
	u, _, err := domain.BuildAutoLoginURLEmprunt("https://api.example.com", "secret-1", "ws-1", "c@x.test",
		&domain.AutoLoginEmprunt{Until: fin, ID: "j1", Par: "adm"})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	newAutologinHandler(svc, "secret-1").handleAutoLogin(rec, httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+u[strings.Index(u, "token=")+6:], nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "jwt-emprunt")
	assert.True(t, svc.recu.Equal(fin), "fin transmise %v, attendue %v", svc.recu, fin)
}

// Un service qui ne sait pas borner refuse l'emprunt (fail closed), sans retomber sur une session ordinaire.
func TestVeridianAutoLogin_EmpruntSansBornageRefuse(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mock := mocks.NewMockUserServiceInterface(ctrl)
	u, _, err := domain.BuildAutoLoginURLEmprunt("https://api.example.com", "secret-1", "ws-1", "c@x.test",
		&domain.AutoLoginEmprunt{Until: time.Now().Add(time.Minute), ID: "j", Par: "a"})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	newAutologinHandler(mock, "secret-1").handleAutoLogin(rec, httptest.NewRequest(http.MethodGet, "/veridian/auto-login?token="+u[strings.Index(u, "token=")+6:], nil))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

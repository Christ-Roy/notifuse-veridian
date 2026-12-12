package organisation

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestMountOuvreAuCompteDeService : un Bearer ES256 (sans signature HMAC) arrive au garde JWT du Hub, pas au garde HMAC. Le jeton n'a pas de kid :
// le vérificateur le refuse avant toute recherche de JWKS, donc aucun appel réseau.
func TestMountOuvreAuCompteDeService(t *testing.T) {
	b64 := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	tok := b64(`{"alg":"ES256","typ":"JWT"}`) + "." + b64(`{"sub":"x"}`) + "." + b64("sig")
	mux := http.NewServeMux()
	Mount(mux, &Handler{}, "secret", func(h http.Handler) http.Handler { return h })
	req := httptest.NewRequest("POST", "/api/hub/organisations/sync", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "jeton du Hub refusé")
	assert.False(t, strings.Contains(rec.Body.String(), "Missing X-Veridian-Hub-Signature"), "le garde HMAC a décidé : %s", rec.Body.String())
}

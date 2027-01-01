package app

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVeridianDurcirServeur(t *testing.T) {
	s := &http.Server{Handler: http.NotFoundHandler()}
	veridianDurcirServeur(s)
	require.NotZero(t, s.ReadHeaderTimeout)
	r := httptest.NewRequest(http.MethodPost, "/webhooks/email", nil)
	r.ContentLength = 1 << 40
	w := httptest.NewRecorder()
	s.Handler.ServeHTTP(w, r)
	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
}

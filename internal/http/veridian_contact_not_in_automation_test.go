package http

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
)

func TestVeridianWriteContactNotInAutomation(t *testing.T) {
	w := httptest.NewRecorder()
	assert.True(t, veridianWriteContactNotInAutomation(w, fmt.Errorf("x: %w", &domain.ErrNotFound{Entity: "contact automation", ID: "a"})))
	assert.Equal(t, http.StatusNotFound, w.Code)

	w = httptest.NewRecorder()
	assert.False(t, veridianWriteContactNotInAutomation(w, errors.New("connection refused")))
	assert.Empty(t, w.Body.String(), "une panne laisse la réponse au gestionnaire")
}

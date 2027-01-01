package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Une séquence inconnue, déjà en pause ou déjà active a son code ; une vraie panne garde le message général et son 500.
func TestVeridianWriteAutomation(t *testing.T) {
	for nom, c := range map[string]struct {
		err    error
		statut int
		code   string
	}{
		"inconnue":      {fmt.Errorf("failed to get automation: %w", &domain.ErrAutomationNotFound{ID: "rentree2026"}), http.StatusNotFound, ErrCodeAutomationNotFound},
		"déjà en pause": {domain.VeridianErrPasActive(domain.AutomationStatusPaused), http.StatusConflict, ErrCodeAlreadyPaused},
		"brouillon":     {domain.VeridianErrPasActive(domain.AutomationStatusDraft), http.StatusConflict, ErrCodeAutomationNotLive},
		"déjà active":   {domain.ErrVeridianAutomationDejaActive, http.StatusConflict, ErrCodeAlreadyLive},
		"vraie panne":   {errors.New("connection refused"), http.StatusInternalServerError, ""},
	} {
		t.Run(nom, func(t *testing.T) {
			w := httptest.NewRecorder()
			WriteAuthAwareError(w, c.err, "Failed to pause automation", http.StatusInternalServerError)
			require.Equal(t, c.statut, w.Code)
			var corps struct {
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &corps))
			require.Equal(t, c.code, corps.Code)
			require.NotEmpty(t, corps.Error)
			if c.code == "" {
				require.Equal(t, "Failed to pause automation", corps.Error)
			}
		})
	}
}

package http

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
)

// workspaces.createAPIKey avec `expires_in_days` : clé datée (internal/service/veridian_api_key_expiry.go). La réponse porte `expires_at` : son
// absence dit à l'appelant que l'instance a ignoré la durée.

type veridianExpiringKeyCreator interface {
	VeridianCreateExpiringAPIKey(ctx context.Context, workspaceID, emailPrefix string, days int) (token, email string, until time.Time, err error)
}

func (h *WorkspaceHandler) veridianCreateExpiringAPIKey(w http.ResponseWriter, r *http.Request, req domain.CreateAPIKeyRequest) {
	if err := domain.VeridianCheckAPIKeyDays(req.ExpiresInDays); err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	creator, ok := h.workspaceService.(veridianExpiringKeyCreator)
	if !ok {
		WriteJSONError(w, service.ErrVeridianAPIKeyExpiryUnsupported.Error(), http.StatusNotImplemented)
		return
	}
	token, email, until, err := creator.VeridianCreateExpiringAPIKey(r.Context(), req.WorkspaceID, req.EmailPrefix, req.ExpiresInDays)
	if err != nil {
		h.logger.WithField("workspace_id", req.WorkspaceID).WithField("error", err.Error()).Error("Failed to create expiring API key")
		status := http.StatusInternalServerError
		if errors.Is(err, service.ErrVeridianAPIKeyExpiryUnsupported) {
			status = http.StatusNotImplemented
		}
		WriteAuthAwareError(w, err, "Failed to create API key", status)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"status": "success", "token": token, "email": email, "expires_at": until.Format(time.RFC3339)})
}

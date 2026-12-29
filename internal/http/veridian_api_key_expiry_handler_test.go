package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/logger"
)

type expiringKeys struct {
	*mocks.MockWorkspaceServiceInterface
	days int
	err  error
}

func (e *expiringKeys) VeridianCreateExpiringAPIKey(_ context.Context, ws, prefix string, days int) (string, string, time.Time, error) {
	e.days = days
	return "cle-datee", prefix + "@x.fr", time.Date(2027, 2, 27, 10, 0, 0, 0, time.UTC), e.err
}

func createKey(svc domain.WorkspaceServiceInterface, body string) *httptest.ResponseRecorder {
	h := &WorkspaceHandler{workspaceService: svc, logger: logger.NewLogger()}
	w := httptest.NewRecorder()
	h.handleCreateAPIKey(w, httptest.NewRequest(http.MethodPost, "/api/workspaces.createAPIKey", strings.NewReader(body)))
	return w
}

func TestHandleCreateAPIKey_ExpiresInDays(t *testing.T) {
	ctrl := gomock.NewController(t)
	mock := mocks.NewMockWorkspaceServiceInterface(ctrl) // CreateAPIKey (clé de dix ans) appelé = échec du test
	const body = `{"workspace_id":"ws","email_prefix":"lots","expires_in_days":60}`

	keys := &expiringKeys{MockWorkspaceServiceInterface: mock}
	w := createKey(keys, body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, map[string]string{"status": "success", "token": "cle-datee", "email": "lots@x.fr", "expires_at": "2027-02-27T10:00:00Z"}, got)
	assert.Equal(t, 60, keys.days)

	for name, c := range map[string]struct {
		svc  domain.WorkspaceServiceInterface
		body string
		want int
	}{
		"simple membre":          {&expiringKeys{MockWorkspaceServiceInterface: mock, err: &domain.ErrUnauthorized{Message: "not an owner"}}, body, http.StatusForbidden},
		"panne":                  {&expiringKeys{MockWorkspaceServiceInterface: mock, err: errors.New("base muette")}, body, http.StatusInternalServerError},
		"signature indisponible": {&expiringKeys{MockWorkspaceServiceInterface: mock, err: service.ErrVeridianAPIKeyExpiryUnsupported}, body, http.StatusNotImplemented},
		"service sans durée":     {mock, body, http.StatusNotImplemented},
		"durée négative":         {mock, `{"workspace_id":"ws","email_prefix":"lots","expires_in_days":-1}`, http.StatusBadRequest},
		"durée trop longue":      {mock, `{"workspace_id":"ws","email_prefix":"lots","expires_in_days":3651}`, http.StatusBadRequest},
	} {
		assert.Equal(t, c.want, createKey(c.svc, c.body).Code, name)
	}

	// Sans durée : le chemin d'avant, inchangé.
	mock.EXPECT().CreateAPIKey(gomock.Any(), "ws", "lots").Return("longue", "lots@x.fr", nil)
	w = createKey(mock, `{"workspace_id":"ws","email_prefix":"lots"}`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "expires_at")
}

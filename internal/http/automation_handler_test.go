package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupAutomationTest(t *testing.T) (*AutomationHandler, *mocks.MockAutomationService, *http.ServeMux, []byte) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	automationSvc := mocks.NewMockAutomationService(ctrl)
	jwtSecret := []byte("test-jwt-secret-key-for-testing-32bytes")

	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	handler := NewAutomationHandler(automationSvc, func() ([]byte, error) { return jwtSecret, nil }, mockLogger)

	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	return handler, automationSvc, mux, jwtSecret
}

func createTestAutomation(id, workspaceID string) *domain.Automation {
	now := time.Now().UTC()
	return &domain.Automation{
		ID:          id,
		WorkspaceID: workspaceID,
		Name:        "Test Automation",
		Status:      domain.AutomationStatusDraft,
		ListID:      "list-123",
		Trigger: &domain.TimelineTriggerConfig{
			EventKind: "email.opened",
			Frequency: domain.TriggerFrequencyOnce,
		},
		RootNodeID: "node-root",
		Stats:      &domain.AutomationStats{},
		CreatedAt:  now,
		UpdatedAt:  now,
	}
}


func TestAutomationHandler_Create(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful create", func(t *testing.T) {
		automation := createTestAutomation("auto-123", "workspace-123")

		automationSvc.EXPECT().Create(gomock.Any(), "workspace-123", gomock.Any()).Return(nil)

		reqBody := domain.CreateAutomationRequest{
			WorkspaceID: "workspace-123",
			Automation:  automation,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.create", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusCreated, w.Code)
	})

	t.Run("validation error", func(t *testing.T) {
		reqBody := domain.CreateAutomationRequest{
			WorkspaceID: "",
			Automation:  nil,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.create", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("service error", func(t *testing.T) {
		automation := createTestAutomation("auto-123", "workspace-123")

		automationSvc.EXPECT().Create(gomock.Any(), "workspace-123", gomock.Any()).Return(errors.New("service error"))

		reqBody := domain.CreateAutomationRequest{
			WorkspaceID: "workspace-123",
			Automation:  automation,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.create", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("method not allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/automations.create", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})
}

func TestAutomationHandler_Get(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful get", func(t *testing.T) {
		expectedAutomation := createTestAutomation("auto-123", "workspace-123")

		automationSvc.EXPECT().Get(gomock.Any(), "workspace-123", "auto-123").Return(expectedAutomation, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/automations.get?workspace_id=workspace-123&automation_id=auto-123", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)

		var response struct {
			Automation *domain.Automation `json:"automation"`
		}
		err := json.NewDecoder(w.Body).Decode(&response)
		require.NoError(t, err)
		assert.Equal(t, expectedAutomation.ID, response.Automation.ID)
	})

	t.Run("validation error - missing workspace_id", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/automations.get?automation_id=auto-123", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("not found", func(t *testing.T) {
		automationSvc.EXPECT().Get(gomock.Any(), "workspace-123", "nonexistent").Return(nil, errors.New("not found"))

		req := httptest.NewRequest(http.MethodGet, "/api/automations.get?workspace_id=workspace-123&automation_id=nonexistent", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	// Mission 2026-10-03 "401/403 partout" : une cle API revoquee ou sans
	// droit sur ce workspace ne doit plus etre ecrasee en 500 generique.
	t.Run("auth failure - 401 not 500", func(t *testing.T) {
		automationSvc.EXPECT().Get(gomock.Any(), "workspace-123", "auto-123").
			Return(nil, &domain.ErrAuthenticationFailed{Message: "api key revoked"})

		req := httptest.NewRequest(http.MethodGet, "/api/automations.get?workspace_id=workspace-123&automation_id=auto-123", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})
}

func TestAutomationHandler_List(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful list", func(t *testing.T) {
		expectedAutomations := []*domain.Automation{
			createTestAutomation("auto-1", "workspace-123"),
			createTestAutomation("auto-2", "workspace-123"),
		}

		automationSvc.EXPECT().List(gomock.Any(), "workspace-123", gomock.Any()).Return(expectedAutomations, 2, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/automations.list?workspace_id=workspace-123", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)

		var response struct {
			Automations []*domain.Automation `json:"automations"`
			Total       int                  `json:"total"`
		}
		err := json.NewDecoder(w.Body).Decode(&response)
		require.NoError(t, err)
		assert.Len(t, response.Automations, 2)
		assert.Equal(t, 2, response.Total)
	})

	t.Run("validation error - missing workspace_id", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/automations.list", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestAutomationHandler_Update(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful update", func(t *testing.T) {
		automation := createTestAutomation("auto-123", "workspace-123")
		automation.Name = "Updated Automation"

		automationSvc.EXPECT().Update(gomock.Any(), "workspace-123", gomock.Any()).Return(nil)

		reqBody := domain.UpdateAutomationRequest{
			WorkspaceID: "workspace-123",
			Automation:  automation,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.update", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("validation error", func(t *testing.T) {
		reqBody := domain.UpdateAutomationRequest{
			WorkspaceID: "",
			Automation:  nil,
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.update", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

func TestAutomationHandler_Delete(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful delete", func(t *testing.T) {
		automationSvc.EXPECT().Delete(gomock.Any(), "workspace-123", "auto-123").Return(nil)

		reqBody := domain.DeleteAutomationRequest{
			WorkspaceID:  "workspace-123",
			AutomationID: "auto-123",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.delete", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("cannot delete live automation", func(t *testing.T) {
		automationSvc.EXPECT().Delete(gomock.Any(), "workspace-123", "auto-123").Return(errors.New("cannot delete live automation"))

		reqBody := domain.DeleteAutomationRequest{
			WorkspaceID:  "workspace-123",
			AutomationID: "auto-123",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.delete", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestAutomationHandler_Activate(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful activate", func(t *testing.T) {
		automationSvc.EXPECT().Activate(gomock.Any(), "workspace-123", "auto-123").Return(nil)

		reqBody := domain.ActivateAutomationRequest{
			WorkspaceID:  "workspace-123",
			AutomationID: "auto-123",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.activate", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("already active error", func(t *testing.T) {
		automationSvc.EXPECT().Activate(gomock.Any(), "workspace-123", "auto-123").Return(errors.New("already live"))

		reqBody := domain.ActivateAutomationRequest{
			WorkspaceID:  "workspace-123",
			AutomationID: "auto-123",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.activate", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestAutomationHandler_Pause(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful pause", func(t *testing.T) {
		automationSvc.EXPECT().Pause(gomock.Any(), "workspace-123", "auto-123").Return(nil)

		reqBody := domain.PauseAutomationRequest{
			WorkspaceID:  "workspace-123",
			AutomationID: "auto-123",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.pause", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("not active error", func(t *testing.T) {
		automationSvc.EXPECT().Pause(gomock.Any(), "workspace-123", "auto-123").Return(errors.New("not live"))

		reqBody := domain.PauseAutomationRequest{
			WorkspaceID:  "workspace-123",
			AutomationID: "auto-123",
		}
		body, err := json.Marshal(reqBody)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/automations.pause", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestAutomationHandler_GetContactNodeExecutions(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful get contact node executions", func(t *testing.T) {
		contactAutomation := &domain.ContactAutomation{
			ID:           "ca-123",
			AutomationID: "auto-123",
			ContactEmail: "test@example.com",
			Status:       domain.ContactAutomationStatusActive,
		}
		nodeExecutions := []*domain.NodeExecution{
			{
				ID:                  "entry-1",
				ContactAutomationID: "ca-123",
				NodeID:              "node-1",
				NodeType:            domain.NodeTypeTrigger,
				Action:              domain.NodeActionEntered,
			},
		}

		automationSvc.EXPECT().GetContactNodeExecutions(gomock.Any(), "workspace-123", "auto-123", "test@example.com").Return(contactAutomation, nodeExecutions, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/automations.nodeExecutions?workspace_id=workspace-123&automation_id=auto-123&email=test@example.com", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)

		var response struct {
			ContactAutomation *domain.ContactAutomation `json:"contact_automation"`
			NodeExecutions    []*domain.NodeExecution   `json:"node_executions"`
		}
		err := json.NewDecoder(w.Body).Decode(&response)
		require.NoError(t, err)
		assert.NotNil(t, response.ContactAutomation)
		assert.Len(t, response.NodeExecutions, 1)
	})

	t.Run("validation error", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/automations.nodeExecutions?workspace_id=workspace-123&automation_id=auto-123", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("contact absent de la séquence : 404, pas une panne", func(t *testing.T) {
		automationSvc.EXPECT().GetContactNodeExecutions(gomock.Any(), "workspace-123", "auto-123", "absent@example.com").
			Return(nil, nil, fmt.Errorf("failed to get contact automation: %w", &domain.ErrNotFound{Entity: "contact automation", ID: "absent@example.com"}))

		req := httptest.NewRequest(http.MethodGet, "/api/automations.nodeExecutions?workspace_id=workspace-123&automation_id=auto-123&email=absent@example.com", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.Contains(t, w.Body.String(), "not in this automation")
	})

	t.Run("panne : 500", func(t *testing.T) {
		automationSvc.EXPECT().GetContactNodeExecutions(gomock.Any(), "workspace-123", "auto-123", "notfound@example.com").Return(nil, nil, errors.New("connection refused"))

		req := httptest.NewRequest(http.MethodGet, "/api/automations.nodeExecutions?workspace_id=workspace-123&automation_id=auto-123&email=notfound@example.com", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

// TestAutomationHandler_ExitContact couvre /api/automations.exitContact
// (Veridian 2026-10-03, mission "pilotage pixel").
func TestAutomationHandler_ExitContact(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful exit", func(t *testing.T) {
		reason := "manual"
		ca := &domain.ContactAutomation{
			ID: "ca-123", AutomationID: "auto-123", ContactEmail: "test@example.com",
			Status: domain.ContactAutomationStatusExited, ExitReason: &reason,
		}
		automationSvc.EXPECT().ExitContact(gomock.Any(), "workspace-123", "auto-123", "test@example.com", "", "").Return(ca, nil)

		body, _ := json.Marshal(map[string]interface{}{
			"workspace_id": "workspace-123", "automation_id": "auto-123", "email": "test@example.com",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/automations.exitContact", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var response struct {
			ContactAutomation *domain.ContactAutomation `json:"contact_automation"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&response))
		assert.Equal(t, domain.ContactAutomationStatusExited, response.ContactAutomation.Status)
	})

	t.Run("validation error: neither contact_automation_id nor automation_id+email", func(t *testing.T) {
		body, _ := json.Marshal(map[string]interface{}{"workspace_id": "workspace-123"})
		req := httptest.NewRequest(http.MethodPost, "/api/automations.exitContact", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("wrong method", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/automations.exitContact", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})

	t.Run("service error", func(t *testing.T) {
		automationSvc.EXPECT().ExitContact(gomock.Any(), "workspace-123", "auto-123", "notfound@example.com", "", "").Return(nil, errors.New("not found"))

		body, _ := json.Marshal(map[string]interface{}{
			"workspace_id": "workspace-123", "automation_id": "auto-123", "email": "notfound@example.com",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/automations.exitContact", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("contact absent de la sequence : 404, pas 500", func(t *testing.T) {
		absent := fmt.Errorf("failed to get contact automation: %w", &domain.ErrNotFound{Entity: "contact automation", ID: "absent@example.com"})
		automationSvc.EXPECT().ExitContact(gomock.Any(), "workspace-123", "auto-123", "absent@example.com", "", "").Return(nil, absent)
		automationSvc.EXPECT().ResetContact(gomock.Any(), "workspace-123", "auto-123", "absent@example.com", "").Return(nil, absent)

		for _, route := range []string{"exitContact", "resetContact"} {
			body, _ := json.Marshal(map[string]interface{}{
				"workspace_id": "workspace-123", "automation_id": "auto-123", "email": "absent@example.com",
			})
			req := httptest.NewRequest(http.MethodPost, "/api/automations."+route, bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			assert.Equal(t, http.StatusNotFound, w.Code, route)
			assert.Contains(t, w.Body.String(), "not in this automation", route)
		}
	})
}

// TestAutomationHandler_ResetContact couvre /api/automations.resetContact
// (Veridian 2026-10-03, mission "pilotage pixel").
func TestAutomationHandler_ResetContact(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)

	t.Run("successful reset", func(t *testing.T) {
		root := "node-root"
		ca := &domain.ContactAutomation{
			ID: "ca-123", AutomationID: "auto-123", ContactEmail: "test@example.com",
			Status: domain.ContactAutomationStatusActive, CurrentNodeID: &root,
		}
		automationSvc.EXPECT().ResetContact(gomock.Any(), "workspace-123", "auto-123", "test@example.com", "").Return(ca, nil)

		body, _ := json.Marshal(map[string]interface{}{
			"workspace_id": "workspace-123", "automation_id": "auto-123", "email": "test@example.com",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/automations.resetContact", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var response struct {
			ContactAutomation *domain.ContactAutomation `json:"contact_automation"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&response))
		assert.Equal(t, domain.ContactAutomationStatusActive, response.ContactAutomation.Status)
		assert.Equal(t, "node-root", *response.ContactAutomation.CurrentNodeID)
	})

	t.Run("validation error", func(t *testing.T) {
		body, _ := json.Marshal(map[string]interface{}{"workspace_id": "workspace-123"})
		req := httptest.NewRequest(http.MethodPost, "/api/automations.resetContact", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("wrong method", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/automations.resetContact", nil)
		req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))

		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})
}

// Lot 0 (fiche 61) : une URL de webhook refusée par la garde SSRF revient en 400
// avec la raison lisible (et pas en 500 générique), à la création comme à la mise à jour.
func TestAutomationHandler_WebhookURLRefused_Is400WithReason(t *testing.T) {
	_, automationSvc, mux, secretKey := setupAutomationTest(t)
	refused := domain.NewValidationError("webhook node wh: url targets a disallowed address (127.0.0.1): internal/private/link-local destinations are not permitted")

	for _, route := range []string{"create", "update"} {
		t.Run(route, func(t *testing.T) {
			automation := createTestAutomation("auto-123", "workspace-123")
			var body []byte
			if route == "create" {
				automationSvc.EXPECT().Create(gomock.Any(), "workspace-123", gomock.Any()).Return(refused)
				body, _ = json.Marshal(domain.CreateAutomationRequest{WorkspaceID: "workspace-123", Automation: automation})
			} else {
				automationSvc.EXPECT().Update(gomock.Any(), "workspace-123", gomock.Any()).Return(refused)
				body, _ = json.Marshal(domain.UpdateAutomationRequest{WorkspaceID: "workspace-123", Automation: automation})
			}
			req := httptest.NewRequest(http.MethodPost, "/api/automations."+route, bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+createTestToken(t, secretKey, "test-user"))
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "disallowed address")
		})
	}
}

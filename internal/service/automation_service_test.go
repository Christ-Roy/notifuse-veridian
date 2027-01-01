package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newAutomationLifecycleService(t *testing.T) (*AutomationService, *mocks.MockAutomationRepository, *mocks.MockEmailQueueRepository, *mocks.MockWorkspaceRepository, *mocks.MockAuthService, sqlmock.Sqlmock) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	db, sqlMock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	automationRepo := mocks.NewMockAutomationRepository(ctrl)
	queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	auth := mocks.NewMockAuthService(ctrl)
	log := pkgmocks.NewMockLogger(ctrl)
	service := NewAutomationService(automationRepo, auth, log, AutomationLifecycleDependencies{
		WorkspaceRepo:  workspaceRepo,
		EmailQueueRepo: queueRepo,
	})
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-123").Return(db, nil)
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "workspace-123").Return(context.Background(), &domain.User{}, &domain.UserWorkspace{
		WorkspaceID: "workspace-123", Permissions: domain.FullPermissions,
	}, nil)
	return service, automationRepo, queueRepo, workspaceRepo, auth, sqlMock
}

func TestAutomationService_LifecycleQueueIsAtomic(t *testing.T) {
	t.Run("pause atomically pauses queued rows", func(t *testing.T) {
		service, automationRepo, queueRepo, _, _, db := newAutomationLifecycleService(t)
		db.ExpectBegin()
		automation := createTestAutomationService("auto-123", "workspace-123")
		automation.Status = domain.AutomationStatusLive
		automationRepo.EXPECT().GetByIDTx(gomock.Any(), gomock.Any(), "workspace-123", "auto-123").Return(automation, nil)
		automationRepo.EXPECT().DropAutomationTriggerTx(gomock.Any(), gomock.Any(), "workspace-123", "auto-123").Return(nil)
		automationRepo.EXPECT().UpdateTx(gomock.Any(), gomock.Any(), "workspace-123", gomock.Any()).Return(nil)
		queueRepo.EXPECT().PauseBySourceTx(gomock.Any(), gomock.Any(), domain.EmailQueueSourceAutomation, "auto-123").Return(int64(92), nil)
		db.ExpectCommit()

		require.NoError(t, service.Pause(context.Background(), "workspace-123", "auto-123"))
		require.NoError(t, db.ExpectationsWereMet())
	})

	t.Run("activate atomically resumes queued rows", func(t *testing.T) {
		service, automationRepo, queueRepo, _, _, db := newAutomationLifecycleService(t)
		db.ExpectBegin()
		automation := createTestAutomationService("auto-123", "workspace-123")
		automation.Status = domain.AutomationStatusPaused
		automationRepo.EXPECT().GetByIDTx(gomock.Any(), gomock.Any(), "workspace-123", "auto-123").Return(automation, nil)
		automationRepo.EXPECT().UpdateTx(gomock.Any(), gomock.Any(), "workspace-123", gomock.Any()).Return(nil)
		automationRepo.EXPECT().CreateAutomationTriggerTx(gomock.Any(), gomock.Any(), "workspace-123", gomock.Any()).Return(nil)
		queueRepo.EXPECT().ResumeBySourceTx(gomock.Any(), gomock.Any(), domain.EmailQueueSourceAutomation, "auto-123").Return(int64(92), nil)
		db.ExpectCommit()

		require.NoError(t, service.Activate(context.Background(), "workspace-123", "auto-123"))
		require.NoError(t, db.ExpectationsWereMet())
	})

	t.Run("delete atomically deletes queued rows", func(t *testing.T) {
		service, automationRepo, queueRepo, _, _, db := newAutomationLifecycleService(t)
		db.ExpectBegin()
		automationRepo.EXPECT().DeleteTx(gomock.Any(), gomock.Any(), "workspace-123", "auto-123").Return(nil)
		queueRepo.EXPECT().DeleteBySourceTx(gomock.Any(), gomock.Any(), domain.EmailQueueSourceAutomation, "auto-123").Return(int64(92), nil)
		db.ExpectCommit()

		require.NoError(t, service.Delete(context.Background(), "workspace-123", "auto-123"))
		require.NoError(t, db.ExpectationsWereMet())
	})
}

// Helper function to create test automation
func createTestAutomationService(id, workspaceID string) *domain.Automation {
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

// Helper function to create test automation node
func createTestAutomationNodeService(id, automationID string, nodeType domain.NodeType) *domain.AutomationNode {
	now := time.Now().UTC()
	return &domain.AutomationNode{
		ID:           id,
		AutomationID: automationID,
		Type:         nodeType,
		Config: map[string]interface{}{
			"key": "value",
		},
		Position: domain.NodePosition{
			X: 100,
			Y: 200,
		},
		CreatedAt: now,
	}
}

func TestAutomationService_Create(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockAutomationRepository(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	service := NewAutomationService(mockRepo, mockAuthService, mockLogger)

	ctx := context.Background()
	workspaceID := "workspace-123"

	t.Run("successful create", func(t *testing.T) {
		automation := createTestAutomationService("auto-123", workspaceID)

		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().Create(ctx, workspaceID, automation).Return(nil)

		err := service.Create(ctx, workspaceID, automation)
		assert.NoError(t, err)
	})

	t.Run("authentication failure", func(t *testing.T) {
		automation := createTestAutomationService("auto-123", workspaceID)

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, nil, nil, errors.New("auth error"))

		err := service.Create(ctx, workspaceID, automation)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to authenticate")
	})

	t.Run("validation failure", func(t *testing.T) {
		invalidAutomation := &domain.Automation{} // Missing required fields

		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)

		err := service.Create(ctx, workspaceID, invalidAutomation)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "invalid automation")
	})

	t.Run("repository failure", func(t *testing.T) {
		automation := createTestAutomationService("auto-123", workspaceID)

		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().Create(ctx, workspaceID, automation).Return(errors.New("db error"))
		mockLogger.EXPECT().WithField("automation_id", automation.ID).Return(mockLogger)
		mockLogger.EXPECT().Error(gomock.Any())

		err := service.Create(ctx, workspaceID, automation)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to create automation")
	})
}

func TestAutomationService_Get(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockAutomationRepository(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	service := NewAutomationService(mockRepo, mockAuthService, mockLogger)

	ctx := context.Background()
	workspaceID := "workspace-123"
	automationID := "auto-123"

	t.Run("successful get", func(t *testing.T) {
		expectedAutomation := createTestAutomationService(automationID, workspaceID)

		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID, automationID).Return(expectedAutomation, nil)

		result, err := service.Get(ctx, workspaceID, automationID)
		assert.NoError(t, err)
		assert.NotNil(t, result)
		assert.Equal(t, automationID, result.ID)
	})

	t.Run("authentication failure", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, nil, nil, errors.New("auth error"))

		result, err := service.Get(ctx, workspaceID, automationID)
		assert.Error(t, err)
		assert.Nil(t, result)
	})

	t.Run("not found", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID, automationID).Return(nil, errors.New("not found"))

		result, err := service.Get(ctx, workspaceID, automationID)
		assert.Error(t, err)
		assert.Nil(t, result)
	})
}

func TestAutomationService_List(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockAutomationRepository(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	service := NewAutomationService(mockRepo, mockAuthService, mockLogger)

	ctx := context.Background()
	workspaceID := "workspace-123"

	t.Run("successful list", func(t *testing.T) {
		filter := domain.AutomationFilter{Limit: 10, Offset: 0}
		expectedAutomations := []*domain.Automation{
			createTestAutomationService("auto-1", workspaceID),
			createTestAutomationService("auto-2", workspaceID),
		}

		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().List(ctx, workspaceID, filter).Return(expectedAutomations, 2, nil)

		result, count, err := service.List(ctx, workspaceID, filter)
		assert.NoError(t, err)
		assert.Len(t, result, 2)
		assert.Equal(t, 2, count)
	})

	t.Run("authentication failure", func(t *testing.T) {
		filter := domain.AutomationFilter{Limit: 10, Offset: 0}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, nil, nil, errors.New("auth error"))

		result, count, err := service.List(ctx, workspaceID, filter)
		assert.Error(t, err)
		assert.Nil(t, result)
		assert.Equal(t, 0, count)
	})
}

func TestAutomationService_Update(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockAutomationRepository(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	service := NewAutomationService(mockRepo, mockAuthService, mockLogger)

	ctx := context.Background()
	workspaceID := "workspace-123"

	t.Run("successful update with list_id", func(t *testing.T) {
		automation := createTestAutomationService("auto-123", workspaceID)
		automation.Name = "Updated Automation"

		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		// No GetNodes call needed when list_id is set
		mockRepo.EXPECT().Update(ctx, workspaceID, automation).Return(nil)

		err := service.Update(ctx, workspaceID, automation)
		assert.NoError(t, err)
	})

	t.Run("authentication failure", func(t *testing.T) {
		automation := createTestAutomationService("auto-123", workspaceID)

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, nil, nil, errors.New("auth error"))

		err := service.Update(ctx, workspaceID, automation)
		assert.Error(t, err)
	})

	t.Run("validation failure", func(t *testing.T) {
		invalidAutomation := &domain.Automation{ID: "auto-123"}

		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)

		err := service.Update(ctx, workspaceID, invalidAutomation)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "invalid automation")
	})

	t.Run("remove list_id with email nodes - rejected", func(t *testing.T) {
		automation := createTestAutomationService("auto-123", workspaceID)
		automation.ListID = "" // Removing list_id
		automation.Nodes = []*domain.AutomationNode{
			createTestAutomationNodeService("node-1", "auto-123", domain.NodeTypeEmail),
		}
		automation.RootNodeID = "node-1" // Must reference a valid node

		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)

		err := service.Update(ctx, workspaceID, automation)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "cannot remove list_id from automation with email nodes")
	})

	t.Run("remove list_id without email nodes - allowed", func(t *testing.T) {
		automation := createTestAutomationService("auto-123", workspaceID)
		automation.ListID = "" // Removing list_id
		automation.Nodes = []*domain.AutomationNode{
			createTestAutomationNodeService("node-1", "auto-123", domain.NodeTypeDelay),
		}
		automation.RootNodeID = "node-1" // Must reference a valid node

		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, workspaceID, automation).Return(nil)

		err := service.Update(ctx, workspaceID, automation)
		assert.NoError(t, err)
	})
}

func TestAutomationService_Delete(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockAutomationRepository(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	service := NewAutomationService(mockRepo, mockAuthService, mockLogger)

	ctx := context.Background()
	workspaceID := "workspace-123"
	automationID := "auto-123"

	t.Run("successful delete draft automation", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		// Repository handles soft-delete directly (no GetByID needed anymore)
		mockRepo.EXPECT().Delete(ctx, workspaceID, automationID).Return(nil)

		err := service.Delete(ctx, workspaceID, automationID)
		assert.NoError(t, err)
	})

	t.Run("successful delete live automation", func(t *testing.T) {
		// Live automations can now be deleted - repository handles trigger removal
		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().Delete(ctx, workspaceID, automationID).Return(nil)

		err := service.Delete(ctx, workspaceID, automationID)
		assert.NoError(t, err)
	})

	t.Run("authentication failure", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, nil, nil, errors.New("auth error"))

		err := service.Delete(ctx, workspaceID, automationID)
		assert.Error(t, err)
	})

	t.Run("delete repository error", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().Delete(ctx, workspaceID, automationID).Return(errors.New("delete failed"))
		mockLogger.EXPECT().WithField("automation_id", automationID).Return(mockLogger)
		mockLogger.EXPECT().Error(gomock.Any())

		err := service.Delete(ctx, workspaceID, automationID)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to delete automation")
	})
}

func TestAutomationService_Activate(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockAutomationRepository(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	service := NewAutomationService(mockRepo, mockAuthService, mockLogger)

	ctx := context.Background()
	workspaceID := "workspace-123"
	automationID := "auto-123"

	t.Run("successful activate", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		// Mock that automation is in draft status
		existingAutomation := createTestAutomationService(automationID, workspaceID)
		existingAutomation.Status = domain.AutomationStatusDraft

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID, automationID).Return(existingAutomation, nil)
		mockRepo.EXPECT().Update(ctx, workspaceID, gomock.Any()).Return(nil)
		mockRepo.EXPECT().CreateAutomationTrigger(ctx, workspaceID, gomock.Any()).Return(nil)

		err := service.Activate(ctx, workspaceID, automationID)
		assert.NoError(t, err)
	})

	t.Run("already live", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		existingAutomation := createTestAutomationService(automationID, workspaceID)
		existingAutomation.Status = domain.AutomationStatusLive

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID, automationID).Return(existingAutomation, nil)

		err := service.Activate(ctx, workspaceID, automationID)
		assert.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrVeridianAutomationDejaActive)
	})

	t.Run("email nodes with no list_id - rejected", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		existingAutomation := createTestAutomationService(automationID, workspaceID)
		existingAutomation.Status = domain.AutomationStatusDraft
		existingAutomation.ListID = "" // No list_id
		existingAutomation.Nodes = []*domain.AutomationNode{
			createTestAutomationNodeService("node-1", automationID, domain.NodeTypeEmail),
		}
		existingAutomation.RootNodeID = "node-1" // Must reference a valid node

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID, automationID).Return(existingAutomation, nil)

		err := service.Activate(ctx, workspaceID, automationID)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "cannot activate automation with email nodes when list_id is not set")
	})

	t.Run("email nodes with list_id - allowed", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		existingAutomation := createTestAutomationService(automationID, workspaceID)
		existingAutomation.Status = domain.AutomationStatusDraft
		existingAutomation.ListID = "list-123" // Has list_id

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID, automationID).Return(existingAutomation, nil)
		mockRepo.EXPECT().Update(ctx, workspaceID, gomock.Any()).Return(nil)
		mockRepo.EXPECT().CreateAutomationTrigger(ctx, workspaceID, gomock.Any()).Return(nil)

		err := service.Activate(ctx, workspaceID, automationID)
		assert.NoError(t, err)
	})

	t.Run("no email nodes with no list_id - allowed", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		existingAutomation := createTestAutomationService(automationID, workspaceID)
		existingAutomation.Status = domain.AutomationStatusDraft
		existingAutomation.ListID = "" // No list_id
		existingAutomation.Nodes = []*domain.AutomationNode{
			createTestAutomationNodeService("node-1", automationID, domain.NodeTypeDelay),
		}
		existingAutomation.RootNodeID = "node-1" // Must reference a valid node

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID, automationID).Return(existingAutomation, nil)
		mockRepo.EXPECT().Update(ctx, workspaceID, gomock.Any()).Return(nil)
		mockRepo.EXPECT().CreateAutomationTrigger(ctx, workspaceID, gomock.Any()).Return(nil)

		err := service.Activate(ctx, workspaceID, automationID)
		assert.NoError(t, err)
	})
}

func TestAutomationService_Pause(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockAutomationRepository(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	service := NewAutomationService(mockRepo, mockAuthService, mockLogger)

	ctx := context.Background()
	workspaceID := "workspace-123"
	automationID := "auto-123"

	t.Run("successful pause", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		// Mock that automation is in live status
		existingAutomation := createTestAutomationService(automationID, workspaceID)
		existingAutomation.Status = domain.AutomationStatusLive

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID, automationID).Return(existingAutomation, nil)
		mockRepo.EXPECT().DropAutomationTrigger(ctx, workspaceID, automationID).Return(nil)
		mockRepo.EXPECT().Update(ctx, workspaceID, gomock.Any()).Return(nil)

		err := service.Pause(ctx, workspaceID, automationID)
		assert.NoError(t, err)
	})

	t.Run("not live", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		existingAutomation := createTestAutomationService(automationID, workspaceID)
		existingAutomation.Status = domain.AutomationStatusDraft

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID, automationID).Return(existingAutomation, nil)

		err := service.Pause(ctx, workspaceID, automationID)
		assert.ErrorIs(t, err, domain.ErrVeridianAutomationPasActive)
	})

	t.Run("already paused", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{UserID: "user-123", WorkspaceID: workspaceID, Role: "admin", Permissions: domain.FullPermissions}
		enPause := createTestAutomationService(automationID, workspaceID)
		enPause.Status = domain.AutomationStatusPaused

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID, automationID).Return(enPause, nil)

		assert.ErrorIs(t, service.Pause(ctx, workspaceID, automationID), domain.ErrVeridianAutomationDejaEnPause)
	})
}

func TestAutomationService_GetContactNodeExecutions(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockAutomationRepository(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	service := NewAutomationService(mockRepo, mockAuthService, mockLogger)

	ctx := context.Background()
	workspaceID := "workspace-123"
	automationID := "auto-123"
	email := "test@example.com"

	t.Run("successful get contact node executions", func(t *testing.T) {
		contactAutomation := &domain.ContactAutomation{
			ID:           "ca-123",
			AutomationID: automationID,
			ContactEmail: email,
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

		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetContactAutomationByEmail(ctx, workspaceID, automationID, email).Return(contactAutomation, nil)
		mockRepo.EXPECT().GetNodeExecutions(ctx, workspaceID, "ca-123").Return(nodeExecutions, nil)

		ca, entries, err := service.GetContactNodeExecutions(ctx, workspaceID, automationID, email)
		assert.NoError(t, err)
		assert.NotNil(t, ca)
		assert.Equal(t, email, ca.ContactEmail)
		assert.Len(t, entries, 1)
	})

	t.Run("authentication failure", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, nil, nil, errors.New("auth error"))

		ca, entries, err := service.GetContactNodeExecutions(ctx, workspaceID, automationID, email)
		assert.Error(t, err)
		assert.Nil(t, ca)
		assert.Nil(t, entries)
	})

	t.Run("contact automation not found", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{
			UserID:      "user-123",
			WorkspaceID: workspaceID,
			Role:        "admin",
			Permissions: domain.FullPermissions,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetContactAutomationByEmail(ctx, workspaceID, automationID, email).Return(nil, fmt.Errorf("contact automation not found for email: %s", email))

		ca, entries, err := service.GetContactNodeExecutions(ctx, workspaceID, automationID, email)
		var absent *domain.ErrNotFound
		assert.ErrorAs(t, err, &absent, "l'absence se distingue d'une panne")
		assert.Nil(t, ca)
		assert.Nil(t, entries)
	})
}

// TestAutomationService_ExitContact couvre /api/automations.exitContact
// (Veridian 2026-10-03) : sortir UN SEUL contact, sans toucher les autres,
// ni les automations.delete (tout le monde) ni enroll (refuse un actif) ne
// le permettaient.
func TestAutomationService_ExitContact(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockAutomationRepository(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	service := NewAutomationService(mockRepo, mockAuthService, mockLogger)

	ctx := context.Background()
	workspaceID := "workspace-123"
	automationID := "auto-123"
	email := "test@example.com"
	userWorkspace := &domain.UserWorkspace{WorkspaceID: workspaceID, Permissions: domain.FullPermissions}

	t.Run("exits an active contact by automation_id+email, default reason manual", func(t *testing.T) {
		ca := &domain.ContactAutomation{
			ID: "ca-123", AutomationID: automationID, ContactEmail: email,
			Status: domain.ContactAutomationStatusActive,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetContactAutomationByEmail(ctx, workspaceID, automationID, email).Return(ca, nil)
		mockRepo.EXPECT().UpdateContactAutomation(ctx, workspaceID, gomock.Any()).DoAndReturn(
			func(_ context.Context, _ string, updated *domain.ContactAutomation) error {
				assert.Equal(t, domain.ContactAutomationStatusExited, updated.Status)
				require.NotNil(t, updated.ExitReason)
				assert.Equal(t, "manual", *updated.ExitReason)
				return nil
			})
		// Mission 2026-10-04 (audit backend) : la sortie manuelle doit compter
		// comme une sortie automatique.
		mockRepo.EXPECT().IncrementAutomationStat(ctx, workspaceID, automationID, "exited").Return(nil)

		out, err := service.ExitContact(ctx, workspaceID, automationID, email, "", "")
		require.NoError(t, err)
		assert.Equal(t, domain.ContactAutomationStatusExited, out.Status)
	})

	t.Run("resolves by contact_automation_id and honors a custom reason", func(t *testing.T) {
		ca := &domain.ContactAutomation{
			ID: "ca-999", AutomationID: automationID, ContactEmail: email,
			Status: domain.ContactAutomationStatusActive,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetContactAutomation(ctx, workspaceID, "ca-999").Return(ca, nil)
		mockRepo.EXPECT().UpdateContactAutomation(ctx, workspaceID, gomock.Any()).DoAndReturn(
			func(_ context.Context, _ string, updated *domain.ContactAutomation) error {
				require.NotNil(t, updated.ExitReason)
				assert.Equal(t, "stuck on gated node", *updated.ExitReason)
				return nil
			})
		mockRepo.EXPECT().IncrementAutomationStat(ctx, workspaceID, automationID, "exited").Return(nil)

		out, err := service.ExitContact(ctx, workspaceID, "", "", "ca-999", "stuck on gated node")
		require.NoError(t, err)
		assert.Equal(t, domain.ContactAutomationStatusExited, out.Status)
	})

	t.Run("idempotent: already exited is a no-op, not an error", func(t *testing.T) {
		reason := "completed"
		ca := &domain.ContactAutomation{
			ID: "ca-123", AutomationID: automationID, ContactEmail: email,
			Status: domain.ContactAutomationStatusExited, ExitReason: &reason,
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetContactAutomationByEmail(ctx, workspaceID, automationID, email).Return(ca, nil)
		// Pas d'UpdateContactAutomation attendu : no-op.

		out, err := service.ExitContact(ctx, workspaceID, automationID, email, "", "")
		require.NoError(t, err)
		assert.Equal(t, "completed", *out.ExitReason)
	})

	t.Run("authentication failure", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, nil, nil, errors.New("auth error"))

		out, err := service.ExitContact(ctx, workspaceID, automationID, email, "", "")
		assert.Error(t, err)
		assert.Nil(t, out)
	})

	t.Run("contact absent : erreur typee, une panne de base reste une panne", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil).Times(2)
		mockRepo.EXPECT().GetContactAutomationByEmail(gomock.Any(), workspaceID, automationID, email).Return(nil, errors.New("contact automation not found for email: "+email))
		_, err := service.ExitContact(ctx, workspaceID, automationID, email, "", "")
		var absent *domain.ErrNotFound
		assert.True(t, errors.As(err, &absent))

		mockRepo.EXPECT().GetContactAutomationByEmail(gomock.Any(), workspaceID, automationID, email).Return(nil, errors.New("failed to get contact automation by email: connection refused"))
		_, err = service.ExitContact(ctx, workspaceID, automationID, email, "", "")
		assert.Error(t, err)
		absent = nil
		assert.False(t, errors.As(err, &absent))
	})

	t.Run("neither contact_automation_id nor automation_id+email is an error", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)

		out, err := service.ExitContact(ctx, workspaceID, "", "", "", "")
		assert.Error(t, err)
		assert.Nil(t, out)
	})
}

// TestAutomationService_ResetContact couvre /api/automations.resetContact
// (Veridian 2026-10-03) : remet UN contact au nœud de départ SANS effacer
// l'historique des messages (node_execution/message_history intacts).
func TestAutomationService_ResetContact(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockAutomationRepository(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	service := NewAutomationService(mockRepo, mockAuthService, mockLogger)

	ctx := context.Background()
	workspaceID := "workspace-123"
	automationID := "auto-123"
	email := "test@example.com"
	userWorkspace := &domain.UserWorkspace{WorkspaceID: workspaceID, Permissions: domain.FullPermissions}

	t.Run("resets an exited contact back to the root node", func(t *testing.T) {
		exitReason := "manual"
		currentNode := "node-stuck-3"
		lastErr := "smtp timeout"
		ca := &domain.ContactAutomation{
			ID: "ca-123", AutomationID: automationID, ContactEmail: email,
			Status: domain.ContactAutomationStatusExited, ExitReason: &exitReason,
			CurrentNodeID: &currentNode, RetryCount: 4, LastError: &lastErr,
		}
		automation := createTestAutomationService(automationID, workspaceID)
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetContactAutomationByEmail(ctx, workspaceID, automationID, email).Return(ca, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID, automationID).Return(automation, nil)
		mockRepo.EXPECT().UpdateContactAutomation(ctx, workspaceID, gomock.Any()).DoAndReturn(
			func(_ context.Context, _ string, updated *domain.ContactAutomation) error {
				require.NotNil(t, updated.CurrentNodeID)
				assert.Equal(t, automation.RootNodeID, *updated.CurrentNodeID)
				assert.Equal(t, domain.ContactAutomationStatusActive, updated.Status)
				assert.Nil(t, updated.ExitReason)
				assert.Equal(t, 0, updated.RetryCount)
				assert.Nil(t, updated.LastError)
				require.NotNil(t, updated.ScheduledAt)
				return nil
			})
		// Mission 2026-10-04 (audit backend) : ca.Status etait "exited" avant
		// reset -- le compteur "exited" doit redescendre pour eviter le double
		// comptage a la prochaine sortie de ce meme contact.
		mockRepo.EXPECT().DecrementAutomationStat(ctx, workspaceID, automationID, "exited").Return(nil)

		out, err := service.ResetContact(ctx, workspaceID, automationID, email, "")
		require.NoError(t, err)
		assert.Equal(t, domain.ContactAutomationStatusActive, out.Status)
		assert.Equal(t, automation.RootNodeID, *out.CurrentNodeID)
	})

	t.Run("automation without root node is an error", func(t *testing.T) {
		ca := &domain.ContactAutomation{ID: "ca-123", AutomationID: automationID, ContactEmail: email}
		automation := createTestAutomationService(automationID, workspaceID)
		automation.RootNodeID = ""
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, &domain.User{}, userWorkspace, nil)
		mockRepo.EXPECT().GetContactAutomationByEmail(ctx, workspaceID, automationID, email).Return(ca, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID, automationID).Return(automation, nil)

		out, err := service.ResetContact(ctx, workspaceID, automationID, email, "")
		assert.Error(t, err)
		assert.Nil(t, out)
	})

	t.Run("authentication failure", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), workspaceID).Return(ctx, nil, nil, errors.New("auth error"))

		out, err := service.ResetContact(ctx, workspaceID, automationID, email, "")
		assert.Error(t, err)
		assert.Nil(t, out)
	})
}

// Lot 0 (fiche 61) : l'état persisté n'est relu que s'il y a un nœud webhook,
// et une erreur de lecture bloque l'écriture (pas de secret écrasé à l'aveugle).
func TestAutomationService_Update_WebhookNodesReadPersistedState(t *testing.T) {
	t.Run("sans nœud webhook: pas de relecture", func(t *testing.T) {
		svc, repo := newSecretAutomationService(t)
		repo.EXPECT().Update(gomock.Any(), "ws1", gomock.Any()).Return(nil)
		a := createTestAutomationService("auto-1", "ws1")
		require.NoError(t, svc.Update(context.Background(), "ws1", a))
	})
	t.Run("lecture en échec: Update jamais appelé", func(t *testing.T) {
		svc, repo := newSecretAutomationService(t)
		repo.EXPECT().GetByID(gomock.Any(), "ws1", "auto-1").Return(nil, errors.New("db down"))
		a := automationWithWebhook(map[string]interface{}{"url": "https://h.example.com/x", "secret": "s"})
		require.Error(t, svc.Update(context.Background(), "ws1", a))
	})
}

// Lot 0 (fiche 61) : une URL de webhook refusée est une erreur de validation
// (400 côté API avec la raison), sur Create comme sur Update, sans écriture en base.
func TestAutomationService_WebhookURLRefused_IsValidationError(t *testing.T) {
	for _, op := range []string{"create", "update"} {
		t.Run(op, func(t *testing.T) {
			svc, _ := newSecretAutomationService(t) // aucune attente sur le repo : toute écriture ferait échouer le test
			a := automationWithWebhook(map[string]interface{}{"url": "https://169.254.169.254/latest/meta-data/"})
			var err error
			if op == "create" {
				err = svc.Create(context.Background(), "ws1", a)
			} else {
				err = svc.Update(context.Background(), "ws1", a)
			}
			var verr domain.ValidationError
			require.ErrorAs(t, err, &verr)
			assert.Contains(t, verr.Message, "169.254.169.254")
		})
	}
}

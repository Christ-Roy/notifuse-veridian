package service

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/crypto"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
)

type emailIntegrationLifecycleRepoStub struct {
	err            error
	callbackCalled bool
	workspaceID    string
	integrationID  string
	wakeCalls      int
	wakeErr        error
}

func (s *emailIntegrationLifecycleRepoStub) WithIntegrationQueueIdle(_ context.Context, workspaceID, integrationID string, fn func() error) error {
	s.workspaceID = workspaceID
	s.integrationID = integrationID
	if s.err != nil {
		return s.err
	}
	s.callbackCalled = true
	return fn()
}

func (s *emailIntegrationLifecycleRepoStub) WakePendingByIntegration(_ context.Context, workspaceID, integrationID string) (int64, error) {
	s.workspaceID = workspaceID
	s.integrationID = integrationID
	s.wakeCalls++
	return 3, s.wakeErr
}

func TestWorkspaceService_ListWorkspaces(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)
	ctx := context.Background()
	user := &domain.User{ID: "test-user"}

	t.Run("successful list with workspaces", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(user, nil)
		mockRepo.EXPECT().GetUserWorkspaces(ctx, user.ID).Return([]*domain.UserWorkspace{
			{WorkspaceID: "1"},
			{WorkspaceID: "2"},
		}, nil)
		mockRepo.EXPECT().GetByID(ctx, "1").Return(&domain.Workspace{ID: "1"}, nil)
		mockRepo.EXPECT().GetByID(ctx, "2").Return(&domain.Workspace{ID: "2"}, nil)

		workspaces, err := service.ListWorkspaces(ctx)
		assert.NoError(t, err)
		assert.Len(t, workspaces, 2)
	})

	t.Run("authentication error", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(nil, errors.New("auth error"))

		workspaces, err := service.ListWorkspaces(ctx)
		assert.Error(t, err)
		assert.Nil(t, workspaces)
	})

	t.Run("get user workspaces error", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(user, nil)
		mockRepo.EXPECT().GetUserWorkspaces(ctx, user.ID).Return(nil, errors.New("repo error"))
		mockLogger.EXPECT().WithField("user_id", user.ID).Return(mockLogger)
		mockLogger.EXPECT().WithField("error", "repo error").Return(mockLogger)
		mockLogger.EXPECT().Error("Failed to get user workspaces")

		workspaces, err := service.ListWorkspaces(ctx)
		assert.Error(t, err)
		assert.Nil(t, workspaces)
	})

	t.Run("get workspace by ID error", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(user, nil)
		mockRepo.EXPECT().GetUserWorkspaces(ctx, user.ID).Return([]*domain.UserWorkspace{
			{WorkspaceID: "1"},
		}, nil)
		mockRepo.EXPECT().GetByID(ctx, "1").Return(nil, errors.New("repo error"))
		mockLogger.EXPECT().WithField("workspace_id", "1").Return(mockLogger)
		mockLogger.EXPECT().WithField("user_id", user.ID).Return(mockLogger)
		mockLogger.EXPECT().WithField("error", "repo error").Return(mockLogger)
		mockLogger.EXPECT().Error("Failed to get workspace by ID")

		workspaces, err := service.ListWorkspaces(ctx)
		assert.Error(t, err)
		assert.Nil(t, workspaces)
	})

	t.Run("no workspaces", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(user, nil)
		mockRepo.EXPECT().GetUserWorkspaces(ctx, user.ID).Return([]*domain.UserWorkspace{}, nil)

		workspaces, err := service.ListWorkspaces(ctx)
		assert.NoError(t, err)
		assert.Empty(t, workspaces)
	})
}

func TestWorkspaceService_DeleteIntegration_BlocksActiveEmailQueue(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	service := NewWorkspaceService(
		mockRepo,
		mocks.NewMockUserRepository(ctrl),
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mocks.NewMockUserServiceInterface(ctrl),
		mockAuthService,
		pkgmocks.NewMockMailer(ctrl),
		&config.Config{RootEmail: "test@example.com"},
		mocks.NewMockContactService(ctrl),
		mocks.NewMockListService(ctrl),
		mocks.NewMockContactListService(ctrl),
		mocks.NewMockTemplateService(ctrl),
		mocks.NewMockWebhookRegistrationService(ctrl),
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)
	guard := &emailIntegrationLifecycleRepoStub{err: fmt.Errorf("%w: integration_id=profile-1", domain.ErrEmailIntegrationQueueActive)}
	service.SetEmailIntegrationLifecycleRepository(guard)

	ctx := context.Background()
	user := &domain.User{ID: "owner-1"}
	workspace := &domain.Workspace{
		ID: "workspace-a",
		Integrations: []domain.Integration{{
			ID: "profile-1", Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP},
		}},
	}
	mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, "workspace-a").Return(ctx, user, nil, nil)
	mockRepo.EXPECT().GetUserWorkspace(ctx, user.ID, "workspace-a").Return(&domain.UserWorkspace{Role: "owner"}, nil)
	mockRepo.EXPECT().GetByID(ctx, "workspace-a").Return(workspace, nil)
	mockLogger.EXPECT().WithField("workspace_id", "workspace-a").Return(mockLogger)
	mockLogger.EXPECT().WithField("integration_id", "profile-1").Return(mockLogger)
	mockLogger.EXPECT().Warn("Email integration deletion blocked by active queue entries")

	err := service.DeleteIntegration(ctx, "workspace-a", "profile-1")
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrEmailIntegrationQueueActive)
	assert.Equal(t, "workspace-a", guard.workspaceID)
	assert.Equal(t, "profile-1", guard.integrationID)
	assert.False(t, guard.callbackCalled)
	require.Len(t, workspace.Integrations, 1, "blocked deletion must not mutate or remap the workspace")
}

func TestWorkspaceService_GetWorkspace(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{Environment: "development"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)

	// Setup common logger expectations
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

	ctx := context.Background()
	workspaceID := "testworkspace"
	userID := "testuser"

	t.Run("successful get", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Test Workspace",
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)

		workspace, err := service.GetWorkspace(ctx, workspaceID)
		require.NoError(t, err)
		assert.Equal(t, expectedWorkspace, workspace)
	})

	t.Run("workspace not found", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(nil, assert.AnError)

		workspace, err := service.GetWorkspace(ctx, workspaceID)
		require.Error(t, err)
		assert.Nil(t, workspace)
		assert.Equal(t, assert.AnError, err)
	})

	t.Run("error getting workspace by ID", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(nil, assert.AnError)

		workspace, err := service.GetWorkspace(ctx, workspaceID)
		require.Error(t, err)
		assert.Nil(t, workspace)
		assert.Equal(t, assert.AnError, err)
	})

	t.Run("system call bypasses authentication", func(t *testing.T) {
		expectedWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Test Workspace",
		}

		// Create a system context that should bypass authentication
		systemCtx := context.WithValue(ctx, domain.SystemCallKey, true)

		// No auth service call expected since this is a system call
		mockRepo.EXPECT().GetByID(systemCtx, workspaceID).Return(expectedWorkspace, nil)

		workspace, err := service.GetWorkspace(systemCtx, workspaceID)
		require.NoError(t, err)
		assert.Equal(t, expectedWorkspace, workspace)
	})
}

func TestWorkspaceService_CreateWorkspace(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockTaskRepo := mocks.NewMockTaskRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mockTaskRepo,
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)

	// Setup common logger expectations
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	ctx := context.Background()
	workspaceID := "testworkspace"

	t.Run("successful creation", func(t *testing.T) {
		expectedUser := &domain.User{
			ID:    "testowner",
			Email: "test@example.com",
			Name:  "Test User",
		}

		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(expectedUser, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(nil, nil)
		mockRepo.EXPECT().Create(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			// Instead of expecting an exact value, verify it's not empty and has expected format
			assert.NotEmpty(t, workspace.Settings.SecretKey, "Secret key should not be empty")
			assert.Equal(t, 64, len(workspace.Settings.SecretKey), "Secret key should be 64 hex characters (32 bytes)")
			// Verify hex encoding
			_, err := hex.DecodeString(workspace.Settings.SecretKey)
			assert.NoError(t, err, "Secret key should be valid hex")
			return nil
		})
		mockRepo.EXPECT().AddUserToWorkspace(ctx, gomock.Any()).Return(nil)
		mockUserService.EXPECT().GetUserByID(ctx, expectedUser.ID).Return(expectedUser, nil)
		mockContactService.EXPECT().UpsertContact(ctx, workspaceID, gomock.Any()).Return(domain.UpsertContactOperation{Action: domain.UpsertContactOperationCreate})

		mockListService.EXPECT().CreateList(ctx, workspaceID, gomock.Any()).Return(nil)
		mockListService.EXPECT().SubscribeToLists(ctx, &domain.SubscribeToListsRequest{
			WorkspaceID: workspaceID,
			Contact: domain.Contact{
				Email: expectedUser.Email,
			},
			ListIDs: []string{"test"},
		}, true).Return(nil)

		// Expect EnsureContactSegmentQueueProcessingTask to be called
		mockTaskRepo.EXPECT().List(ctx, workspaceID, gomock.Any()).Return([]*domain.Task{}, 0, nil).AnyTimes()
		mockTaskRepo.EXPECT().Create(ctx, workspaceID, gomock.Any()).Return(nil).AnyTimes()

		workspace, err := service.CreateWorkspace(ctx, workspaceID, "Test Workspace", "https://example.com", "https://example.com/logo.png", "https://example.com/cover.png", "UTC", domain.FileManagerSettings{
			Endpoint:  "https://s3.amazonaws.com",
			Bucket:    "my-bucket",
			AccessKey: "AKIAIOSFODNN7EXAMPLE",
		}, "en", []string{"en"})
		require.NoError(t, err)
		assert.Equal(t, workspaceID, workspace.ID)
		assert.Equal(t, "Test Workspace", workspace.Name)

		// Verify the structure of settings but don't check the exact SecretKey value
		assert.Equal(t, "https://example.com", workspace.Settings.WebsiteURL)
		assert.Equal(t, "https://example.com/logo.png", workspace.Settings.LogoURL)
		assert.Equal(t, "https://example.com/cover.png", workspace.Settings.CoverURL)
		assert.Equal(t, "UTC", workspace.Settings.Timezone)

		// Verify language defaults
		assert.Equal(t, "en", workspace.Settings.DefaultLanguage)
		assert.Equal(t, []string{"en"}, workspace.Settings.Languages)

		// Verify SecretKey format but not exact value
		assert.NotEmpty(t, workspace.Settings.SecretKey)
		assert.Equal(t, 64, len(workspace.Settings.SecretKey))
		_, err = hex.DecodeString(workspace.Settings.SecretKey)
		assert.NoError(t, err, "Secret key should be valid hex")
	})

	t.Run("validation error", func(t *testing.T) {
		expectedUser := &domain.User{
			ID:    "testowner",
			Email: "test@example.com",
			Name:  "Test User",
		}

		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(expectedUser, nil)
		// No need to mock GetByID here as the validation fails before that check

		// Invalid timezone
		workspace, err := service.CreateWorkspace(ctx, workspaceID, "Test Workspace", "https://example.com", "https://example.com/logo.png", "https://example.com/cover.png", "INVALID_TIMEZONE", domain.FileManagerSettings{
			Endpoint:  "https://s3.amazonaws.com",
			Bucket:    "my-bucket",
			AccessKey: "AKIAIOSFODNN7EXAMPLE",
		}, "en", []string{"en"})
		require.Error(t, err)
		assert.Nil(t, workspace)
		assert.Contains(t, err.Error(), "invalid timezone: INVALID_TIMEZONE")
	})

	t.Run("repository error", func(t *testing.T) {
		expectedUser := &domain.User{
			ID:    "testowner",
			Email: "test@example.com",
			Name:  "Test User",
		}

		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(expectedUser, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(nil, nil)
		mockRepo.EXPECT().Create(ctx, gomock.Any()).Return(assert.AnError)

		workspace, err := service.CreateWorkspace(ctx, workspaceID, "Test Workspace", "https://example.com", "https://example.com/logo.png", "https://example.com/cover.png", "UTC", domain.FileManagerSettings{
			Endpoint:  "https://s3.amazonaws.com",
			Bucket:    "my-bucket",
			AccessKey: "AKIAIOSFODNN7EXAMPLE",
		}, "en", []string{"en"})
		require.Error(t, err)
		assert.Nil(t, workspace)
		assert.Equal(t, assert.AnError, err)
	})

	t.Run("add user error", func(t *testing.T) {
		expectedUser := &domain.User{
			ID:    "testowner",
			Email: "test@example.com",
			Name:  "Test User",
		}

		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(expectedUser, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(nil, nil)
		mockRepo.EXPECT().Create(ctx, gomock.Any()).Return(nil)
		mockRepo.EXPECT().AddUserToWorkspace(ctx, gomock.Any()).Return(assert.AnError)

		workspace, err := service.CreateWorkspace(ctx, workspaceID, "Test Workspace", "https://example.com", "https://example.com/logo.png", "https://example.com/cover.png", "UTC", domain.FileManagerSettings{
			Endpoint:  "https://s3.amazonaws.com",
			Bucket:    "my-bucket",
			AccessKey: "AKIAIOSFODNN7EXAMPLE",
		}, "en", []string{"en"})
		require.Error(t, err)
		assert.Nil(t, workspace)
		assert.Equal(t, assert.AnError, err)
	})

	t.Run("get user error", func(t *testing.T) {
		expectedUser := &domain.User{
			ID:    "testowner",
			Email: "test@example.com",
			Name:  "Test User",
		}

		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(expectedUser, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(nil, nil)
		mockRepo.EXPECT().Create(ctx, gomock.Any()).Return(nil)
		mockRepo.EXPECT().AddUserToWorkspace(ctx, gomock.Any()).Return(nil)
		mockUserService.EXPECT().GetUserByID(ctx, expectedUser.ID).Return(nil, assert.AnError)

		workspace, err := service.CreateWorkspace(ctx, workspaceID, "Test Workspace", "https://example.com", "https://example.com/logo.png", "https://example.com/cover.png", "UTC", domain.FileManagerSettings{
			Endpoint:  "https://s3.amazonaws.com",
			Bucket:    "my-bucket",
			AccessKey: "AKIAIOSFODNN7EXAMPLE",
		}, "en", []string{"en"})
		require.Error(t, err)
		assert.Nil(t, workspace)
		assert.Equal(t, assert.AnError, err)
	})

	t.Run("upsert contact error", func(t *testing.T) {
		expectedUser := &domain.User{
			ID:    "testowner",
			Email: "test@example.com",
			Name:  "Test User",
		}

		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(expectedUser, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(nil, nil)
		mockRepo.EXPECT().Create(ctx, gomock.Any()).Return(nil)
		mockRepo.EXPECT().AddUserToWorkspace(ctx, gomock.Any()).Return(nil)
		mockUserService.EXPECT().GetUserByID(ctx, expectedUser.ID).Return(expectedUser, nil)
		mockContactService.EXPECT().UpsertContact(ctx, workspaceID, gomock.Any()).Return(domain.UpsertContactOperation{
			Action: domain.UpsertContactOperationError,
			Error:  "failed to upsert contact",
		})

		workspace, err := service.CreateWorkspace(ctx, workspaceID, "Test Workspace", "https://example.com", "https://example.com/logo.png", "https://example.com/cover.png", "UTC", domain.FileManagerSettings{
			Endpoint:  "https://s3.amazonaws.com",
			Bucket:    "my-bucket",
			AccessKey: "AKIAIOSFODNN7EXAMPLE",
		}, "en", []string{"en"})
		require.Error(t, err)
		assert.Nil(t, workspace)
		assert.Contains(t, err.Error(), "failed to upsert contact")
	})

	t.Run("template creation error still allows workspace creation", func(t *testing.T) {
		expectedUser := &domain.User{
			ID:    "testowner",
			Email: "test@example.com",
			Name:  "Test User",
		}

		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(expectedUser, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(nil, nil)
		mockRepo.EXPECT().Create(ctx, gomock.Any()).Return(nil)
		mockRepo.EXPECT().AddUserToWorkspace(ctx, gomock.Any()).Return(nil)
		mockUserService.EXPECT().GetUserByID(ctx, expectedUser.ID).Return(expectedUser, nil)
		mockContactService.EXPECT().UpsertContact(ctx, workspaceID, gomock.Any()).Return(domain.UpsertContactOperation{Action: domain.UpsertContactOperationCreate})

		// Simulate template creation error for all four templates
		mockTemplateService.EXPECT().CreateTemplate(ctx, workspaceID, gomock.Any()).Return(errors.New("template creation failed")).AnyTimes()

		mockListService.EXPECT().CreateList(ctx, workspaceID, gomock.Any()).Return(nil)
		mockListService.EXPECT().SubscribeToLists(ctx, &domain.SubscribeToListsRequest{
			WorkspaceID: workspaceID,
			Contact: domain.Contact{
				Email: expectedUser.Email,
			},
			ListIDs: []string{"test"},
		}, true).Return(nil)

		workspace, err := service.CreateWorkspace(ctx, workspaceID, "Test Workspace", "https://example.com", "https://example.com/logo.png", "https://example.com/cover.png", "UTC", domain.FileManagerSettings{
			Endpoint:  "https://s3.amazonaws.com",
			Bucket:    "my-bucket",
			AccessKey: "AKIAIOSFODNN7EXAMPLE",
		}, "en", []string{"en"})

		// Should still succeed despite template error
		require.NoError(t, err)
		assert.Equal(t, workspaceID, workspace.ID)
	})

	t.Run("workspace already exists", func(t *testing.T) {
		expectedUser := &domain.User{
			ID:    "testowner",
			Email: "test@example.com",
			Name:  "Test User",
		}

		existingWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Test Workspace",
		}

		mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(expectedUser, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(existingWorkspace, nil)

		workspace, err := service.CreateWorkspace(ctx, workspaceID, "Test Workspace", "https://example.com", "https://example.com/logo.png", "https://example.com/cover.png", "UTC", domain.FileManagerSettings{
			Endpoint:  "https://s3.amazonaws.com",
			Bucket:    "my-bucket",
			AccessKey: "AKIAIOSFODNN7EXAMPLE",
		}, "en", []string{"en"})
		require.Error(t, err)
		assert.Nil(t, workspace)
		assert.Contains(t, err.Error(), "workspace already exists")
	})
}

func TestWorkspaceService_CreateWorkspace_CustomLanguageSettings(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)
	mockTaskRepo := mocks.NewMockTaskRepository(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mockTaskRepo,
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)

	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	ctx := context.Background()
	workspaceID := "testworkspace"

	expectedUser := &domain.User{
		ID:    "testowner",
		Email: "test@example.com",
		Name:  "Test User",
	}

	mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(expectedUser, nil)
	mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(nil, nil)
	mockRepo.EXPECT().Create(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
		assert.Equal(t, "fr", workspace.Settings.DefaultLanguage)
		assert.Equal(t, []string{"fr", "en"}, workspace.Settings.Languages)
		return nil
	})
	mockRepo.EXPECT().AddUserToWorkspace(ctx, gomock.Any()).Return(nil)
	mockUserService.EXPECT().GetUserByID(ctx, expectedUser.ID).Return(expectedUser, nil)
	mockContactService.EXPECT().UpsertContact(ctx, workspaceID, gomock.Any()).Return(domain.UpsertContactOperation{Action: domain.UpsertContactOperationCreate})
	mockListService.EXPECT().CreateList(ctx, workspaceID, gomock.Any()).Return(nil)
	mockListService.EXPECT().SubscribeToLists(ctx, gomock.Any(), true).Return(nil)
	mockTaskRepo.EXPECT().List(ctx, workspaceID, gomock.Any()).Return([]*domain.Task{}, 0, nil).AnyTimes()
	mockTaskRepo.EXPECT().Create(ctx, workspaceID, gomock.Any()).Return(nil).AnyTimes()

	workspace, err := service.CreateWorkspace(ctx, workspaceID, "Test Workspace", "https://example.com", "https://example.com/logo.png", "https://example.com/cover.png", "UTC", domain.FileManagerSettings{
		Endpoint:  "https://s3.amazonaws.com",
		Bucket:    "my-bucket",
		AccessKey: "AKIAIOSFODNN7EXAMPLE",
	}, "fr", []string{"fr", "en"})
	require.NoError(t, err)
	assert.Equal(t, "fr", workspace.Settings.DefaultLanguage)
	assert.Equal(t, []string{"fr", "en"}, workspace.Settings.Languages)
}

func TestWorkspaceService_CreateWorkspace_DefaultLanguageNotInList(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)
	mockTaskRepo := mocks.NewMockTaskRepository(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mockTaskRepo,
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)

	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	ctx := context.Background()
	workspaceID := "testworkspace"

	expectedUser := &domain.User{
		ID:    "testowner",
		Email: "test@example.com",
		Name:  "Test User",
	}

	mockAuthService.EXPECT().AuthenticateUserFromContext(ctx).Return(expectedUser, nil)

	// Pass defaultLanguage="fr" but languages=["en"] — validation should reject this
	_, err := service.CreateWorkspace(ctx, workspaceID, "Test Workspace", "https://example.com", "https://example.com/logo.png", "https://example.com/cover.png", "UTC", domain.FileManagerSettings{
		Endpoint:  "https://s3.amazonaws.com",
		Bucket:    "my-bucket",
		AccessKey: "AKIAIOSFODNN7EXAMPLE",
	}, "fr", []string{"en"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "default language fr must be in the languages list")
}

func TestWorkspaceService_UpdateWorkspace(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)

	// Setup common logger expectations
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

	ctx := context.Background()
	workspaceID := "testworkspace"
	userID := "testuser"

	t.Run("successful update", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		settings := domain.WorkspaceSettings{
			WebsiteURL:      "https://example.com",
			LogoURL:         "https://example.com/logo.png",
			CoverURL:        "https://example.com/cover.png",
			Timezone:        "UTC",
			DefaultLanguage: "en",
			Languages:       []string{"en"},
			FileManager: domain.FileManagerSettings{
				Endpoint:  "https://s3.amazonaws.com",
				Bucket:    "my-bucket",
				AccessKey: "AKIAIOSFODNN7EXAMPLE",
			},
		}

		existingWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Original Workspace Name",
			Settings: domain.WorkspaceSettings{
				WebsiteURL: "https://old-example.com",
			},
			CreatedAt: time.Now().Add(-24 * time.Hour), // Created a day ago
			UpdatedAt: time.Now().Add(-24 * time.Hour),
		}

		expectedWorkspace := &domain.Workspace{
			ID:        workspaceID,
			Name:      "Updated Workspace",
			Settings:  settings,
			CreatedAt: existingWorkspace.CreatedAt,
			UpdatedAt: time.Now(),
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(existingWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).Return(nil)

		workspace, err := service.UpdateWorkspace(ctx, workspaceID, "Updated Workspace", settings)
		require.NoError(t, err)
		assert.Equal(t, expectedWorkspace.ID, workspace.ID)
		assert.Equal(t, expectedWorkspace.Name, workspace.Name)
		assert.Equal(t, expectedWorkspace.Settings, workspace.Settings)
	})

	t.Run("global sending policy wakes every email profile", func(t *testing.T) {
		policyQueue := &emailIntegrationLifecycleRepoStub{}
		service.SetEmailIntegrationLifecycleRepository(policyQueue)
		settings := domain.WorkspaceSettings{
			Timezone:        "UTC",
			DefaultLanguage: "en",
			Languages:       []string{"en"},
			VeridianSendingWindow: &domain.VeridianSendingWindow{
				Days: []int{1, 2, 3, 4, 5}, StartHour: 9, EndHour: 18, Timezone: "UTC",
			},
		}
		existing := &domain.Workspace{
			ID: workspaceID,
			Settings: domain.WorkspaceSettings{
				Timezone: "UTC", DefaultLanguage: "en", Languages: []string{"en"},
			},
			Integrations: []domain.Integration{
				{
					ID: "gmail-a", Name: "Gmail A", Type: domain.IntegrationTypeEmail,
					EmailProvider: domain.EmailProvider{
						Kind:               domain.EmailProviderKindSMTP,
						SMTP:               &domain.SMTPSettings{Host: "smtp.example.com", Port: 1025},
						Senders:            []domain.EmailSender{domain.NewEmailSender("a@example.com", "A")},
						RateLimitPerMinute: 60,
					},
				},
				{
					ID: "gmail-b", Name: "Gmail B", Type: domain.IntegrationTypeEmail,
					EmailProvider: domain.EmailProvider{
						Kind:               domain.EmailProviderKindSMTP,
						SMTP:               &domain.SMTPSettings{Host: "smtp.example.com", Port: 1025},
						Senders:            []domain.EmailSender{domain.NewEmailSender("b@example.com", "B")},
						RateLimitPerMinute: 60,
					},
				},
			},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).
			Return(ctx, &domain.User{ID: userID}, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).
			Return(&domain.UserWorkspace{UserID: userID, WorkspaceID: workspaceID, Role: "owner"}, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(existing, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).Return(nil)

		_, err := service.UpdateWorkspace(ctx, workspaceID, "Workspace", settings)
		require.NoError(t, err)
		require.Equal(t, 2, policyQueue.wakeCalls)
		require.Equal(t, "gmail-b", policyQueue.integrationID)
	})

	t.Run("preserves redacted file manager secret", func(t *testing.T) {
		settings := domain.WorkspaceSettings{
			Timezone:        "UTC",
			DefaultLanguage: "en",
			Languages:       []string{"en"},
			FileManager: domain.FileManagerSettings{
				Provider: "s3", Endpoint: "https://s3.example.com", Bucket: "new-bucket", AccessKey: "new-access-id",
				HasSecretKey: true,
			},
		}
		existing := &domain.Workspace{
			ID: workspaceID,
			Settings: domain.WorkspaceSettings{
				Timezone: "UTC",
				FileManager: domain.FileManagerSettings{
					Provider: "s3", Endpoint: "https://s3.example.com", Bucket: "old-bucket", AccessKey: "old-access-id",
					SecretKey: "runtime-secret", EncryptedSecretKey: "stored-ciphertext",
				},
			},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).
			Return(ctx, &domain.User{ID: userID}, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).
			Return(&domain.UserWorkspace{UserID: userID, WorkspaceID: workspaceID, Role: "owner"}, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(existing, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, saved *domain.Workspace) error {
			assert.Equal(t, "new-bucket", saved.Settings.FileManager.Bucket)
			assert.Equal(t, "stored-ciphertext", saved.Settings.FileManager.EncryptedSecretKey)
			assert.Empty(t, saved.Settings.FileManager.SecretKey)
			assert.False(t, saved.Settings.FileManager.HasSecretKey, "response-only metadata must not be persisted")
			return nil
		})

		workspace, err := service.UpdateWorkspace(ctx, workspaceID, "Updated Workspace", settings)
		require.NoError(t, err)
		assert.Equal(t, "stored-ciphertext", workspace.Settings.FileManager.EncryptedSecretKey)
	})

	t.Run("authentication error", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, nil, nil, assert.AnError)

		settings := domain.WorkspaceSettings{
			WebsiteURL:      "https://example.com",
			LogoURL:         "https://example.com/logo.png",
			CoverURL:        "https://example.com/cover.png",
			Timezone:        "UTC",
			DefaultLanguage: "en",
			Languages:       []string{"en"},
			FileManager: domain.FileManagerSettings{
				Endpoint:  "https://s3.amazonaws.com",
				Bucket:    "my-bucket",
				AccessKey: "AKIAIOSFODNN7EXAMPLE",
			},
		}

		workspace, err := service.UpdateWorkspace(ctx, workspaceID, "Updated Workspace", settings)
		require.Error(t, err)
		assert.Nil(t, workspace)
		assert.Contains(t, err.Error(), assert.AnError.Error())
	})

	t.Run("user not workspace owner", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "member", // Not an owner
		}

		settings := domain.WorkspaceSettings{
			WebsiteURL:      "https://example.com",
			LogoURL:         "https://example.com/logo.png",
			CoverURL:        "https://example.com/cover.png",
			Timezone:        "UTC",
			DefaultLanguage: "en",
			Languages:       []string{"en"},
			FileManager: domain.FileManagerSettings{
				Endpoint:  "https://s3.amazonaws.com",
				Bucket:    "my-bucket",
				AccessKey: "AKIAIOSFODNN7EXAMPLE",
			},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)

		workspace, err := service.UpdateWorkspace(ctx, workspaceID, "Updated Workspace", settings)
		require.Error(t, err)
		assert.Nil(t, workspace)
		assert.IsType(t, &domain.ErrUnauthorized{}, err)
	})

	t.Run("error getting user workspace", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		settings := domain.WorkspaceSettings{
			WebsiteURL:      "https://example.com",
			LogoURL:         "https://example.com/logo.png",
			CoverURL:        "https://example.com/cover.png",
			Timezone:        "UTC",
			DefaultLanguage: "en",
			Languages:       []string{"en"},
			FileManager: domain.FileManagerSettings{
				Endpoint:  "https://s3.amazonaws.com",
				Bucket:    "my-bucket",
				AccessKey: "AKIAIOSFODNN7EXAMPLE",
			},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(nil, assert.AnError)

		workspace, err := service.UpdateWorkspace(ctx, workspaceID, "Updated Workspace", settings)
		require.Error(t, err)
		assert.Nil(t, workspace)
		assert.Equal(t, assert.AnError, err)
	})

	t.Run("successful update with custom field labels", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		customFieldLabels := map[string]string{
			"custom_string_1":   "Company Name",
			"custom_number_1":   "Revenue",
			"custom_datetime_1": "Contract Start",
			"custom_json_1":     "Metadata",
		}

		settings := domain.WorkspaceSettings{
			WebsiteURL:      "https://example.com",
			LogoURL:         "https://example.com/logo.png",
			CoverURL:        "https://example.com/cover.png",
			Timezone:        "UTC",
			DefaultLanguage: "en",
			Languages:       []string{"en"},
			FileManager: domain.FileManagerSettings{
				Endpoint:  "https://s3.amazonaws.com",
				Bucket:    "my-bucket",
				AccessKey: "AKIAIOSFODNN7EXAMPLE",
			},
			CustomFieldLabels: customFieldLabels,
		}

		existingWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Original Workspace Name",
			Settings: domain.WorkspaceSettings{
				WebsiteURL: "https://old-example.com",
			},
			CreatedAt: time.Now().Add(-24 * time.Hour),
			UpdatedAt: time.Now().Add(-24 * time.Hour),
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(existingWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			// Verify custom field labels are correctly set
			assert.NotNil(t, workspace.Settings.CustomFieldLabels)
			assert.Equal(t, customFieldLabels, workspace.Settings.CustomFieldLabels)
			assert.Equal(t, "Company Name", workspace.Settings.CustomFieldLabels["custom_string_1"])
			assert.Equal(t, "Revenue", workspace.Settings.CustomFieldLabels["custom_number_1"])
			assert.Equal(t, "Contract Start", workspace.Settings.CustomFieldLabels["custom_datetime_1"])
			assert.Equal(t, "Metadata", workspace.Settings.CustomFieldLabels["custom_json_1"])
			return nil
		})

		workspace, err := service.UpdateWorkspace(ctx, workspaceID, "Updated Workspace", settings)
		require.NoError(t, err)
		assert.NotNil(t, workspace)
		assert.Equal(t, customFieldLabels, workspace.Settings.CustomFieldLabels)
	})

	t.Run("preserves template blocks when not provided", func(t *testing.T) {
		expectedUser := &domain.User{ID: userID}
		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Create a test email block
		blockJSON := []byte(`{"id":"b1","type":"mj-text","content":"Hello","attributes":{"fontSize":"16px"}}`)
		testBlock, _ := notifuse_mjml.UnmarshalEmailBlock(blockJSON)

		// Existing workspace with template blocks
		existingTemplateBlocks := []domain.TemplateBlock{
			{
				ID:      "block-1",
				Name:    "Existing Block",
				Block:   testBlock,
				Created: time.Now().Add(-24 * time.Hour),
				Updated: time.Now().Add(-24 * time.Hour),
			},
		}

		existingWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Original Workspace",
			Settings: domain.WorkspaceSettings{
				Timezone:        "UTC",
				DefaultLanguage: "en",
				Languages:       []string{"en"},
				TemplateBlocks:  existingTemplateBlocks,
			},
		}

		// Update settings without template blocks
		settings := domain.WorkspaceSettings{
			Timezone:        "America/New_York",
			DefaultLanguage: "en",
			Languages:       []string{"en"},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(existingWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			// Verify template blocks are preserved
			assert.Len(t, workspace.Settings.TemplateBlocks, 1)
			assert.Equal(t, "block-1", workspace.Settings.TemplateBlocks[0].ID)
			assert.Equal(t, "Existing Block", workspace.Settings.TemplateBlocks[0].Name)
			// Verify timezone was updated
			assert.Equal(t, "America/New_York", workspace.Settings.Timezone)
			return nil
		})

		workspace, err := service.UpdateWorkspace(ctx, workspaceID, "Updated Workspace", settings)
		require.NoError(t, err)
		assert.NotNil(t, workspace)
		assert.Len(t, workspace.Settings.TemplateBlocks, 1)
		assert.Equal(t, existingTemplateBlocks[0].ID, workspace.Settings.TemplateBlocks[0].ID)
	})

	t.Run("updates template blocks when explicitly provided", func(t *testing.T) {
		expectedUser := &domain.User{ID: userID}
		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Create a test email block
		blockJSON := []byte(`{"id":"b1","type":"mj-text","content":"Hello","attributes":{"fontSize":"16px"}}`)
		testBlock, _ := notifuse_mjml.UnmarshalEmailBlock(blockJSON)

		existingWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Original Workspace",
			Settings: domain.WorkspaceSettings{
				Timezone:        "UTC",
				DefaultLanguage: "en",
				Languages:       []string{"en"},
				TemplateBlocks: []domain.TemplateBlock{
					{
						ID:      "old-block",
						Name:    "Old Block",
						Block:   testBlock,
						Created: time.Now().Add(-24 * time.Hour),
						Updated: time.Now().Add(-24 * time.Hour),
					},
				},
			},
		}

		// Update settings with new template blocks
		newTemplateBlocks := []domain.TemplateBlock{
			{
				ID:    "", // New block without ID
				Name:  "New Block",
				Block: testBlock,
			},
		}

		settings := domain.WorkspaceSettings{
			Timezone:        "UTC",
			DefaultLanguage: "en",
			Languages:       []string{"en"},
			TemplateBlocks:  newTemplateBlocks,
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(existingWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			// Verify template blocks were updated
			assert.Len(t, workspace.Settings.TemplateBlocks, 1)
			assert.NotEmpty(t, workspace.Settings.TemplateBlocks[0].ID) // ID should be generated
			assert.Equal(t, "New Block", workspace.Settings.TemplateBlocks[0].Name)
			assert.NotZero(t, workspace.Settings.TemplateBlocks[0].Created)
			assert.NotZero(t, workspace.Settings.TemplateBlocks[0].Updated)
			return nil
		})

		workspace, err := service.UpdateWorkspace(ctx, workspaceID, "Updated Workspace", settings)
		require.NoError(t, err)
		assert.NotNil(t, workspace)
		assert.Len(t, workspace.Settings.TemplateBlocks, 1)
		assert.Equal(t, "New Block", workspace.Settings.TemplateBlocks[0].Name)
	})

	// Veridian fork — le mapping de UpdateWorkspace est une allowlist explicite.
	// Ce test garantit que les settings cold outreach (débits + pixel par classe)
	// sont PERSISTÉS et pas droppés silencieusement (bug vu en validation staging
	// 2026-06-11 : l'UI sauvait "successfully" mais les champs restaient nil).
	t.Run("persists veridian cold outreach settings", func(t *testing.T) {
		settings := domain.WorkspaceSettings{
			Timezone:                      "UTC",
			DefaultLanguage:               "en",
			Languages:                     []string{"en"},
			VeridianProviderClassRates:    map[string]float64{"google": 0.5, "corporate": 30},
			VeridianOpenPixelByClass:      map[string]bool{"google": false, "freemail_fr": true},
			VeridianProviderClassDailyCap: map[string]int{"google": 1, "microsoft": 50},
			VeridianPerRecipientDailyCap:  1,
			VeridianPerSenderDailyCap:     20,
			VeridianSendingWindow: &domain.VeridianSendingWindow{
				Days: []int{1, 2, 3, 4, 5}, StartHour: 9, EndHour: 18, Timezone: "Europe/Paris",
			},
			VeridianJitterPct:               func() *float64 { v := 0.4; return &v }(),
			VeridianAntiHashEnabled:         func() *bool { b := true; return &b }(),
			VeridianAntiHashWindowHours:     48,
			VeridianExcludedProviderClasses: []string{"microsoft"},
		}
		existing := &domain.Workspace{
			ID:       workspaceID,
			Name:     "WS",
			Settings: domain.WorkspaceSettings{Timezone: "UTC"},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).
			Return(ctx, &domain.User{ID: userID}, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).
			Return(&domain.UserWorkspace{UserID: userID, WorkspaceID: workspaceID, Role: "owner"}, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(existing, nil)

		var saved *domain.Workspace
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(
			func(_ context.Context, w *domain.Workspace) error { saved = w; return nil })

		_, err := service.UpdateWorkspace(ctx, workspaceID, "WS", settings)
		require.NoError(t, err)
		require.NotNil(t, saved)
		assert.Equal(t, 0.5, saved.Settings.VeridianProviderClassRates["google"])
		assert.Equal(t, float64(30), saved.Settings.VeridianProviderClassRates["corporate"])
		assert.False(t, saved.Settings.VeridianOpenPixelByClass["google"])
		assert.True(t, saved.Settings.VeridianOpenPixelByClass["freemail_fr"])
		// Plafonds journaliers (R0) : même allowlist, même anti-régression.
		assert.Equal(t, 1, saved.Settings.VeridianProviderClassDailyCap["google"])
		assert.Equal(t, 50, saved.Settings.VeridianProviderClassDailyCap["microsoft"])
		assert.Equal(t, 1, saved.Settings.VeridianPerRecipientDailyCap)
		// Cap par sender émetteur (warmup IP, V53) : même allowlist, même anti-
		// régression (sinon l'UI Cold outreach sauve le cap sans le persister).
		assert.Equal(t, 20, saved.Settings.VeridianPerSenderDailyCap)
		// Fenêtre d'envoi (sending windows) : même allowlist, même anti-régression.
		require.NotNil(t, saved.Settings.VeridianSendingWindow)
		assert.Equal(t, 9, saved.Settings.VeridianSendingWindow.StartHour)
		assert.Equal(t, 18, saved.Settings.VeridianSendingWindow.EndHour)
		assert.Equal(t, "Europe/Paris", saved.Settings.VeridianSendingWindow.Timezone)
		// Jitter temporel : même allowlist, même anti-régression (sinon l'UI
		// Cold outreach sauve le jitter sans le persister).
		require.NotNil(t, saved.Settings.VeridianJitterPct)
		assert.Equal(t, 0.4, *saved.Settings.VeridianJitterPct)
		// Anti-hash : même allowlist, même anti-régression.
		require.NotNil(t, saved.Settings.VeridianAntiHashEnabled)
		assert.True(t, *saved.Settings.VeridianAntiHashEnabled)
		assert.Equal(t, 48, saved.Settings.VeridianAntiHashWindowHours)
		// Exclusion de classes : même allowlist, même anti-régression (sinon l'UI
		// Cold outreach sauve l'exclusion sans la persister).
		assert.Equal(t, []string{"microsoft"}, saved.Settings.VeridianExcludedProviderClasses)
	})

	// Relances dans le fil (12/10/2026) : le reglage est persiste quand il est fourni, et une
	// sauvegarde de la console qui ne le porte pas ne le remet pas a zero.
	t.Run("persists and preserves veridian thread followups", func(t *testing.T) {
		on := true
		existing := &domain.Workspace{
			ID:       workspaceID,
			Name:     "WS",
			Settings: domain.WorkspaceSettings{Timezone: "UTC", VeridianThreadFollowups: &on},
		}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).
			Return(ctx, &domain.User{ID: userID}, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).
			Return(&domain.UserWorkspace{UserID: userID, WorkspaceID: workspaceID, Role: "owner"}, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(existing, nil)
		var saved *domain.Workspace
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(
			func(_ context.Context, w *domain.Workspace) error { saved = w; return nil })

		_, err := service.UpdateWorkspace(ctx, workspaceID, "WS", domain.WorkspaceSettings{
			Timezone: "UTC", DefaultLanguage: "en", Languages: []string{"en"},
		})
		require.NoError(t, err)
		require.NotNil(t, saved.Settings.VeridianThreadFollowups)
		assert.True(t, *saved.Settings.VeridianThreadFollowups, "absent de la requete = inchange")

		off := false
		existing2 := &domain.Workspace{ID: workspaceID, Name: "WS", Settings: domain.WorkspaceSettings{Timezone: "UTC", VeridianThreadFollowups: &on}}
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).
			Return(ctx, &domain.User{ID: userID}, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).
			Return(&domain.UserWorkspace{UserID: userID, WorkspaceID: workspaceID, Role: "owner"}, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(existing2, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(
			func(_ context.Context, w *domain.Workspace) error { saved = w; return nil })
		_, err = service.UpdateWorkspace(ctx, workspaceID, "WS", domain.WorkspaceSettings{
			Timezone: "UTC", DefaultLanguage: "en", Languages: []string{"en"}, VeridianThreadFollowups: &off,
		})
		require.NoError(t, err)
		require.NotNil(t, saved.Settings.VeridianThreadFollowups)
		assert.False(t, *saved.Settings.VeridianThreadFollowups, "false explicite = desactive")
	})
}

func TestWorkspaceService_DeleteWorkspace(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockTaskRepo := mocks.NewMockTaskRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{Environment: "development"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mockTaskRepo,
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)
	service.SetEmailIntegrationLifecycleRepository(&emailIntegrationLifecycleRepoStub{})

	// Setup common logger expectations
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	ctx := context.Background()
	userID := "testuser"
	workspaceID := "testworkspace"

	t.Run("successful delete as owner with no integrations", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		userWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Workspace with no integrations
		workspace := &domain.Workspace{
			ID:           workspaceID,
			Name:         "Test Workspace",
			Integrations: []domain.Integration{},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(workspace, nil)
		mockTaskRepo.EXPECT().DeleteAll(ctx, workspaceID).Return(nil)
		mockRepo.EXPECT().Delete(ctx, workspaceID).Return(nil)

		err := service.DeleteWorkspace(ctx, workspaceID)
		require.NoError(t, err)
	})

	t.Run("successful delete as owner with integrations", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		userWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Workspace with two integrations
		integrations := []domain.Integration{
			{
				ID:   "integration-1",
				Name: "Integration 1",
				Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 60,
				},
			},
			{
				ID:   "integration-2",
				Name: "Integration 2",
				Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 60,
				},
			},
		}

		workspace := &domain.Workspace{
			ID:           workspaceID,
			Name:         "Test Workspace",
			Integrations: integrations,
		}

		// Initial authentication for the DeleteWorkspace itself
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(workspace, nil)

		// For each DeleteIntegration call inside DeleteWorkspace, expect these mocks
		// The DeleteIntegration method will call AuthenticateUserForWorkspace again for each integration
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil).Times(2)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(userWorkspace, nil).Times(2)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(workspace, nil).Times(2)

		// No webhook operations expected for SMTP integrations

		// Once for each integration deletion
		mockRepo.EXPECT().Update(ctx, gomock.Any()).Return(nil).Times(2)

		// Task cleanup
		mockTaskRepo.EXPECT().DeleteAll(ctx, workspaceID).Return(nil)

		// Final workspace deletion
		mockRepo.EXPECT().Delete(ctx, workspaceID).Return(nil)

		err := service.DeleteWorkspace(ctx, workspaceID)
		require.NoError(t, err)
	})

	t.Run("continues deletion despite integration deletion failure", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		userWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Workspace with one integration
		integrations := []domain.Integration{
			{
				ID:   "integration-1",
				Name: "Integration 1",
				Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{
					Kind: domain.EmailProviderKindSMTP,
				},
			},
		}

		workspace := &domain.Workspace{
			ID:           workspaceID,
			Name:         "Test Workspace",
			Integrations: integrations,
		}

		// Initial authentication for DeleteWorkspace
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(workspace, nil)

		// Authentication for DeleteIntegration
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(workspace, nil)

		// No webhook operations expected for SMTP integrations
		// The update fails
		mockRepo.EXPECT().Update(ctx, gomock.Any()).Return(errors.New("integration delete error"))

		// Should still proceed with task cleanup and workspace deletion
		mockTaskRepo.EXPECT().DeleteAll(ctx, workspaceID).Return(nil)
		mockRepo.EXPECT().Delete(ctx, workspaceID).Return(nil)

		err := service.DeleteWorkspace(ctx, workspaceID)
		require.NoError(t, err)
	})

	t.Run("unauthorized user", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		userWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "member", // Not an owner
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(userWorkspace, nil)

		err := service.DeleteWorkspace(ctx, workspaceID)
		require.Error(t, err)
		assert.IsType(t, &domain.ErrUnauthorized{}, err)
	})

	t.Run("error getting workspace details", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		userWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(userWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(nil, errors.New("error getting workspace"))

		err := service.DeleteWorkspace(ctx, workspaceID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "error getting workspace")
	})
}

func TestWorkspaceService_CreateIntegration(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)

	// Setup common logger expectations
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

	ctx := context.Background()
	workspaceID := "testworkspace"
	userID := "testuser"
	integrationName := "Test SMTP Integration"

	provider := domain.EmailProvider{
		Kind:               domain.EmailProviderKindSMTP,
		RateLimitPerMinute: 25,
		SMTP: &domain.SMTPSettings{
			Host:     "smtp.example.com",
			Port:     587,
			Username: "smtp_user",
			Password: "smtp_password",
			UseTLS:   true,
		},
		Senders: []domain.EmailSender{
			domain.NewEmailSender("test@example.com", "Test Sender"),
		},
	}

	t.Run("successful create integration", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		expectedWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Test Workspace",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			// Verify the integration was added to the workspace
			require.Equal(t, 1, len(workspace.Integrations))
			require.Equal(t, integrationName, workspace.Integrations[0].Name)
			require.Equal(t, domain.IntegrationTypeEmail, workspace.Integrations[0].Type)
			require.Equal(t, domain.EmailProviderKindSMTP, workspace.Integrations[0].EmailProvider.Kind)
			return nil
		})

		// No webhook registration expected for SMTP provider
		mockConfig.APIEndpoint = "https://api.example.com"

		integrationID, err := service.CreateIntegration(ctx, domain.CreateIntegrationRequest{
			WorkspaceID: workspaceID,
			Name:        integrationName,
			Type:        domain.IntegrationTypeEmail,
			Provider:    provider,
		})
		require.NoError(t, err)
		require.NotEmpty(t, integrationID)
	})

	t.Run("successful create imap integration", func(t *testing.T) {
		// Veridian fork (Lot 8) — config IMAP self-service de bout en bout : le
		// service doit accepter le type "imap", persister les settings et chiffrer
		// le password au repos (pas de webhook registration pour ce type).
		expectedUser := &domain.User{ID: userID}
		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}
		expectedWorkspace := &domain.Workspace{ID: workspaceID, Name: "Test Workspace"}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			require.Equal(t, 1, len(workspace.Integrations))
			require.Equal(t, domain.IntegrationTypeIMAP, workspace.Integrations[0].Type)
			require.NotNil(t, workspace.Integrations[0].IMAPSettings)
			require.Equal(t, "imap.example.com", workspace.Integrations[0].IMAPSettings.Host)
			// Password chiffré au repos : le clair ne doit pas être persisté.
			require.NotEmpty(t, workspace.Integrations[0].IMAPSettings.EncryptedPassword)
			return nil
		})

		integrationID, err := service.CreateIntegration(ctx, domain.CreateIntegrationRequest{
			WorkspaceID: workspaceID,
			Name:        "Cold reply inbox",
			Type:        domain.IntegrationTypeIMAP,
			IMAPSettings: &domain.IMAPSettings{
				Host:     "imap.example.com",
				Port:     993,
				Username: "returns@example.com",
				Password: "s3cret",
				UseTLS:   true,
			},
		})
		require.NoError(t, err)
		require.NotEmpty(t, integrationID)
	})

	t.Run("unauthorized user", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		// User is a member, not an owner
		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "member",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)

		integrationID, err := service.CreateIntegration(ctx, domain.CreateIntegrationRequest{
			WorkspaceID: workspaceID,
			Name:        integrationName,
			Type:        domain.IntegrationTypeEmail,
			Provider:    provider,
		})
		require.Error(t, err)
		require.Empty(t, integrationID)
		require.IsType(t, &domain.ErrUnauthorized{}, err)
	})

	t.Run("workspace not found", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(nil, errors.New("workspace not found"))

		integrationID, err := service.CreateIntegration(ctx, domain.CreateIntegrationRequest{
			WorkspaceID: workspaceID,
			Name:        integrationName,
			Type:        domain.IntegrationTypeEmail,
			Provider:    provider,
		})
		require.Error(t, err)
		require.Empty(t, integrationID)
		require.Contains(t, err.Error(), "workspace not found")
	})

	t.Run("update error", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		expectedWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Test Workspace",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).Return(errors.New("update error"))

		integrationID, err := service.CreateIntegration(ctx, domain.CreateIntegrationRequest{
			WorkspaceID: workspaceID,
			Name:        integrationName,
			Type:        domain.IntegrationTypeEmail,
			Provider:    provider,
		})
		require.Error(t, err)
		require.Empty(t, integrationID)
		require.Contains(t, err.Error(), "update error")
	})

	t.Run("successful create firecrawl integration", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		expectedWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Test Workspace",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			// Verify the integration was added to the workspace
			require.Equal(t, 1, len(workspace.Integrations))
			require.Equal(t, "My Firecrawl", workspace.Integrations[0].Name)
			require.Equal(t, domain.IntegrationTypeFirecrawl, workspace.Integrations[0].Type)
			require.NotNil(t, workspace.Integrations[0].FirecrawlSettings)
			// API key should be encrypted
			require.NotEmpty(t, workspace.Integrations[0].FirecrawlSettings.EncryptedAPIKey)
			require.Empty(t, workspace.Integrations[0].FirecrawlSettings.APIKey) // Plain key should be cleared
			return nil
		})

		integrationID, err := service.CreateIntegration(ctx, domain.CreateIntegrationRequest{
			WorkspaceID: workspaceID,
			Name:        "My Firecrawl",
			Type:        domain.IntegrationTypeFirecrawl,
			FirecrawlSettings: &domain.FirecrawlSettings{
				APIKey: "fc-test-key",
			},
		})
		require.NoError(t, err)
		require.NotEmpty(t, integrationID)
	})
}

func TestWorkspaceService_UpdateIntegration(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)
	policyQueue := &emailIntegrationLifecycleRepoStub{}
	service.SetEmailIntegrationLifecycleRepository(policyQueue)

	// Setup common logger expectations
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

	ctx := context.Background()
	workspaceID := "testworkspace"
	userID := "testuser"
	integrationID := "integration123"
	integrationName := "Updated SMTP Integration"

	provider := domain.EmailProvider{
		Kind:               domain.EmailProviderKindSMTP,
		RateLimitPerMinute: 25,
		SMTP: &domain.SMTPSettings{
			Host:     "smtp.updated.com",
			Port:     587,
			Username: "updated_user",
			Password: "updated_password",
			UseTLS:   true,
		},
		Senders: []domain.EmailSender{
			domain.NewEmailSender("updated@example.com", "Updated Sender"),
		},
	}

	t.Run("successful update integration", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Create a workspace with an existing integration
		existingIntegration := domain.Integration{
			ID:   integrationID,
			Name: "Original SMTP Integration",
			Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind:               domain.EmailProviderKindSMTP,
				RateLimitPerMinute: 25,
				SMTP: &domain.SMTPSettings{
					Host:     "smtp.example.com",
					Port:     587,
					Username: "smtp_user",
					Password: "smtp_password",
					UseTLS:   true,
				},
				Senders: []domain.EmailSender{
					domain.NewEmailSender("test@example.com", "Test Sender"),
				},
			},
			CreatedAt: time.Now().Add(-24 * time.Hour), // Created 24 hours ago
			UpdatedAt: time.Now().Add(-24 * time.Hour),
		}

		expectedWorkspace := &domain.Workspace{
			ID:           workspaceID,
			Name:         "Test Workspace",
			Integrations: []domain.Integration{existingIntegration},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			// Verify the integration was updated in the workspace
			require.Equal(t, 1, len(workspace.Integrations))
			require.Equal(t, integrationID, workspace.Integrations[0].ID)
			require.Equal(t, integrationName, workspace.Integrations[0].Name)
			require.Equal(t, domain.IntegrationTypeEmail, workspace.Integrations[0].Type)
			require.Equal(t, domain.EmailProviderKindSMTP, workspace.Integrations[0].EmailProvider.Kind)
			require.Equal(t, "smtp.updated.com", workspace.Integrations[0].EmailProvider.SMTP.Host)
			require.Equal(t, "updated_user", workspace.Integrations[0].EmailProvider.SMTP.Username)
			require.Equal(t, existingIntegration.CreatedAt, workspace.Integrations[0].CreatedAt)      // CreatedAt should remain the same
			require.True(t, workspace.Integrations[0].UpdatedAt.After(existingIntegration.UpdatedAt)) // UpdatedAt should be updated
			return nil
		})

		err := service.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{
			WorkspaceID:   workspaceID,
			IntegrationID: integrationID,
			Name:          integrationName,
			Provider:      provider,
		})
		require.NoError(t, err)
		require.Equal(t, 1, policyQueue.wakeCalls)
		require.Equal(t, workspaceID, policyQueue.workspaceID)
		require.Equal(t, integrationID, policyQueue.integrationID)
	})

	t.Run("update SMTP integration preserves app password when not resent", func(t *testing.T) {
		const existingEncrypted = "encrypted-existing-app-password"
		verifiedAt := time.Date(2026, 8, 5, 10, 0, 0, 0, time.UTC)
		expectedUser := &domain.User{ID: userID}
		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}
		existingSMTP := domain.Integration{
			ID:   integrationID,
			Name: "Gmail sending profile",
			Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind:                        domain.EmailProviderKindSMTP,
				VeridianTransportVerifiedAt: &verifiedAt,
				SMTP: &domain.SMTPSettings{
					Host:              "smtp.gmail.com",
					Port:              587,
					Username:          "client@gmail.com",
					EncryptedPassword: existingEncrypted,
					UseTLS:            true,
				},
				Senders: []domain.EmailSender{
					domain.NewEmailSender("client@gmail.com", "Client"),
				},
			},
			CreatedAt: time.Now().Add(-24 * time.Hour),
			UpdatedAt: time.Now().Add(-24 * time.Hour),
		}
		expectedWorkspace := &domain.Workspace{
			ID:           workspaceID,
			Name:         "Test Workspace",
			Integrations: []domain.Integration{existingSMTP},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			require.Len(t, workspace.Integrations, 1)
			updated := workspace.Integrations[0].EmailProvider
			require.NotNil(t, updated.SMTP)
			require.Equal(t, existingEncrypted, updated.SMTP.EncryptedPassword)
			require.Empty(t, updated.SMTP.Password)
			require.False(t, updated.SMTP.HasPassword, "API-only configured flag must not persist")
			require.False(t, updated.VeridianCredentialsConfigured)
			require.Equal(t, &verifiedAt, updated.VeridianTransportVerifiedAt)
			return nil
		})

		err := service.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{
			WorkspaceID:   workspaceID,
			IntegrationID: integrationID,
			Name:          "Gmail principal",
			Provider: domain.EmailProvider{
				Kind:               domain.EmailProviderKindSMTP,
				RateLimitPerMinute: 1,
				SMTP: &domain.SMTPSettings{
					Host:        "smtp.gmail.com",
					Port:        587,
					Username:    "client@gmail.com",
					UseTLS:      true,
					HasPassword: true,
				},
				Senders: existingSMTP.EmailProvider.Senders,
			},
		})
		require.NoError(t, err)
	})

	t.Run("update imap integration preserves password when not resent", func(t *testing.T) {
		// Veridian fork (Lot 8) — l'admin re-sauve une boîte IMAP sans retaper le
		// mot de passe (UI laisse le champ vide). Le service doit préserver
		// l'EncryptedPassword existant plutôt que de planter la validation.
		const existingEncrypted = "encrypted-existing-pwd"
		expectedUser := &domain.User{ID: userID}
		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}
		existingIMAP := domain.Integration{
			ID:   integrationID,
			Name: "Cold reply inbox",
			Type: domain.IntegrationTypeIMAP,
			IMAPSettings: &domain.IMAPSettings{
				Host:              "imap.example.com",
				Port:              993,
				Username:          "returns@example.com",
				EncryptedPassword: existingEncrypted,
				UseTLS:            true,
				Folder:            "INBOX",
			},
			CreatedAt: time.Now().Add(-24 * time.Hour),
			UpdatedAt: time.Now().Add(-24 * time.Hour),
		}
		expectedWorkspace := &domain.Workspace{
			ID:           workspaceID,
			Name:         "Test Workspace",
			Integrations: []domain.Integration{existingIMAP},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			require.Equal(t, 1, len(workspace.Integrations))
			require.Equal(t, domain.IntegrationTypeIMAP, workspace.Integrations[0].Type)
			require.NotNil(t, workspace.Integrations[0].IMAPSettings)
			// Dossier mis à jour, password chiffré préservé.
			require.Equal(t, "Bounces", workspace.Integrations[0].IMAPSettings.Folder)
			require.Equal(t, existingEncrypted, workspace.Integrations[0].IMAPSettings.EncryptedPassword)
			return nil
		})

		err := service.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{
			WorkspaceID:   workspaceID,
			IntegrationID: integrationID,
			Name:          "Cold reply inbox",
			IMAPSettings: &domain.IMAPSettings{
				Host:     "imap.example.com",
				Port:     993,
				Username: "returns@example.com",
				UseTLS:   true,
				Folder:   "Bounces",
				// Password vide => ne change pas le mot de passe.
			},
		})
		require.NoError(t, err)
	})

	t.Run("unauthorized user", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		// User is a member, not an owner
		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "member",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)

		err := service.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{
			WorkspaceID:   workspaceID,
			IntegrationID: integrationID,
			Name:          integrationName,
			Provider:      provider,
		})
		require.Error(t, err)
		require.IsType(t, &domain.ErrUnauthorized{}, err)
	})

	t.Run("integration not found", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Create a workspace with no integrations
		expectedWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Test Workspace",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)

		err := service.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{
			WorkspaceID:   workspaceID,
			IntegrationID: integrationID,
			Name:          integrationName,
			Provider:      provider,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "integration not found")
	})

	t.Run("successful update firecrawl integration preserves API key", func(t *testing.T) {
		firecrawlIntegrationID := "firecrawl123"
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Create a workspace with an existing Firecrawl integration
		existingIntegration := domain.Integration{
			ID:   firecrawlIntegrationID,
			Name: "Original Firecrawl",
			Type: domain.IntegrationTypeFirecrawl,
			FirecrawlSettings: &domain.FirecrawlSettings{
				EncryptedAPIKey: "encrypted-existing-key",
				BaseURL:         "https://custom.firecrawl.dev",
			},
			CreatedAt: time.Now().Add(-24 * time.Hour),
			UpdatedAt: time.Now().Add(-24 * time.Hour),
		}

		expectedWorkspace := &domain.Workspace{
			ID:           workspaceID,
			Name:         "Test Workspace",
			Integrations: []domain.Integration{existingIntegration},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			// Verify the integration was updated
			require.Equal(t, 1, len(workspace.Integrations))
			require.Equal(t, firecrawlIntegrationID, workspace.Integrations[0].ID)
			require.Equal(t, "Updated Firecrawl", workspace.Integrations[0].Name)
			require.Equal(t, domain.IntegrationTypeFirecrawl, workspace.Integrations[0].Type)
			// API key should be preserved since no new key was provided
			require.Equal(t, "encrypted-existing-key", workspace.Integrations[0].FirecrawlSettings.EncryptedAPIKey)
			// BaseURL should be updated
			require.Equal(t, "https://new.firecrawl.dev", workspace.Integrations[0].FirecrawlSettings.BaseURL)
			return nil
		})

		err := service.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{
			WorkspaceID:   workspaceID,
			IntegrationID: firecrawlIntegrationID,
			Name:          "Updated Firecrawl",
			FirecrawlSettings: &domain.FirecrawlSettings{
				APIKey:  "", // Empty - should preserve existing encrypted key
				BaseURL: "https://new.firecrawl.dev",
			},
		})
		require.NoError(t, err)
	})

	t.Run("successful update firecrawl integration replaces API key", func(t *testing.T) {
		firecrawlIntegrationID := "firecrawl456"
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Create a workspace with an existing Firecrawl integration
		existingIntegration := domain.Integration{
			ID:   firecrawlIntegrationID,
			Name: "Original Firecrawl",
			Type: domain.IntegrationTypeFirecrawl,
			FirecrawlSettings: &domain.FirecrawlSettings{
				EncryptedAPIKey: "encrypted-old-key",
			},
			CreatedAt: time.Now().Add(-24 * time.Hour),
			UpdatedAt: time.Now().Add(-24 * time.Hour),
		}

		expectedWorkspace := &domain.Workspace{
			ID:           workspaceID,
			Name:         "Test Workspace",
			Integrations: []domain.Integration{existingIntegration},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)
		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			// Verify the integration was updated
			require.Equal(t, 1, len(workspace.Integrations))
			require.Equal(t, firecrawlIntegrationID, workspace.Integrations[0].ID)
			// New API key should be encrypted (different from old encrypted key)
			require.NotEmpty(t, workspace.Integrations[0].FirecrawlSettings.EncryptedAPIKey)
			require.NotEqual(t, "encrypted-old-key", workspace.Integrations[0].FirecrawlSettings.EncryptedAPIKey)
			// Plain key should be cleared
			require.Empty(t, workspace.Integrations[0].FirecrawlSettings.APIKey)
			return nil
		})

		err := service.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{
			WorkspaceID:   workspaceID,
			IntegrationID: firecrawlIntegrationID,
			Name:          "Updated Firecrawl",
			FirecrawlSettings: &domain.FirecrawlSettings{
				APIKey: "fc-new-api-key", // New key provided - should be encrypted
			},
		})
		require.NoError(t, err)
	})
}

func TestWorkspaceService_DeleteIntegration(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)
	service.SetEmailIntegrationLifecycleRepository(&emailIntegrationLifecycleRepoStub{})

	// Set up mockLogger to allow any calls
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	ctx := context.Background()
	workspaceID := "testworkspace"
	userID := "testuser"
	integrationID := "integration123"

	t.Run("successful delete integration", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Create a workspace with an existing integration
		existingIntegration := domain.Integration{
			ID:   integrationID,
			Name: "SMTP Integration",
			Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind: domain.EmailProviderKindSMTP,
				SMTP: &domain.SMTPSettings{
					Host:     "smtp.example.com",
					Port:     587,
					Username: "smtp_user",
					Password: "smtp_password",
					UseTLS:   true,
				},
			},
		}

		expectedWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Test Workspace",
			Settings: domain.WorkspaceSettings{
				DefaultLanguage:              "en",
				Languages:                    []string{"en"},
				TransactionalEmailProviderID: integrationID, // Reference the integration
			},
			Integrations: []domain.Integration{existingIntegration},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)

		// No webhook operations expected for SMTP provider

		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			// Verify the integration was removed from the workspace
			require.Empty(t, workspace.Integrations)
			// Verify the reference was removed from settings
			require.Empty(t, workspace.Settings.TransactionalEmailProviderID)
			return nil
		})

		err := service.DeleteIntegration(ctx, workspaceID, integrationID)
		require.NoError(t, err)
	})

	t.Run("unauthorized user", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		// User is a member, not an owner
		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "member",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)

		err := service.DeleteIntegration(ctx, workspaceID, integrationID)
		require.Error(t, err)
		require.IsType(t, &domain.ErrUnauthorized{}, err)
	})

	t.Run("integration not found", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Create a workspace with no integrations
		expectedWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Test Workspace",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)

		err := service.DeleteIntegration(ctx, workspaceID, integrationID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "integration not found")
	})

	t.Run("webhook unregistration error", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Create a workspace with an existing integration
		existingIntegration := domain.Integration{
			ID:   integrationID,
			Name: "SMTP Integration",
			Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind: domain.EmailProviderKindSMTP,
				SMTP: &domain.SMTPSettings{
					Host:     "smtp.example.com",
					Port:     587,
					Username: "smtp_user",
					Password: "smtp_password",
					UseTLS:   true,
				},
			},
		}

		expectedWorkspace := &domain.Workspace{
			ID:           workspaceID,
			Name:         "Test Workspace",
			Integrations: []domain.Integration{existingIntegration},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)

		// No webhook operations expected for SMTP provider

		mockRepo.EXPECT().Update(ctx, gomock.Any()).Return(nil)

		err := service.DeleteIntegration(ctx, workspaceID, integrationID)
		require.NoError(t, err) // Should still succeed despite webhook unregistration error
	})

	t.Run("removes marketing reference", func(t *testing.T) {
		expectedUser := &domain.User{
			ID: userID,
		}

		expectedUserWorkspace := &domain.UserWorkspace{
			UserID:      userID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		// Create a workspace with an existing integration
		existingIntegration := domain.Integration{
			ID:   integrationID,
			Name: "SMTP Integration",
			Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind: domain.EmailProviderKindSMTP,
			},
		}

		expectedWorkspace := &domain.Workspace{
			ID:   workspaceID,
			Name: "Test Workspace",
			Settings: domain.WorkspaceSettings{
				DefaultLanguage:          "en",
				Languages:                []string{"en"},
				MarketingEmailProviderID: integrationID, // Reference the integration as marketing provider
			},
			Integrations: []domain.Integration{existingIntegration},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, expectedUser, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, userID, workspaceID).Return(expectedUserWorkspace, nil)
		mockRepo.EXPECT().GetByID(ctx, workspaceID).Return(expectedWorkspace, nil)

		// No webhook operations expected for SMTP provider

		mockRepo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, workspace *domain.Workspace) error {
			// Verify the reference was removed from settings
			require.Empty(t, workspace.Settings.MarketingEmailProviderID)
			return nil
		})

		err := service.DeleteIntegration(ctx, workspaceID, integrationID)
		require.NoError(t, err)
	})
}

func TestVeridianRemoveEmailProfileReference(t *testing.T) {
	settings := &domain.WorkspaceSettings{
		MarketingEmailProviderID:          "p1",
		VeridianMarketingEmailProviderIDs: []string{"p1", "p2", "p3"},
	}
	veridianRemoveEmailProfileReference(settings, "p1")
	assert.Equal(t, []string{"p2", "p3"}, settings.VeridianMarketingEmailProviderIDs)
	assert.Equal(t, "p2", settings.MarketingEmailProviderID)

	veridianRemoveEmailProfileReference(settings, "p3")
	assert.Equal(t, []string{"p2"}, settings.VeridianMarketingEmailProviderIDs)
	assert.Equal(t, "p2", settings.MarketingEmailProviderID)
}

func TestWorkspaceService_RemoveMember(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)

	ctx := context.Background()
	workspaceID := "test-workspace"
	ownerID := "owner-user"
	memberID := "member-user"
	apiKeyID := "api-key-user"

	t.Run("successful removal of regular member", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}
		member := &domain.User{ID: memberID, Type: domain.UserTypeUser}
		ownerWorkspace := &domain.UserWorkspace{
			UserID:      ownerID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockUserService.EXPECT().GetUserByID(ctx, memberID).Return(member, nil)
		mockRepo.EXPECT().RemoveUserFromWorkspace(ctx, memberID, workspaceID).Return(nil)

		err := service.RemoveMember(ctx, workspaceID, memberID)
		assert.NoError(t, err)
	})

	t.Run("successful removal of API key member", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}
		apiKeyUser := &domain.User{ID: apiKeyID, Type: domain.UserTypeAPIKey}
		ownerWorkspace := &domain.UserWorkspace{
			UserID:      ownerID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockUserService.EXPECT().GetUserByID(ctx, apiKeyID).Return(apiKeyUser, nil)
		mockRepo.EXPECT().RemoveUserFromWorkspace(ctx, apiKeyID, workspaceID).Return(nil)
		mockUserRepo.EXPECT().Delete(ctx, apiKeyID).Return(nil)
		mockLogger.EXPECT().WithField("user_id", apiKeyID).Return(mockLogger)
		mockLogger.EXPECT().Info("API key user deleted successfully")

		err := service.RemoveMember(ctx, workspaceID, apiKeyID)
		assert.NoError(t, err)
	})

	t.Run("authentication failure", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, nil, nil, errors.New("auth error"))

		err := service.RemoveMember(ctx, workspaceID, memberID)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to authenticate user")
	})

	t.Run("requester is not owner", func(t *testing.T) {
		member := &domain.User{ID: memberID, Type: domain.UserTypeUser}
		memberWorkspace := &domain.UserWorkspace{
			UserID:      memberID,
			WorkspaceID: workspaceID,
			Role:        "member",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, member, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, memberID, workspaceID).Return(memberWorkspace, nil)
		mockLogger.EXPECT().WithField("workspace_id", workspaceID).Return(mockLogger)
		mockLogger.EXPECT().WithField("user_id", memberID).Return(mockLogger)
		mockLogger.EXPECT().WithField("requester_id", memberID).Return(mockLogger)
		mockLogger.EXPECT().WithField("role", "member").Return(mockLogger)
		mockLogger.EXPECT().Error("Requester is not an owner of the workspace")

		err := service.RemoveMember(ctx, workspaceID, memberID)
		assert.Error(t, err)
		assert.IsType(t, &domain.ErrUnauthorized{}, err)
	})

	t.Run("cannot remove self", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}
		ownerWorkspace := &domain.UserWorkspace{
			UserID:      ownerID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockLogger.EXPECT().WithField("workspace_id", workspaceID).Return(mockLogger)
		mockLogger.EXPECT().WithField("user_id", ownerID).Return(mockLogger)
		mockLogger.EXPECT().Error("Cannot remove self from workspace")

		err := service.RemoveMember(ctx, workspaceID, ownerID)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "cannot remove yourself from the workspace")
	})

	t.Run("error getting requester workspace", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(nil, errors.New("repo error"))
		mockLogger.EXPECT().WithField("workspace_id", workspaceID).Return(mockLogger)
		mockLogger.EXPECT().WithField("user_id", memberID).Return(mockLogger)
		mockLogger.EXPECT().WithField("requester_id", ownerID).Return(mockLogger)
		mockLogger.EXPECT().WithField("error", "repo error").Return(mockLogger)
		mockLogger.EXPECT().Error("Failed to get requester workspace")

		err := service.RemoveMember(ctx, workspaceID, memberID)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "repo error")
	})

	t.Run("error getting user details", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}
		ownerWorkspace := &domain.UserWorkspace{
			UserID:      ownerID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockUserService.EXPECT().GetUserByID(ctx, memberID).Return(nil, errors.New("user not found"))
		mockLogger.EXPECT().WithField("user_id", memberID).Return(mockLogger)
		mockLogger.EXPECT().WithField("error", "user not found").Return(mockLogger)
		mockLogger.EXPECT().Error("Failed to get user details")

		err := service.RemoveMember(ctx, workspaceID, memberID)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "user not found")
	})

	// === Veridian patch === Anti-sabotage : Team Settings ne peut pas
	// supprimer un user marque VeridianManaged (typiquement l'api_key
	// `veridian-api-<tenant>` provisionnee par le Hub). Sans ce 403, supprimer
	// ce user casse silencieux le flow magic-link Hub -> Notifuse pour ce
	// tenant.
	t.Run("refuses removal of veridian-managed user (403)", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}
		veridianAPIKey := &domain.User{
			ID:              apiKeyID,
			Type:            domain.UserTypeAPIKey,
			Email:           "veridian-api-test-workspace@notifuse.test",
			VeridianManaged: true,
		}
		ownerWorkspace := &domain.UserWorkspace{UserID: ownerID, WorkspaceID: workspaceID, Role: "owner"}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockUserService.EXPECT().GetUserByID(ctx, apiKeyID).Return(veridianAPIKey, nil)
		mockLogger.EXPECT().WithField("workspace_id", workspaceID).Return(mockLogger)
		mockLogger.EXPECT().WithField("user_id", apiKeyID).Return(mockLogger)
		mockLogger.EXPECT().Warn("Refused remove of veridian-managed user")

		err := service.RemoveMember(ctx, workspaceID, apiKeyID)
		require.Error(t, err)
		assert.IsType(t, &domain.ErrUnauthorized{}, err)
		assert.Contains(t, err.Error(), "Veridian-managed")
	})

	t.Run("error removing user from workspace", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}
		member := &domain.User{ID: memberID, Type: domain.UserTypeUser}
		ownerWorkspace := &domain.UserWorkspace{
			UserID:      ownerID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockUserService.EXPECT().GetUserByID(ctx, memberID).Return(member, nil)
		mockRepo.EXPECT().RemoveUserFromWorkspace(ctx, memberID, workspaceID).Return(errors.New("remove error"))
		mockLogger.EXPECT().WithField("workspace_id", workspaceID).Return(mockLogger)
		mockLogger.EXPECT().WithField("user_id", memberID).Return(mockLogger)
		mockLogger.EXPECT().WithField("error", "remove error").Return(mockLogger)
		mockLogger.EXPECT().Error("Failed to remove user from workspace")

		err := service.RemoveMember(ctx, workspaceID, memberID)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "remove error")
	})

	t.Run("API key deletion fails but removal succeeds", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}
		apiKeyUser := &domain.User{ID: apiKeyID, Type: domain.UserTypeAPIKey}
		ownerWorkspace := &domain.UserWorkspace{
			UserID:      ownerID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockUserService.EXPECT().GetUserByID(ctx, apiKeyID).Return(apiKeyUser, nil)
		mockRepo.EXPECT().RemoveUserFromWorkspace(ctx, apiKeyID, workspaceID).Return(nil)
		mockUserRepo.EXPECT().Delete(ctx, apiKeyID).Return(errors.New("delete error"))
		mockLogger.EXPECT().WithField("user_id", apiKeyID).Return(mockLogger)
		mockLogger.EXPECT().WithField("error", "delete error").Return(mockLogger)
		mockLogger.EXPECT().Error("Failed to delete API key user")

		err := service.RemoveMember(ctx, workspaceID, apiKeyID)
		assert.NoError(t, err) // Should not return error even if API key deletion fails
	})
}

func TestGenerateSecureKey(t *testing.T) {
	t.Run("generates key of expected length", func(t *testing.T) {
		// Test with different byte lengths
		byteLengths := []int{16, 32, 64}

		for _, byteLen := range byteLengths {
			// Each byte becomes 2 hex chars
			expectedHexLen := byteLen * 2

			// Generate the key
			key, err := GenerateSecureKey(byteLen)

			// Verify results
			require.NoError(t, err)
			assert.Len(t, key, expectedHexLen)

			// Verify it's valid hex
			_, err = hex.DecodeString(key)
			require.NoError(t, err, "Generated key is not valid hex")
		}
	})

	t.Run("generates unique keys", func(t *testing.T) {
		// Generate multiple keys to ensure uniqueness
		iterations := 10
		keys := make([]string, iterations)

		for i := 0; i < iterations; i++ {
			key, err := GenerateSecureKey(32)
			require.NoError(t, err)
			keys[i] = key
		}

		// Check for duplicates
		seen := make(map[string]bool)
		for _, key := range keys {
			assert.False(t, seen[key], "Duplicate key generated")
			seen[key] = true
		}
	})
}

func TestWorkspaceService_GetInvitationByID(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)

	invitationID := "invitation-123"
	invitation := &domain.WorkspaceInvitation{
		ID:          invitationID,
		WorkspaceID: "workspace-123",
		InviterID:   "inviter-123",
		Email:       "test@example.com",
		ExpiresAt:   time.Now().Add(24 * time.Hour),
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}

	t.Run("successful retrieval", func(t *testing.T) {
		mockRepo.EXPECT().
			GetInvitationByID(context.Background(), invitationID).
			Return(invitation, nil)

		result, err := service.GetInvitationByID(context.Background(), invitationID)

		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, invitationID, result.ID)
		assert.Equal(t, invitation.WorkspaceID, result.WorkspaceID)
		assert.Equal(t, invitation.Email, result.Email)
	})

	t.Run("invitation not found", func(t *testing.T) {
		mockRepo.EXPECT().
			GetInvitationByID(context.Background(), "non-existent").
			Return(nil, errors.New("invitation not found"))

		result, err := service.GetInvitationByID(context.Background(), "non-existent")

		require.Error(t, err)
		require.Nil(t, result)
		assert.Contains(t, err.Error(), "invitation not found")
	})
}

func TestWorkspaceService_AcceptInvitation(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)

	invitationID := "invitation-123"
	workspaceID := "workspace-123"
	email := "test@example.com"

	t.Run("successful acceptance with new user", func(t *testing.T) {
		// Mock invitation retrieval
		mockRepo.EXPECT().
			GetInvitationByID(context.Background(), invitationID).
			Return(&domain.WorkspaceInvitation{
				ID:          invitationID,
				Email:       email,
				WorkspaceID: workspaceID,
				Permissions: domain.UserPermissions{
					domain.PermissionResourceContacts: {Read: true, Write: true},
					domain.PermissionResourceLists:    {Read: true, Write: true},
				},
			}, nil)

		// User doesn't exist, should create new user
		mockUserService.EXPECT().
			GetUserByEmail(context.Background(), email).
			Return(nil, &domain.ErrUserNotFound{Message: "user not found"})

		// Mock user creation
		mockUserRepo.EXPECT().
			CreateUser(context.Background(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, user *domain.User) error {
				user.ID = "new-user-123" // Simulate ID assignment
				return nil
			})

		// Mock adding user to workspace
		mockRepo.EXPECT().
			AddUserToWorkspace(context.Background(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, userWorkspace *domain.UserWorkspace) error {
				assert.Equal(t, "new-user-123", userWorkspace.UserID)
				assert.Equal(t, workspaceID, userWorkspace.WorkspaceID)
				assert.Equal(t, "member", userWorkspace.Role)
				return nil
			})

		// Mock session creation
		mockUserRepo.EXPECT().
			CreateSession(context.Background(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, session *domain.Session) error {
				assert.Equal(t, "new-user-123", session.UserID)
				assert.NotEmpty(t, session.ID)
				return nil
			})

		// Mock auth token generation
		mockAuthService.EXPECT().
			GenerateUserAuthToken(gomock.Any(), gomock.Any(), gomock.Any()).
			Return("auth-token-123")

		// Mock invitation deletion
		mockRepo.EXPECT().
			DeleteInvitation(context.Background(), invitationID).
			Return(nil)

		// Mock logger calls
		mockLogger.EXPECT().
			WithField("user_id", "new-user-123").
			Return(mockLogger)
		mockLogger.EXPECT().
			WithField("email", email).
			Return(mockLogger)
		mockLogger.EXPECT().
			Info("Created new user from invitation acceptance")

		mockLogger.EXPECT().
			WithField("user_id", "new-user-123").
			Return(mockLogger)
		mockLogger.EXPECT().
			WithField("workspace_id", workspaceID).
			Return(mockLogger)
		mockLogger.EXPECT().
			WithField("invitation_id", invitationID).
			Return(mockLogger)
		mockLogger.EXPECT().
			Info("Successfully accepted invitation and created session")

		authResponse, err := service.AcceptInvitation(context.Background(), invitationID, workspaceID, email)

		require.NoError(t, err)
		require.NotNil(t, authResponse)
		assert.Equal(t, "auth-token-123", authResponse.Token)
		assert.Equal(t, "new-user-123", authResponse.User.ID)
		assert.Equal(t, email, authResponse.User.Email)
		assert.NotZero(t, authResponse.ExpiresAt)
	})

	t.Run("successful acceptance with existing user", func(t *testing.T) {
		existingUser := &domain.User{
			ID:    "existing-user-123",
			Email: email,
		}

		// Mock invitation retrieval
		mockRepo.EXPECT().
			GetInvitationByID(context.Background(), invitationID).
			Return(&domain.WorkspaceInvitation{
				ID:          invitationID,
				Email:       email,
				WorkspaceID: workspaceID,
				Permissions: domain.UserPermissions{
					domain.PermissionResourceContacts: {Read: true, Write: true},
					domain.PermissionResourceLists:    {Read: true, Write: true},
				},
			}, nil)

		// User exists
		mockUserService.EXPECT().
			GetUserByEmail(context.Background(), email).
			Return(existingUser, nil)

		// Check if user is already a member (not a member)
		mockRepo.EXPECT().
			IsUserWorkspaceMember(context.Background(), existingUser.ID, workspaceID).
			Return(false, nil)

		// Mock adding user to workspace
		mockRepo.EXPECT().
			AddUserToWorkspace(context.Background(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, userWorkspace *domain.UserWorkspace) error {
				assert.Equal(t, existingUser.ID, userWorkspace.UserID)
				assert.Equal(t, workspaceID, userWorkspace.WorkspaceID)
				assert.Equal(t, "member", userWorkspace.Role)
				return nil
			})

		// Mock session creation
		mockUserRepo.EXPECT().
			CreateSession(context.Background(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, session *domain.Session) error {
				assert.Equal(t, existingUser.ID, session.UserID)
				assert.NotEmpty(t, session.ID)
				return nil
			})

		// Mock auth token generation
		mockAuthService.EXPECT().
			GenerateUserAuthToken(gomock.Any(), gomock.Any(), gomock.Any()).
			Return("auth-token-456")

		// Mock invitation deletion
		mockRepo.EXPECT().
			DeleteInvitation(context.Background(), invitationID).
			Return(nil)

		// Mock logger call
		mockLogger.EXPECT().
			WithField("user_id", existingUser.ID).
			Return(mockLogger)
		mockLogger.EXPECT().
			WithField("workspace_id", workspaceID).
			Return(mockLogger)
		mockLogger.EXPECT().
			WithField("invitation_id", invitationID).
			Return(mockLogger)
		mockLogger.EXPECT().
			Info("Successfully accepted invitation and created session")

		authResponse, err := service.AcceptInvitation(context.Background(), invitationID, workspaceID, email)

		require.NoError(t, err)
		require.NotNil(t, authResponse)
		assert.Equal(t, "auth-token-456", authResponse.Token)
		assert.Equal(t, existingUser.ID, authResponse.User.ID)
		assert.Equal(t, email, authResponse.User.Email)
		assert.NotZero(t, authResponse.ExpiresAt)
	})

	t.Run("user already member", func(t *testing.T) {
		existingUser := &domain.User{
			ID:    "existing-user-123",
			Email: email,
		}

		// Mock invitation retrieval
		mockRepo.EXPECT().
			GetInvitationByID(context.Background(), invitationID).
			Return(&domain.WorkspaceInvitation{
				ID:          invitationID,
				Email:       email,
				WorkspaceID: workspaceID,
				Permissions: domain.UserPermissions{
					domain.PermissionResourceContacts: {Read: true, Write: true},
					domain.PermissionResourceLists:    {Read: true, Write: true},
				},
			}, nil)

		// User exists
		mockUserService.EXPECT().
			GetUserByEmail(context.Background(), email).
			Return(existingUser, nil)

		// Check if user is already a member (is a member)
		mockRepo.EXPECT().
			IsUserWorkspaceMember(context.Background(), existingUser.ID, workspaceID).
			Return(true, nil)

		// Mock invitation deletion (cleanup)
		mockRepo.EXPECT().
			DeleteInvitation(context.Background(), invitationID).
			Return(nil)

		// Mock logger calls
		mockLogger.EXPECT().
			WithField("user_id", existingUser.ID).
			Return(mockLogger)
		mockLogger.EXPECT().
			WithField("workspace_id", workspaceID).
			Return(mockLogger)
		mockLogger.EXPECT().
			Info("User is already a member of the workspace")

		authResponse, err := service.AcceptInvitation(context.Background(), invitationID, workspaceID, email)

		require.Error(t, err)
		assert.Nil(t, authResponse)
		assert.Contains(t, err.Error(), "user is already a member of the workspace")
	})

	t.Run("failed user creation", func(t *testing.T) {
		// Mock invitation retrieval
		mockRepo.EXPECT().
			GetInvitationByID(context.Background(), invitationID).
			Return(&domain.WorkspaceInvitation{
				ID:          invitationID,
				Email:       email,
				WorkspaceID: workspaceID,
				Permissions: domain.UserPermissions{
					domain.PermissionResourceContacts: {Read: true, Write: true},
					domain.PermissionResourceLists:    {Read: true, Write: true},
				},
			}, nil)

		// User doesn't exist, should create new user but fails
		mockUserService.EXPECT().
			GetUserByEmail(context.Background(), email).
			Return(nil, &domain.ErrUserNotFound{Message: "user not found"})

		// Mock user creation failure
		mockUserRepo.EXPECT().
			CreateUser(context.Background(), gomock.Any()).
			Return(errors.New("database error"))

		// Mock logger calls
		mockLogger.EXPECT().
			WithField("email", email).
			Return(mockLogger)
		mockLogger.EXPECT().
			WithField("error", "database error").
			Return(mockLogger)
		mockLogger.EXPECT().
			Error("Failed to create user for invitation acceptance")

		authResponse, err := service.AcceptInvitation(context.Background(), invitationID, workspaceID, email)

		require.Error(t, err)
		assert.Nil(t, authResponse)
		assert.Contains(t, err.Error(), "failed to create user")
	})

	t.Run("failed to add user to workspace", func(t *testing.T) {
		existingUser := &domain.User{
			ID:    "existing-user-123",
			Email: email,
		}

		// Mock invitation retrieval
		mockRepo.EXPECT().
			GetInvitationByID(context.Background(), invitationID).
			Return(&domain.WorkspaceInvitation{
				ID:          invitationID,
				Email:       email,
				WorkspaceID: workspaceID,
				Permissions: domain.UserPermissions{
					domain.PermissionResourceContacts: {Read: true, Write: true},
					domain.PermissionResourceLists:    {Read: true, Write: true},
				},
			}, nil)

		// User exists
		mockUserService.EXPECT().
			GetUserByEmail(context.Background(), email).
			Return(existingUser, nil)

		// Check if user is already a member (not a member)
		mockRepo.EXPECT().
			IsUserWorkspaceMember(context.Background(), existingUser.ID, workspaceID).
			Return(false, nil)

		// Mock adding user to workspace failure
		mockRepo.EXPECT().
			AddUserToWorkspace(context.Background(), gomock.Any()).
			Return(errors.New("database error"))

		// Mock logger calls
		mockLogger.EXPECT().
			WithField("user_id", existingUser.ID).
			Return(mockLogger)
		mockLogger.EXPECT().
			WithField("workspace_id", workspaceID).
			Return(mockLogger)
		mockLogger.EXPECT().
			WithField("error", "database error").
			Return(mockLogger)
		mockLogger.EXPECT().
			Error("Failed to add user to workspace")

		authResponse, err := service.AcceptInvitation(context.Background(), invitationID, workspaceID, email)

		require.Error(t, err)
		assert.Nil(t, authResponse)
		assert.Contains(t, err.Error(), "failed to add user to workspace")
	})

	t.Run("invitation deletion fails but main operation succeeds", func(t *testing.T) {
		existingUser := &domain.User{
			ID:    "existing-user-123",
			Email: email,
		}

		// Mock invitation retrieval
		mockRepo.EXPECT().
			GetInvitationByID(context.Background(), invitationID).
			Return(&domain.WorkspaceInvitation{
				ID:          invitationID,
				Email:       email,
				WorkspaceID: workspaceID,
				Permissions: domain.UserPermissions{
					domain.PermissionResourceContacts: {Read: true, Write: true},
					domain.PermissionResourceLists:    {Read: true, Write: true},
				},
			}, nil)

		// User exists
		mockUserService.EXPECT().
			GetUserByEmail(context.Background(), email).
			Return(existingUser, nil)

		// Check if user is already a member (not a member)
		mockRepo.EXPECT().
			IsUserWorkspaceMember(context.Background(), existingUser.ID, workspaceID).
			Return(false, nil)

		// Mock adding user to workspace
		mockRepo.EXPECT().
			AddUserToWorkspace(context.Background(), gomock.Any()).
			Return(nil)

		// Mock session creation
		mockUserRepo.EXPECT().
			CreateSession(context.Background(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, session *domain.Session) error {
				assert.Equal(t, existingUser.ID, session.UserID)
				assert.NotEmpty(t, session.ID)
				return nil
			})

		// Mock auth token generation
		mockAuthService.EXPECT().
			GenerateUserAuthToken(gomock.Any(), gomock.Any(), gomock.Any()).
			Return("auth-token-789")

		// Mock invitation deletion failure (should not fail the main operation)
		mockRepo.EXPECT().
			DeleteInvitation(context.Background(), invitationID).
			Return(errors.New("deletion failed"))

		// Mock logger calls for deletion failure
		mockLogger.EXPECT().
			WithField("invitation_id", invitationID).
			Return(mockLogger)
		mockLogger.EXPECT().
			WithField("error", "deletion failed").
			Return(mockLogger)
		mockLogger.EXPECT().
			Warn("Failed to delete invitation after successful acceptance")

		// Mock logger calls for success
		mockLogger.EXPECT().
			WithField("user_id", existingUser.ID).
			Return(mockLogger)
		mockLogger.EXPECT().
			WithField("workspace_id", workspaceID).
			Return(mockLogger)
		mockLogger.EXPECT().
			WithField("invitation_id", invitationID).
			Return(mockLogger)
		mockLogger.EXPECT().
			Info("Successfully accepted invitation and created session")

		authResponse, err := service.AcceptInvitation(context.Background(), invitationID, workspaceID, email)

		require.NoError(t, err) // Should still succeed despite deletion failure
		require.NotNil(t, authResponse)
		assert.Equal(t, "auth-token-789", authResponse.Token)
		assert.Equal(t, existingUser.ID, authResponse.User.ID)
		assert.Equal(t, email, authResponse.User.Email)
		assert.NotZero(t, authResponse.ExpiresAt)
	})
}

func TestWorkspaceService_DeleteInvitation(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserSvc := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthSvc := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)
	cfg := &config.Config{}

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserSvc,
		mockAuthSvc,
		mockMailer,
		cfg,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)

	ctx := context.Background()
	workspaceID := "workspace1"
	invitationID := "invitation1"
	userID := "user1"

	// Setup common logger expectations
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	t.Run("successful deletion", func(t *testing.T) {
		// Setup invitation for testing
		invitation := &domain.WorkspaceInvitation{
			ID:          invitationID,
			WorkspaceID: workspaceID,
			InviterID:   "inviter1",
			Email:       "test@example.com",
			ExpiresAt:   time.Now().Add(24 * time.Hour),
			CreatedAt:   time.Now(),
			UpdatedAt:   time.Now(),
		}

		mockAuthSvc.EXPECT().
			AuthenticateUserFromContext(ctx).
			Return(&domain.User{ID: userID}, nil)

		mockRepo.EXPECT().
			GetInvitationByID(ctx, invitationID).
			Return(invitation, nil)

		mockRepo.EXPECT().
			GetUserWorkspace(ctx, userID, workspaceID).
			Return(&domain.UserWorkspace{
				UserID:      userID,
				WorkspaceID: workspaceID,
				Role:        "owner",
			}, nil)

		mockRepo.EXPECT().
			DeleteInvitation(ctx, invitationID).
			Return(nil)

		err := service.DeleteInvitation(ctx, invitationID)
		require.NoError(t, err)
	})

	t.Run("authentication error", func(t *testing.T) {
		mockAuthSvc.EXPECT().
			AuthenticateUserFromContext(ctx).
			Return(nil, fmt.Errorf("authentication failed"))

		err := service.DeleteInvitation(ctx, invitationID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to authenticate user")
	})

	t.Run("invitation not found", func(t *testing.T) {
		mockAuthSvc.EXPECT().
			AuthenticateUserFromContext(ctx).
			Return(&domain.User{ID: userID}, nil)

		mockRepo.EXPECT().
			GetInvitationByID(ctx, invitationID).
			Return(nil, fmt.Errorf("invitation not found"))

		err := service.DeleteInvitation(ctx, invitationID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invitation not found")
	})

	t.Run("user not member of workspace", func(t *testing.T) {
		invitation := &domain.WorkspaceInvitation{
			ID:          invitationID,
			WorkspaceID: workspaceID,
			InviterID:   "inviter1",
			Email:       "test@example.com",
			ExpiresAt:   time.Now().Add(24 * time.Hour),
			CreatedAt:   time.Now(),
			UpdatedAt:   time.Now(),
		}

		mockAuthSvc.EXPECT().
			AuthenticateUserFromContext(ctx).
			Return(&domain.User{ID: userID}, nil)

		mockRepo.EXPECT().
			GetInvitationByID(ctx, invitationID).
			Return(invitation, nil)

		mockRepo.EXPECT().
			GetUserWorkspace(ctx, userID, workspaceID).
			Return(nil, fmt.Errorf("user is not a member of the workspace"))

		err := service.DeleteInvitation(ctx, invitationID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "You do not have access to this workspace")
	})

	t.Run("repository deletion error", func(t *testing.T) {
		invitation := &domain.WorkspaceInvitation{
			ID:          invitationID,
			WorkspaceID: workspaceID,
			InviterID:   "inviter1",
			Email:       "test@example.com",
			ExpiresAt:   time.Now().Add(24 * time.Hour),
			CreatedAt:   time.Now(),
			UpdatedAt:   time.Now(),
		}

		mockAuthSvc.EXPECT().
			AuthenticateUserFromContext(ctx).
			Return(&domain.User{ID: userID}, nil)

		mockRepo.EXPECT().
			GetInvitationByID(ctx, invitationID).
			Return(invitation, nil)

		mockRepo.EXPECT().
			GetUserWorkspace(ctx, userID, workspaceID).
			Return(&domain.UserWorkspace{
				UserID:      userID,
				WorkspaceID: workspaceID,
				Role:        "owner",
			}, nil)

		mockRepo.EXPECT().
			DeleteInvitation(ctx, invitationID).
			Return(fmt.Errorf("database error"))

		err := service.DeleteInvitation(ctx, invitationID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to delete invitation")
	})
}

func TestWorkspaceService_SetUserPermissions(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)

	// Setup common logger expectations
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	ctx := context.Background()
	workspaceID := "testworkspace"
	ownerID := "owner123"
	targetUserID := "user123"
	permissions := domain.UserPermissions{
		domain.PermissionResourceContacts: {Read: true, Write: true},
	}

	t.Run("successful set permissions", func(t *testing.T) {
		owner := &domain.User{ID: ownerID}
		ownerWorkspace := &domain.UserWorkspace{
			UserID:      ownerID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}
		targetUserWorkspace := &domain.UserWorkspace{
			UserID:      targetUserID,
			WorkspaceID: workspaceID,
			Role:        "member",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, targetUserID, workspaceID).Return(targetUserWorkspace, nil)
		mockRepo.EXPECT().UpdateUserWorkspacePermissions(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, userWorkspace *domain.UserWorkspace) error {
			assert.Equal(t, targetUserID, userWorkspace.UserID)
			assert.Equal(t, workspaceID, userWorkspace.WorkspaceID)
			return nil
		})
		mockUserRepo.EXPECT().GetSessionsByUserID(ctx, targetUserID).Return([]*domain.Session{
			{ID: "session1", UserID: targetUserID},
			{ID: "session2", UserID: targetUserID},
		}, nil)
		mockUserRepo.EXPECT().DeleteSession(ctx, "session1").Return(nil)
		mockUserRepo.EXPECT().DeleteSession(ctx, "session2").Return(nil)

		err := service.SetUserPermissions(ctx, workspaceID, targetUserID, permissions)
		require.NoError(t, err)
	})

	t.Run("authentication error", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, nil, nil, errors.New("auth error"))

		err := service.SetUserPermissions(ctx, workspaceID, targetUserID, permissions)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to authenticate user")
	})

	t.Run("current user not owner", func(t *testing.T) {
		member := &domain.User{ID: "member123"}
		memberWorkspace := &domain.UserWorkspace{
			UserID:      "member123",
			WorkspaceID: workspaceID,
			Role:        "member",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, member, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, "member123", workspaceID).Return(memberWorkspace, nil)

		err := service.SetUserPermissions(ctx, workspaceID, targetUserID, permissions)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "only workspace owners can manage user permissions")
	})

	t.Run("target user not member", func(t *testing.T) {
		owner := &domain.User{ID: ownerID}
		ownerWorkspace := &domain.UserWorkspace{
			UserID:      ownerID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, targetUserID, workspaceID).Return(nil, errors.New("user not found"))

		err := service.SetUserPermissions(ctx, workspaceID, targetUserID, permissions)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "user is not a member of the workspace")
	})

	t.Run("cannot modify owner permissions", func(t *testing.T) {
		owner := &domain.User{ID: ownerID}
		ownerWorkspace := &domain.UserWorkspace{
			UserID:      ownerID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}
		targetOwnerWorkspace := &domain.UserWorkspace{
			UserID:      targetUserID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, targetUserID, workspaceID).Return(targetOwnerWorkspace, nil)

		err := service.SetUserPermissions(ctx, workspaceID, targetUserID, permissions)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot modify permissions for workspace owners")
	})

	t.Run("session invalidation fails but operation succeeds", func(t *testing.T) {
		owner := &domain.User{ID: ownerID}
		ownerWorkspace := &domain.UserWorkspace{
			UserID:      ownerID,
			WorkspaceID: workspaceID,
			Role:        "owner",
		}
		targetUserWorkspace := &domain.UserWorkspace{
			UserID:      targetUserID,
			WorkspaceID: workspaceID,
			Role:        "member",
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, targetUserID, workspaceID).Return(targetUserWorkspace, nil)
		mockRepo.EXPECT().UpdateUserWorkspacePermissions(ctx, gomock.Any()).Return(nil)
		mockUserRepo.EXPECT().GetSessionsByUserID(ctx, targetUserID).Return(nil, errors.New("session error"))

		err := service.SetUserPermissions(ctx, workspaceID, targetUserID, permissions)
		require.NoError(t, err) // Should still succeed despite session error
	})
}

func TestWorkspaceService_deleteSupabaseIntegrationResources(t *testing.T) {
	// Test WorkspaceService.deleteSupabaseIntegrationResources - this was at 0% coverage
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

	// Create a real SupabaseService with mocked dependencies
	mockTemplateRepo := mocks.NewMockTemplateRepository(ctrl)
	mockTransactionalRepo := mocks.NewMockTransactionalNotificationRepository(ctrl)
	mockInboundWebhookEventRepo := mocks.NewMockInboundWebhookEventRepository(ctrl)
	mockContactListRepo := mocks.NewMockContactListRepository(ctrl)
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	supabaseService := NewSupabaseService(
		mockRepo,
		nil, // emailService
		mockContactService,
		mockListService,
		mockContactListRepo,
		mockTemplateRepo,
		mockTemplateService,
		mockTransactionalRepo,
		nil, // transactionalService
		mockInboundWebhookEventRepo,
		mockLogger,
	)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key",
		supabaseService,
		&DNSVerificationService{},
		&BlogService{},
	)

	ctx := context.Background()
	workspaceID := "workspace-123"
	integrationID := "integration-456"

	t.Run("Success - Deletes resources", func(t *testing.T) {
		// Mock template repo to return empty list (no templates to delete)
		mockTemplateRepo.EXPECT().
			GetTemplates(gomock.Any(), workspaceID, "", "").
			Return([]*domain.Template{}, nil)

		// Mock transactional repo to return empty list (no notifications to delete)
		mockTransactionalRepo.EXPECT().
			List(gomock.Any(), workspaceID, gomock.Any(), gomock.Any(), gomock.Any()).
			Return([]*domain.TransactionalNotification{}, 0, nil)

		err := service.deleteSupabaseIntegrationResources(ctx, workspaceID, integrationID)
		assert.NoError(t, err)
	})

	t.Run("Error - Template repo error", func(t *testing.T) {
		mockTemplateRepo.EXPECT().
			GetTemplates(gomock.Any(), workspaceID, "", "").
			Return(nil, errors.New("template repo error"))

		err := service.deleteSupabaseIntegrationResources(ctx, workspaceID, integrationID)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to list templates")
	})
}

func TestWorkspaceService_InviteMember_TeamMemberLimit(t *testing.T) {
	workspaceID := "ws-123"
	inviterID := "inviter-123"
	email := "newuser@example.com"

	setupService := func(t *testing.T, maxUsers int) (
		*WorkspaceService,
		*mocks.MockWorkspaceRepository,
		*mocks.MockUserServiceInterface,
		*mocks.MockAuthService,
		*pkgmocks.MockLogger,
	) {
		ctrl := gomock.NewController(t)
		mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockUserRepo := mocks.NewMockUserRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)
		mockUserService := mocks.NewMockUserServiceInterface(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		mockMailer := pkgmocks.NewMockMailer(ctrl)
		mockConfig := &config.Config{RootEmail: "test@example.com", MaxUsers: maxUsers, Environment: "development"}
		mockContactService := mocks.NewMockContactService(ctrl)
		mockListService := mocks.NewMockListService(ctrl)
		mockContactListService := mocks.NewMockContactListService(ctrl)
		mockTemplateService := mocks.NewMockTemplateService(ctrl)
		mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

		mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

		service := NewWorkspaceService(
			mockRepo, mockUserRepo, mocks.NewMockTaskRepository(ctrl),
			mockLogger, mockUserService, mockAuthService, mockMailer,
			mockConfig, mockContactService, mockListService,
			mockContactListService, mockTemplateService, mockWebhookRegService,
			"secret_key", &SupabaseService{}, &DNSVerificationService{}, &BlogService{},
		)
		return service, mockRepo, mockUserService, mockAuthService, mockLogger
	}

	t.Run("limit reached", func(t *testing.T) {
		service, mockRepo, _, mockAuthService, _ := setupService(t, 3)

		inviter := &domain.User{ID: inviterID}
		mockAuthService.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(context.Background(), inviter, &domain.UserWorkspace{Role: "owner"}, nil)
		mockRepo.EXPECT().
			GetByID(gomock.Any(), workspaceID).
			Return(&domain.Workspace{ID: workspaceID}, nil)
		mockRepo.EXPECT().
			IsUserWorkspaceMember(gomock.Any(), inviterID, workspaceID).
			Return(true, nil)
		mockRepo.EXPECT().
			CountWorkspaceMembersAndInvitations(gomock.Any(), workspaceID).
			Return(3, nil)

		_, _, err := service.InviteMember(context.Background(), workspaceID, email, domain.UserPermissions{})
		require.Error(t, err)

		var limitErr *domain.ErrTeamMemberLimitReached
		assert.True(t, errors.As(err, &limitErr))
		assert.Equal(t, 3, limitErr.Limit)
		assert.Equal(t, 3, limitErr.Current)
	})

	t.Run("under limit", func(t *testing.T) {
		service, mockRepo, mockUserService, mockAuthService, _ := setupService(t, 3)

		inviter := &domain.User{ID: inviterID}
		mockAuthService.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(context.Background(), inviter, &domain.UserWorkspace{Role: "owner"}, nil)
		mockRepo.EXPECT().
			GetByID(gomock.Any(), workspaceID).
			Return(&domain.Workspace{ID: workspaceID}, nil)
		mockRepo.EXPECT().
			IsUserWorkspaceMember(gomock.Any(), inviterID, workspaceID).
			Return(true, nil)
		mockRepo.EXPECT().
			CountWorkspaceMembersAndInvitations(gomock.Any(), workspaceID).
			Return(2, nil)

		// After limit check passes, the flow continues — mock the user lookup
		mockUserService.EXPECT().
			GetUserByID(gomock.Any(), inviterID).
			Return(&domain.User{ID: inviterID, Name: "Inviter"}, nil)
		mockUserService.EXPECT().
			GetUserByEmail(gomock.Any(), email).
			Return(nil, fmt.Errorf("user not found"))

		// User doesn't exist → invitation created
		mockRepo.EXPECT().
			CreateInvitation(gomock.Any(), gomock.Any()).
			Return(nil)
		mockAuthService.EXPECT().
			GenerateInvitationToken(gomock.Any()).
			Return("token-123")

		_, _, err := service.InviteMember(context.Background(), workspaceID, email, domain.UserPermissions{})
		require.NoError(t, err)
	})

	t.Run("unlimited when MaxUsers is zero", func(t *testing.T) {
		service, mockRepo, mockUserService, mockAuthService, _ := setupService(t, 0)

		inviter := &domain.User{ID: inviterID}
		mockAuthService.EXPECT().
			AuthenticateUserForWorkspace(gomock.Any(), workspaceID).
			Return(context.Background(), inviter, &domain.UserWorkspace{Role: "owner"}, nil)
		mockRepo.EXPECT().
			GetByID(gomock.Any(), workspaceID).
			Return(&domain.Workspace{ID: workspaceID}, nil)
		mockRepo.EXPECT().
			IsUserWorkspaceMember(gomock.Any(), inviterID, workspaceID).
			Return(true, nil)

		// CountWorkspaceMembersAndInvitations should NOT be called when MaxUsers=0
		// (gomock will fail if it's called since no expectation is set)

		mockUserService.EXPECT().
			GetUserByID(gomock.Any(), inviterID).
			Return(&domain.User{ID: inviterID, Name: "Inviter"}, nil)
		mockUserService.EXPECT().
			GetUserByEmail(gomock.Any(), email).
			Return(nil, fmt.Errorf("user not found"))
		mockRepo.EXPECT().
			CreateInvitation(gomock.Any(), gomock.Any()).
			Return(nil)
		mockAuthService.EXPECT().
			GenerateInvitationToken(gomock.Any()).
			Return("token-123")

		_, _, err := service.InviteMember(context.Background(), workspaceID, email, domain.UserPermissions{})
		require.NoError(t, err)
	})
}

func TestWorkspaceService_AcceptInvitation_TeamMemberLimit(t *testing.T) {
	invitationID := "invitation-123"
	workspaceID := "ws-123"
	email := "test@example.com"

	setupService := func(t *testing.T, maxUsers int) (
		*WorkspaceService,
		*mocks.MockWorkspaceRepository,
		*mocks.MockUserServiceInterface,
		*mocks.MockUserRepository,
		*mocks.MockAuthService,
	) {
		ctrl := gomock.NewController(t)
		mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockUserRepo := mocks.NewMockUserRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)
		mockUserService := mocks.NewMockUserServiceInterface(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		mockMailer := pkgmocks.NewMockMailer(ctrl)
		mockConfig := &config.Config{RootEmail: "test@example.com", MaxUsers: maxUsers}
		mockContactService := mocks.NewMockContactService(ctrl)
		mockListService := mocks.NewMockListService(ctrl)
		mockContactListService := mocks.NewMockContactListService(ctrl)
		mockTemplateService := mocks.NewMockTemplateService(ctrl)
		mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

		mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

		service := NewWorkspaceService(
			mockRepo, mockUserRepo, mocks.NewMockTaskRepository(ctrl),
			mockLogger, mockUserService, mockAuthService, mockMailer,
			mockConfig, mockContactService, mockListService,
			mockContactListService, mockTemplateService, mockWebhookRegService,
			"secret_key", &SupabaseService{}, &DNSVerificationService{}, &BlogService{},
		)
		return service, mockRepo, mockUserService, mockUserRepo, mockAuthService
	}

	t.Run("limit reached on accept", func(t *testing.T) {
		// MaxUsers=3, count returns 4 (3 members + 1 invitation including the one being accepted).
		// The code subtracts 1 for the current invitation, so effective count = 3 >= limit 3 → blocked.
		service, mockRepo, mockUserService, _, _ := setupService(t, 3)

		mockRepo.EXPECT().
			GetInvitationByID(gomock.Any(), invitationID).
			Return(&domain.WorkspaceInvitation{
				ID:          invitationID,
				Email:       email,
				WorkspaceID: workspaceID,
				Permissions: domain.UserPermissions{},
			}, nil)

		// Existing user
		mockUserService.EXPECT().
			GetUserByEmail(gomock.Any(), email).
			Return(&domain.User{ID: "user-123", Email: email}, nil)
		mockRepo.EXPECT().
			IsUserWorkspaceMember(gomock.Any(), "user-123", workspaceID).
			Return(false, nil)
		mockRepo.EXPECT().
			CountWorkspaceMembersAndInvitations(gomock.Any(), workspaceID).
			Return(4, nil)

		_, err := service.AcceptInvitation(context.Background(), invitationID, workspaceID, email)
		require.Error(t, err)

		var limitErr *domain.ErrTeamMemberLimitReached
		assert.True(t, errors.As(err, &limitErr))
		assert.Equal(t, 3, limitErr.Limit)
	})

	t.Run("accepts when count equals limit (current invitation counted)", func(t *testing.T) {
		// MaxUsers=3, count returns 3 (2 members + 1 invitation being accepted).
		// The code subtracts 1 → effective count = 2 < 3 → allowed.
		service, mockRepo, mockUserService, mockUserRepo, mockAuthService := setupService(t, 3)

		mockRepo.EXPECT().
			GetInvitationByID(gomock.Any(), invitationID).
			Return(&domain.WorkspaceInvitation{
				ID:          invitationID,
				Email:       email,
				WorkspaceID: workspaceID,
				Permissions: domain.UserPermissions{},
			}, nil)

		mockUserService.EXPECT().
			GetUserByEmail(gomock.Any(), email).
			Return(nil, &domain.ErrUserNotFound{Message: "not found"})
		mockUserRepo.EXPECT().
			CreateUser(gomock.Any(), gomock.Any()).
			Return(nil)
		mockRepo.EXPECT().
			CountWorkspaceMembersAndInvitations(gomock.Any(), workspaceID).
			Return(3, nil)
		mockRepo.EXPECT().
			AddUserToWorkspace(gomock.Any(), gomock.Any()).
			Return(nil)
		mockUserRepo.EXPECT().
			CreateSession(gomock.Any(), gomock.Any()).
			Return(nil)
		mockAuthService.EXPECT().
			GenerateUserAuthToken(gomock.Any(), gomock.Any(), gomock.Any()).
			Return("auth-token")
		mockRepo.EXPECT().
			DeleteInvitation(gomock.Any(), invitationID).
			Return(nil)

		resp, err := service.AcceptInvitation(context.Background(), invitationID, workspaceID, email)
		require.NoError(t, err)
		assert.NotNil(t, resp)
	})

	t.Run("under limit on accept", func(t *testing.T) {
		service, mockRepo, mockUserService, mockUserRepo, mockAuthService := setupService(t, 3)

		mockRepo.EXPECT().
			GetInvitationByID(gomock.Any(), invitationID).
			Return(&domain.WorkspaceInvitation{
				ID:          invitationID,
				Email:       email,
				WorkspaceID: workspaceID,
				Permissions: domain.UserPermissions{},
			}, nil)

		mockUserService.EXPECT().
			GetUserByEmail(gomock.Any(), email).
			Return(nil, &domain.ErrUserNotFound{Message: "not found"})
		mockUserRepo.EXPECT().
			CreateUser(gomock.Any(), gomock.Any()).
			Return(nil)
		mockRepo.EXPECT().
			CountWorkspaceMembersAndInvitations(gomock.Any(), workspaceID).
			Return(2, nil)
		mockRepo.EXPECT().
			AddUserToWorkspace(gomock.Any(), gomock.Any()).
			Return(nil)
		mockUserRepo.EXPECT().
			CreateSession(gomock.Any(), gomock.Any()).
			Return(nil)
		mockAuthService.EXPECT().
			GenerateUserAuthToken(gomock.Any(), gomock.Any(), gomock.Any()).
			Return("auth-token")
		mockRepo.EXPECT().
			DeleteInvitation(gomock.Any(), invitationID).
			Return(nil)

		resp, err := service.AcceptInvitation(context.Background(), invitationID, workspaceID, email)
		require.NoError(t, err)
		assert.NotNil(t, resp)
		assert.Equal(t, "auth-token", resp.Token)
	})
}

func TestWorkspaceService_CreateWorkspace_WorkspaceLimit(t *testing.T) {
	setupService := func(t *testing.T, maxWorkspaces int) (
		*WorkspaceService,
		*mocks.MockWorkspaceRepository,
		*mocks.MockAuthService,
		*pkgmocks.MockLogger,
	) {
		ctrl := gomock.NewController(t)
		mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockUserRepo := mocks.NewMockUserRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)
		mockUserService := mocks.NewMockUserServiceInterface(ctrl)
		mockAuthService := mocks.NewMockAuthService(ctrl)
		mockMailer := pkgmocks.NewMockMailer(ctrl)
		mockConfig := &config.Config{RootEmail: "test@example.com", MaxWorkspaces: maxWorkspaces, Environment: "development"}
		mockContactService := mocks.NewMockContactService(ctrl)
		mockListService := mocks.NewMockListService(ctrl)
		mockContactListService := mocks.NewMockContactListService(ctrl)
		mockTemplateService := mocks.NewMockTemplateService(ctrl)
		mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)

		mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

		service := NewWorkspaceService(
			mockRepo, mockUserRepo, mocks.NewMockTaskRepository(ctrl),
			mockLogger, mockUserService, mockAuthService, mockMailer,
			mockConfig, mockContactService, mockListService,
			mockContactListService, mockTemplateService, mockWebhookRegService,
			"secret_key", &SupabaseService{}, &DNSVerificationService{}, &BlogService{},
		)
		return service, mockRepo, mockAuthService, mockLogger
	}

	t.Run("limit reached", func(t *testing.T) {
		service, mockRepo, mockAuthService, _ := setupService(t, 3)

		rootUser := &domain.User{ID: "root-user", Email: "test@example.com"}
		mockAuthService.EXPECT().
			AuthenticateUserFromContext(gomock.Any()).
			Return(rootUser, nil)
		mockRepo.EXPECT().
			CountWorkspaces(gomock.Any()).
			Return(3, nil)

		_, err := service.CreateWorkspace(context.Background(), "newws", "New Workspace", "", "", "", "UTC", domain.FileManagerSettings{}, "en", []string{"en"})
		require.Error(t, err)

		var limitErr *domain.ErrWorkspaceLimitReached
		assert.True(t, errors.As(err, &limitErr))
		assert.Equal(t, 3, limitErr.Limit)
		assert.Equal(t, 3, limitErr.Current)
	})

	t.Run("under limit", func(t *testing.T) {
		service, mockRepo, mockAuthService, _ := setupService(t, 3)

		rootUser := &domain.User{ID: "root-user", Email: "test@example.com"}
		mockAuthService.EXPECT().
			AuthenticateUserFromContext(gomock.Any()).
			Return(rootUser, nil)
		mockRepo.EXPECT().
			CountWorkspaces(gomock.Any()).
			Return(2, nil)
		// After limit check passes, mock GetByID to return existing workspace so we get
		// a clean "workspace already exists" error — proving the limit check passed
		mockRepo.EXPECT().
			GetByID(gomock.Any(), "newws").
			Return(&domain.Workspace{ID: "newws"}, nil)

		_, err := service.CreateWorkspace(context.Background(), "newws", "New Workspace", "", "", "", "UTC", domain.FileManagerSettings{}, "en", []string{"en"})
		require.Error(t, err)
		assert.Equal(t, "workspace already exists", err.Error())

		var limitErr *domain.ErrWorkspaceLimitReached
		assert.False(t, errors.As(err, &limitErr), "error should NOT be a workspace limit error")
	})

	t.Run("unlimited when MaxWorkspaces is zero", func(t *testing.T) {
		service, mockRepo, mockAuthService, _ := setupService(t, 0)

		rootUser := &domain.User{ID: "root-user", Email: "test@example.com"}
		mockAuthService.EXPECT().
			AuthenticateUserFromContext(gomock.Any()).
			Return(rootUser, nil)

		// CountWorkspaces should NOT be called when MaxWorkspaces=0
		// (gomock will fail if it's called since no expectation is set)

		// Mock GetByID to return existing workspace so flow exits cleanly
		mockRepo.EXPECT().
			GetByID(gomock.Any(), "newws").
			Return(&domain.Workspace{ID: "newws"}, nil)

		_, err := service.CreateWorkspace(context.Background(), "newws", "New Workspace", "", "", "", "UTC", domain.FileManagerSettings{}, "en", []string{"en"})
		require.Error(t, err)
		assert.Equal(t, "workspace already exists", err.Error())

		var limitErr *domain.ErrWorkspaceLimitReached
		assert.False(t, errors.As(err, &limitErr), "error should NOT be a workspace limit error")
	})
}

// === Veridian patch — mission "API & agents" (2026-10-03) ===

func newAgentAPITestService(ctrl *gomock.Controller) (
	*WorkspaceService,
	*mocks.MockWorkspaceRepository,
	*mocks.MockUserRepository,
	*mocks.MockUserServiceInterface,
	*mocks.MockAuthService,
	*pkgmocks.MockLogger,
	*mocks.MockAgentInstallTokenRepository,
) {
	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockUserRepo := mocks.NewMockUserRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockUserService := mocks.NewMockUserServiceInterface(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	mockMailer := pkgmocks.NewMockMailer(ctrl)
	mockConfig := &config.Config{RootEmail: "test@example.com", APIEndpoint: "https://notifuse.app.veridian.site"}
	mockContactService := mocks.NewMockContactService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockContactListService := mocks.NewMockContactListService(ctrl)
	mockTemplateService := mocks.NewMockTemplateService(ctrl)
	mockWebhookRegService := mocks.NewMockWebhookRegistrationService(ctrl)
	mockInstallTokenRepo := mocks.NewMockAgentInstallTokenRepository(ctrl)

	service := NewWorkspaceService(
		mockRepo,
		mockUserRepo,
		mocks.NewMockTaskRepository(ctrl),
		mockLogger,
		mockUserService,
		mockAuthService,
		mockMailer,
		mockConfig,
		mockContactService,
		mockListService,
		mockContactListService,
		mockTemplateService,
		mockWebhookRegService,
		"secret_key_for_tests_32_bytes_ok",
		&SupabaseService{},
		&DNSVerificationService{},
		&BlogService{},
	)
	service.SetAgentInstallTokenRepository(mockInstallTokenRepo)

	return service, mockRepo, mockUserRepo, mockUserService, mockAuthService, mockLogger, mockInstallTokenRepo
}

func TestWorkspaceService_SetAgentInstallTokenRepository(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	service, _, _, _, _, _, mockInstallRepo := newAgentAPITestService(ctrl)

	// newAgentAPITestService already calls SetAgentInstallTokenRepository
	// once; calling it again must simply replace the repo (idempotent),
	// proven by exercising ExchangeAgentInstallToken right after — if the
	// setter didn't actually wire the field, this would hit the "not
	// configured" guard instead of reaching mockInstallRepo.
	service.SetAgentInstallTokenRepository(mockInstallRepo)

	mockInstallRepo.EXPECT().ClaimByHash(context.Background(), gomock.Any(), gomock.Any()).
		Return(nil, domain.ErrAgentInstallTokenNotFound)

	_, err := service.ExchangeAgentInstallToken(context.Background(), "some-token")
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrAgentInstallTokenNotFound)
}

func TestWorkspaceService_ListAPIKeys(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	service, mockRepo, _, _, mockAuthService, mockLogger, _ := newAgentAPITestService(ctrl)

	ctx := context.Background()
	workspaceID := "ws-1"
	user := &domain.User{ID: "user-1", Type: domain.UserTypeUser}

	t.Run("returns only non-managed api_key members, masked", func(t *testing.T) {
		userWorkspace := &domain.UserWorkspace{UserID: "user-1", WorkspaceID: workspaceID, Role: "member"}
		now := time.Now()
		members := []*domain.UserWorkspaceWithEmail{
			{UserWorkspace: domain.UserWorkspace{UserID: "human-1", WorkspaceID: workspaceID, CreatedAt: now}, Email: "human@example.com", Type: domain.UserTypeUser},
			{UserWorkspace: domain.UserWorkspace{UserID: "agent-1", WorkspaceID: workspaceID, CreatedAt: now}, Email: "agent-ci@notifuse.app.veridian.site", Type: domain.UserTypeAPIKey},
			{UserWorkspace: domain.UserWorkspace{UserID: "hub-1", WorkspaceID: workspaceID, CreatedAt: now}, Email: "veridian-api-ws1@notifuse.app.veridian.site", Type: domain.UserTypeAPIKey, VeridianManaged: true},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, user, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, user.ID, workspaceID).Return(userWorkspace, nil)
		mockRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, workspaceID).Return(members, nil)

		keys, err := service.ListAPIKeys(ctx, workspaceID)
		require.NoError(t, err)
		require.Len(t, keys, 1)
		assert.Equal(t, "agent-1", keys[0].UserID)
		assert.Equal(t, "agent-ci", keys[0].Name)
		assert.Equal(t, "age***@notifuse.app.veridian.site", keys[0].MaskedEmail)
		assert.Nil(t, keys[0].LastUsedAt)
		assert.False(t, keys[0].VeridianOwned)
	})

	t.Run("no access to workspace -> 403-shaped ErrUnauthorized", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, user, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, user.ID, workspaceID).Return(nil, errors.New("not found"))
		mockLogger.EXPECT().WithField("workspace_id", workspaceID).Return(mockLogger)
		mockLogger.EXPECT().WithField("user_id", user.ID).Return(mockLogger)
		mockLogger.EXPECT().WithField("error", "not found").Return(mockLogger)
		mockLogger.EXPECT().Error("Failed to get user workspace")

		_, err := service.ListAPIKeys(ctx, workspaceID)
		require.Error(t, err)
		assert.IsType(t, &domain.ErrUnauthorized{}, err)
	})

	t.Run("authentication failure propagates", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, nil, nil, errors.New("auth error"))

		_, err := service.ListAPIKeys(ctx, workspaceID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to authenticate user")
	})
}

func TestWorkspaceService_RevokeAPIKey(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	service, mockRepo, mockUserRepo, mockUserService, mockAuthService, mockLogger, _ := newAgentAPITestService(ctrl)

	ctx := context.Background()
	workspaceID := "ws-1"
	ownerID := "owner-1"
	agentKeyID := "agent-key-1"

	t.Run("owner revokes successfully", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}
		ownerWorkspace := &domain.UserWorkspace{UserID: ownerID, WorkspaceID: workspaceID, Role: "owner"}
		apiKeyUser := &domain.User{ID: agentKeyID, Type: domain.UserTypeAPIKey}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockUserService.EXPECT().GetUserByID(ctx, agentKeyID).Return(apiKeyUser, nil)
		mockRepo.EXPECT().RemoveUserFromWorkspace(ctx, agentKeyID, workspaceID).Return(nil)
		mockUserRepo.EXPECT().Delete(ctx, agentKeyID).Return(nil)
		mockLogger.EXPECT().WithField("user_id", agentKeyID).Return(mockLogger)
		mockLogger.EXPECT().Info("API key revoked successfully")

		err := service.RevokeAPIKey(ctx, workspaceID, agentKeyID)
		assert.NoError(t, err)
	})

	t.Run("admin (write on workspace resource, not owner) is refused (fiche 67)", func(t *testing.T) {
		admin := &domain.User{ID: "admin-1", Type: domain.UserTypeUser}
		adminWorkspace := &domain.UserWorkspace{
			UserID: "admin-1", WorkspaceID: workspaceID, Role: "member",
			Permissions: domain.UserPermissions{domain.PermissionResourceWorkspace: domain.ResourcePermissions{Read: true, Write: true}},
		}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, admin, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, "admin-1", workspaceID).Return(adminWorkspace, nil)
		mockLogger.EXPECT().WithField("workspace_id", workspaceID).Return(mockLogger)
		mockLogger.EXPECT().WithField("user_id", agentKeyID).Return(mockLogger)
		mockLogger.EXPECT().WithField("requester_id", "admin-1").Return(mockLogger)
		mockLogger.EXPECT().WithField("role", "member").Return(mockLogger)
		mockLogger.EXPECT().Error("Requester is not the workspace owner")

		err := service.RevokeAPIKey(ctx, workspaceID, agentKeyID)
		assert.IsType(t, &domain.ErrUnauthorized{}, err)
	})

	t.Run("plain member refused (403)", func(t *testing.T) {
		member := &domain.User{ID: "member-1", Type: domain.UserTypeUser}
		memberWorkspace := &domain.UserWorkspace{UserID: "member-1", WorkspaceID: workspaceID, Role: "member"}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, member, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, "member-1", workspaceID).Return(memberWorkspace, nil)
		mockLogger.EXPECT().WithField("workspace_id", workspaceID).Return(mockLogger)
		mockLogger.EXPECT().WithField("user_id", agentKeyID).Return(mockLogger)
		mockLogger.EXPECT().WithField("requester_id", "member-1").Return(mockLogger)
		mockLogger.EXPECT().WithField("role", "member").Return(mockLogger)
		mockLogger.EXPECT().Error("Requester is not the workspace owner")

		err := service.RevokeAPIKey(ctx, workspaceID, agentKeyID)
		require.Error(t, err)
		assert.IsType(t, &domain.ErrUnauthorized{}, err)
	})

	t.Run("refuses to revoke a human member (wrong type)", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}
		ownerWorkspace := &domain.UserWorkspace{UserID: ownerID, WorkspaceID: workspaceID, Role: "owner"}
		humanUser := &domain.User{ID: "human-1", Type: domain.UserTypeUser}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockUserService.EXPECT().GetUserByID(ctx, "human-1").Return(humanUser, nil)
		mockLogger.EXPECT().WithField("workspace_id", workspaceID).Return(mockLogger)
		mockLogger.EXPECT().WithField("user_id", "human-1").Return(mockLogger)
		mockLogger.EXPECT().Warn("Refused to revoke a non-api_key user via revokeAPIKey")

		err := service.RevokeAPIKey(ctx, workspaceID, "human-1")
		require.Error(t, err)
		assert.Equal(t, "target user is not an API key", err.Error())
	})

	t.Run("refuses to revoke a veridian-managed key", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}
		ownerWorkspace := &domain.UserWorkspace{UserID: ownerID, WorkspaceID: workspaceID, Role: "owner"}
		hubKey := &domain.User{ID: "hub-1", Type: domain.UserTypeAPIKey, VeridianManaged: true}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockUserService.EXPECT().GetUserByID(ctx, "hub-1").Return(hubKey, nil)
		mockLogger.EXPECT().WithField("workspace_id", workspaceID).Return(mockLogger)
		mockLogger.EXPECT().WithField("user_id", "hub-1").Return(mockLogger)
		mockLogger.EXPECT().Warn("Refused revoke of veridian-managed user")

		err := service.RevokeAPIKey(ctx, workspaceID, "hub-1")
		require.Error(t, err)
		assert.IsType(t, &domain.ErrUnauthorized{}, err)
		assert.Contains(t, err.Error(), "Veridian-managed")
	})

	t.Run("authentication failure propagates", func(t *testing.T) {
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, nil, nil, errors.New("auth error"))

		err := service.RevokeAPIKey(ctx, workspaceID, agentKeyID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to authenticate user")
	})
}

func TestWorkspaceService_CreateAgentInstallToken(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	service, mockRepo, mockUserRepo, mockUserService, mockAuthService, mockLogger, mockInstallRepo := newAgentAPITestService(ctrl)

	ctx := context.Background()
	workspaceID := "ws-1"
	ownerID := "owner-1"

	t.Run("owner mints a token successfully", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}
		ownerWorkspace := &domain.UserWorkspace{UserID: ownerID, WorkspaceID: workspaceID, Role: "owner"}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil)
		mockUserRepo.EXPECT().CreateUser(ctx, gomock.Any()).Return(nil)
		mockRepo.EXPECT().AddUserToWorkspace(ctx, gomock.Any()).Return(nil)
		mockAuthService.EXPECT().GenerateAPIAuthToken(gomock.Any()).Return("minted-jwt-token")
		mockInstallRepo.EXPECT().Insert(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, rec *domain.AgentInstallTokenRecord) error {
			assert.Equal(t, workspaceID, rec.WorkspaceID)
			assert.Equal(t, ownerID, rec.CreatedBy)
			assert.NotEmpty(t, rec.TokenHash)
			assert.NotEmpty(t, rec.EncryptedAPIKey)
			assert.True(t, rec.ExpiresAt.After(rec.CreatedAt))
			return nil
		})

		rawToken, meta, err := service.CreateAgentInstallToken(ctx, workspaceID)
		require.NoError(t, err)
		assert.NotEmpty(t, rawToken)
		assert.Equal(t, workspaceID, meta.WorkspaceID)
		assert.Equal(t, ownerID, meta.CreatedBy)
		assert.WithinDuration(t, meta.CreatedAt.Add(10*time.Minute), meta.ExpiresAt, time.Second)
	})

	t.Run("plain member refused (403)", func(t *testing.T) {
		member := &domain.User{ID: "member-1", Type: domain.UserTypeUser}
		memberWorkspace := &domain.UserWorkspace{UserID: "member-1", WorkspaceID: workspaceID, Role: "member"}

		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, member, nil, nil)
		mockRepo.EXPECT().GetUserWorkspace(ctx, "member-1", workspaceID).Return(memberWorkspace, nil)
		mockLogger.EXPECT().WithField("workspace_id", workspaceID).Return(mockLogger)
		mockLogger.EXPECT().WithField("user_id", "member-1").Return(mockLogger)
		mockLogger.EXPECT().Error("Requester is not the workspace owner")

		_, _, err := service.CreateAgentInstallToken(ctx, workspaceID)
		require.Error(t, err)
		assert.IsType(t, &domain.ErrUnauthorized{}, err)
	})

	t.Run("revokes the freshly-minted key if the token insert fails", func(t *testing.T) {
		owner := &domain.User{ID: ownerID, Type: domain.UserTypeUser}
		ownerWorkspace := &domain.UserWorkspace{UserID: ownerID, WorkspaceID: workspaceID, Role: "owner"}
		var mintedUserID string

		// 1st AuthenticateUserForWorkspace/GetUserWorkspace: CreateAgentInstallToken's
		// own authorization check. 2nd: the NESTED call it makes into
		// RevokeAPIKey as cleanup once Insert fails below — RevokeAPIKey
		// re-authenticates independently, it doesn't trust the caller's context.
		mockAuthService.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, owner, nil, nil).Times(2)
		mockRepo.EXPECT().GetUserWorkspace(ctx, ownerID, workspaceID).Return(ownerWorkspace, nil).Times(2)
		mockUserRepo.EXPECT().CreateUser(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, u *domain.User) error {
			mintedUserID = u.ID
			return nil
		})
		mockRepo.EXPECT().AddUserToWorkspace(ctx, gomock.Any()).Return(nil)
		mockAuthService.EXPECT().GenerateAPIAuthToken(gomock.Any()).Return("minted-jwt-token")
		mockInstallRepo.EXPECT().Insert(ctx, gomock.Any()).Return(errors.New("db down"))

		// Cleanup path: RevokeAPIKey(ctx, workspaceID, mintedUserID) runs its
		// own full authorization + type checks before deleting the orphan.
		mockUserService.EXPECT().GetUserByID(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, userID string) (*domain.User, error) {
			assert.Equal(t, mintedUserID, userID)
			return &domain.User{ID: userID, Type: domain.UserTypeAPIKey}, nil
		})
		mockRepo.EXPECT().RemoveUserFromWorkspace(ctx, gomock.Any(), workspaceID).DoAndReturn(func(_ context.Context, userID, _ string) error {
			assert.Equal(t, mintedUserID, userID)
			return nil
		})
		mockUserRepo.EXPECT().Delete(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, userID string) error {
			assert.Equal(t, mintedUserID, userID)
			return nil
		})
		mockLogger.EXPECT().WithField("user_id", gomock.Any()).Return(mockLogger)
		mockLogger.EXPECT().Info("API key revoked successfully")

		_, _, err := service.CreateAgentInstallToken(ctx, workspaceID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to persist install token")
		assert.NotEmpty(t, mintedUserID)
	})
}

func TestWorkspaceService_ExchangeAgentInstallToken(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	service, _, _, _, _, _, mockInstallRepo := newAgentAPITestService(ctrl)
	ctx := context.Background()

	t.Run("valid token returns decrypted credentials", func(t *testing.T) {
		encrypted, err := crypto.EncryptString("jwt-token-value", "secret_key_for_tests_32_bytes_ok")
		require.NoError(t, err)

		mockInstallRepo.EXPECT().ClaimByHash(ctx, gomock.Any(), gomock.Any()).Return(&domain.AgentInstallTokenRecord{
			WorkspaceID:     "ws-1",
			EncryptedAPIKey: encrypted,
		}, nil)

		creds, err := service.ExchangeAgentInstallToken(ctx, "some-raw-token")
		require.NoError(t, err)
		assert.Equal(t, "jwt-token-value", creds.APIKey)
		assert.Equal(t, "ws-1", creds.WorkspaceID)
		assert.Equal(t, "https://notifuse.app.veridian.site", creds.APIURL)
	})

	t.Run("reused token refused", func(t *testing.T) {
		mockInstallRepo.EXPECT().ClaimByHash(ctx, gomock.Any(), gomock.Any()).Return(nil, domain.ErrAgentInstallTokenUsed)

		_, err := service.ExchangeAgentInstallToken(ctx, "already-used-token")
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrAgentInstallTokenUsed)
	})

	t.Run("expired token refused", func(t *testing.T) {
		mockInstallRepo.EXPECT().ClaimByHash(ctx, gomock.Any(), gomock.Any()).Return(nil, domain.ErrAgentInstallTokenExpired)

		_, err := service.ExchangeAgentInstallToken(ctx, "expired-token")
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrAgentInstallTokenExpired)
	})

	t.Run("unknown token refused", func(t *testing.T) {
		mockInstallRepo.EXPECT().ClaimByHash(ctx, gomock.Any(), gomock.Any()).Return(nil, domain.ErrAgentInstallTokenNotFound)

		_, err := service.ExchangeAgentInstallToken(ctx, "unknown-token")
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrAgentInstallTokenNotFound)
	})

	t.Run("empty token refused without hitting the repo", func(t *testing.T) {
		_, err := service.ExchangeAgentInstallToken(ctx, "")
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrAgentInstallTokenNotFound)
	})
}

// --- Lot 2 « vérité d'un profil » : exclusivité commercial / transactionnel,
// lien profil -> IMAP ---

func newLot2WorkspaceService(t *testing.T) (*WorkspaceService, *mocks.MockWorkspaceRepository, *mocks.MockAuthService) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	mockRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockAuthService := mocks.NewMockAuthService(ctrl)
	service := NewWorkspaceService(
		mockRepo, mocks.NewMockUserRepository(ctrl), mocks.NewMockTaskRepository(ctrl), mockLogger,
		mocks.NewMockUserServiceInterface(ctrl), mockAuthService, pkgmocks.NewMockMailer(ctrl),
		&config.Config{RootEmail: "test@example.com"}, mocks.NewMockContactService(ctrl), mocks.NewMockListService(ctrl),
		mocks.NewMockContactListService(ctrl), mocks.NewMockTemplateService(ctrl), mocks.NewMockWebhookRegistrationService(ctrl),
		"secret_key", &SupabaseService{}, &DNSVerificationService{}, &BlogService{},
	)
	service.SetEmailIntegrationLifecycleRepository(&emailIntegrationLifecycleRepoStub{})
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	return service, mockRepo, mockAuthService
}

func lot2ExpectOwner(ctx context.Context, repo *mocks.MockWorkspaceRepository, auth *mocks.MockAuthService, workspaceID string) {
	auth.EXPECT().AuthenticateUserForWorkspace(ctx, workspaceID).Return(ctx, &domain.User{ID: "owner"}, nil, nil)
	repo.EXPECT().GetUserWorkspace(ctx, "owner", workspaceID).Return(&domain.UserWorkspace{UserID: "owner", WorkspaceID: workspaceID, Role: "owner"}, nil)
}

func lot2SMTPIntegration(id string) domain.Integration {
	return domain.Integration{
		ID: id, Name: id, Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 25,
			SMTP:    &domain.SMTPSettings{Host: "smtp.example.com", Port: 587, Username: "u", Password: "p", UseTLS: true},
			Senders: []domain.EmailSender{domain.NewEmailSender("hello@example.com", "Sender")},
		},
	}
}

func lot2Settings(transactionalID string, pool ...string) domain.WorkspaceSettings {
	return domain.WorkspaceSettings{
		Timezone: "UTC", DefaultLanguage: "en", Languages: []string{"en"},
		TransactionalEmailProviderID:      transactionalID,
		VeridianMarketingEmailProviderIDs: pool,
	}
}

func TestWorkspaceService_UpdateWorkspace_RefusesProfileBothCommercialAndTransactional(t *testing.T) {
	ctx := context.Background()
	service, repo, auth := newLot2WorkspaceService(t)
	verified := time.Now().Add(-time.Hour)
	a, b := lot2SMTPIntegration("a"), lot2SMTPIntegration("b")
	a.EmailProvider.VeridianTransportVerifiedAt, b.EmailProvider.VeridianTransportVerifiedAt = &verified, &verified
	existing := &domain.Workspace{ID: "ws", Name: "W", Settings: lot2Settings("b", "a"), Integrations: []domain.Integration{a, b}}

	lot2ExpectOwner(ctx, repo, auth, "ws")
	repo.EXPECT().GetByID(ctx, "ws").Return(existing, nil)
	// Aucun Update : la règle bloque avant l'écriture.

	// On tente de mettre le profil transactionnel "b" dans le pool commercial.
	_, err := service.UpdateWorkspace(ctx, "ws", "W", lot2Settings("b", "a", "b"))
	require.Error(t, err)
	var validation domain.ValidationError
	require.ErrorAs(t, err, &validation, "doit sortir en 400")
	assert.Contains(t, validation.Message, "b")
}

func TestWorkspaceService_UpdateWorkspace_RefusesTransactionalProfileAlreadyInPool(t *testing.T) {
	ctx := context.Background()
	service, repo, auth := newLot2WorkspaceService(t)
	verified := time.Now().Add(-time.Hour)
	a, b := lot2SMTPIntegration("a"), lot2SMTPIntegration("b")
	a.EmailProvider.VeridianTransportVerifiedAt, b.EmailProvider.VeridianTransportVerifiedAt = &verified, &verified
	existing := &domain.Workspace{ID: "ws", Name: "W", Settings: lot2Settings("", "a", "b"), Integrations: []domain.Integration{a, b}}

	lot2ExpectOwner(ctx, repo, auth, "ws")
	repo.EXPECT().GetByID(ctx, "ws").Return(existing, nil)

	_, err := service.UpdateWorkspace(ctx, "ws", "W", lot2Settings("a", "a", "b"))
	var validation domain.ValidationError
	require.ErrorAs(t, err, &validation)
}

func TestWorkspaceService_UpdateWorkspace_AllowsDisjointUsages(t *testing.T) {
	ctx := context.Background()
	service, repo, auth := newLot2WorkspaceService(t)
	verified := time.Now().Add(-time.Hour)
	a, b := lot2SMTPIntegration("a"), lot2SMTPIntegration("b")
	a.EmailProvider.VeridianTransportVerifiedAt, b.EmailProvider.VeridianTransportVerifiedAt = &verified, &verified
	existing := &domain.Workspace{ID: "ws", Name: "W", Settings: lot2Settings("", "a"), Integrations: []domain.Integration{a, b}}

	lot2ExpectOwner(ctx, repo, auth, "ws")
	repo.EXPECT().GetByID(ctx, "ws").Return(existing, nil)
	repo.EXPECT().Update(ctx, gomock.Any()).Return(nil)

	_, err := service.UpdateWorkspace(ctx, "ws", "W", lot2Settings("b", "a"))
	require.NoError(t, err)
}

// Les réglages de l'espace mettent aussi une boîte en prospection : celle qui le devient reçoit des heures d'envoi, celle qui l'était garde les siennes
// (aucune). Une boîte transactionnelle n'en reçoit pas. Vu en production le 02/01/2027 : un client envoyait à une heure du matin.
func TestWorkspaceService_UpdateWorkspace_NewCommercialProfileGetsSendingHours(t *testing.T) {
	ctx := context.Background()
	service, repo, auth := newLot2WorkspaceService(t)
	verified := time.Now().Add(-time.Hour)
	a, b, c := lot2SMTPIntegration("a"), lot2SMTPIntegration("b"), lot2SMTPIntegration("c")
	a.EmailProvider.VeridianTransportVerifiedAt, b.EmailProvider.VeridianTransportVerifiedAt, c.EmailProvider.VeridianTransportVerifiedAt = &verified, &verified, &verified
	existing := &domain.Workspace{ID: "ws", Name: "W", Settings: lot2Settings("", "a"), Integrations: []domain.Integration{a, b, c}}

	lot2ExpectOwner(ctx, repo, auth, "ws")
	repo.EXPECT().GetByID(ctx, "ws").Return(existing, nil)
	repo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, w *domain.Workspace) error {
		require.Nil(t, w.Integrations[0].EmailProvider.VeridianSendingWindow, "déjà en prospection : inchangée")
		require.True(t, w.Integrations[1].EmailProvider.VeridianSendingWindow.IsValid())
		require.Nil(t, w.Integrations[2].EmailProvider.VeridianSendingWindow, "transactionnelle")
		return nil
	})
	_, err := service.UpdateWorkspace(ctx, "ws", "W", lot2Settings("c", "a", "b"))
	require.NoError(t, err)
}

func TestWorkspaceService_UpdateWorkspace_ExistingViolationDoesNotBlockUnrelatedChanges(t *testing.T) {
	ctx := context.Background()
	service, repo, auth := newLot2WorkspaceService(t)
	verified := time.Now().Add(-time.Hour)
	a := lot2SMTPIntegration("a")
	a.EmailProvider.VeridianTransportVerifiedAt = &verified
	// Workspace deja en violation : "a" est dans le pool ET transactionnel.
	existing := &domain.Workspace{ID: "ws", Name: "W", Settings: lot2Settings("a", "a"), Integrations: []domain.Integration{a}}

	lot2ExpectOwner(ctx, repo, auth, "ws")
	repo.EXPECT().GetByID(ctx, "ws").Return(existing, nil)
	repo.EXPECT().Update(ctx, gomock.Any()).Return(nil)

	changed := lot2Settings("a", "a")
	changed.WebsiteURL = "https://example.com"
	_, err := service.UpdateWorkspace(ctx, "ws", "W renomme", changed)
	require.NoError(t, err, "un autre réglage reste modifiable : la violation est listée par l'overview, pas imposée ici")
}

func TestWorkspaceService_UpdateIntegration_ReturnIMAPLink(t *testing.T) {
	ctx := context.Background()
	imap := domain.Integration{ID: "imap", Name: "Return", Type: domain.IntegrationTypeIMAP, IMAPSettings: &domain.IMAPSettings{Host: "imap.example.com", Port: 993, Username: "r@example.com", EncryptedPassword: "x", UseTLS: true}}

	newReq := func(link string, paused bool) domain.UpdateIntegrationRequest {
		provider := lot2SMTPIntegration("p").EmailProvider
		provider.VeridianReturnIMAPIntegrationID = link
		provider.VeridianPaused = paused
		return domain.UpdateIntegrationRequest{WorkspaceID: "ws", IntegrationID: "p", Name: "p", Provider: provider}
	}

	t.Run("lien vers un IMAP du workspace : accepté et persisté, pause persistée", func(t *testing.T) {
		service, repo, auth := newLot2WorkspaceService(t)
		lot2ExpectOwner(ctx, repo, auth, "ws")
		repo.EXPECT().GetByID(ctx, "ws").Return(&domain.Workspace{ID: "ws", Integrations: []domain.Integration{lot2SMTPIntegration("p"), imap}}, nil)
		repo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, w *domain.Workspace) error {
			saved := w.GetIntegrationByID("p")
			assert.Equal(t, "imap", saved.EmailProvider.VeridianReturnIMAPIntegrationID)
			assert.True(t, saved.EmailProvider.VeridianPaused)
			return nil
		})
		require.NoError(t, service.UpdateIntegration(ctx, newReq("imap", true)))
	})

	t.Run("lien vers une intégration inexistante : 400", func(t *testing.T) {
		service, repo, auth := newLot2WorkspaceService(t)
		lot2ExpectOwner(ctx, repo, auth, "ws")
		repo.EXPECT().GetByID(ctx, "ws").Return(&domain.Workspace{ID: "ws", Integrations: []domain.Integration{lot2SMTPIntegration("p"), imap}}, nil)
		err := service.UpdateIntegration(ctx, newReq("fantome", false))
		var validation domain.ValidationError
		require.ErrorAs(t, err, &validation)
	})

	t.Run("lien vers un profil d'envoi (pas un IMAP) : 400", func(t *testing.T) {
		service, repo, auth := newLot2WorkspaceService(t)
		lot2ExpectOwner(ctx, repo, auth, "ws")
		repo.EXPECT().GetByID(ctx, "ws").Return(&domain.Workspace{ID: "ws", Integrations: []domain.Integration{lot2SMTPIntegration("p"), lot2SMTPIntegration("q")}}, nil)
		err := service.UpdateIntegration(ctx, newReq("q", false))
		var validation domain.ValidationError
		require.ErrorAs(t, err, &validation)
	})
}

func TestWorkspaceService_DeleteIntegration_ClearsReturnIMAPLinks(t *testing.T) {
	ctx := context.Background()
	service, repo, auth := newLot2WorkspaceService(t)
	linked := lot2SMTPIntegration("p")
	linked.EmailProvider.VeridianReturnIMAPIntegrationID = "imap"
	imap := domain.Integration{ID: "imap", Name: "Return", Type: domain.IntegrationTypeIMAP, IMAPSettings: &domain.IMAPSettings{Host: "imap.example.com", Port: 993, Username: "r@example.com", UseTLS: true}}

	lot2ExpectOwner(ctx, repo, auth, "ws")
	repo.EXPECT().GetByID(ctx, "ws").Return(&domain.Workspace{ID: "ws", Settings: lot2Settings(""), Integrations: []domain.Integration{linked, imap}}, nil)
	repo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, w *domain.Workspace) error {
		require.Len(t, w.Integrations, 1)
		assert.Empty(t, w.GetIntegrationByID("p").EmailProvider.VeridianReturnIMAPIntegrationID, "pas de lien pendant vers une boite supprimée")
		return nil
	})
	require.NoError(t, service.DeleteIntegration(ctx, "ws", "imap"))
}

// Fiche 62 : le niveau du journal des decisions n'est pas dans le formulaire de la console.
// Une sauvegarde qui ne le porte pas ne doit PAS le remettre a zero ; une valeur portee est
// normalisee (inconnu -> "transitions").
func TestWorkspaceService_UpdateWorkspace_VeridianDecisionLogLevel(t *testing.T) {
	cases := []struct {
		name     string
		existing string
		sent     string
		want     string
	}{
		{"absent de la sauvegarde -> le niveau existant est conserve", domain.VeridianDecisionLogAll, "", domain.VeridianDecisionLogAll},
		{"absent, niveau off conserve", domain.VeridianDecisionLogOff, "", domain.VeridianDecisionLogOff},
		{"porte -> remplace", domain.VeridianDecisionLogTransitions, domain.VeridianDecisionLogAll, domain.VeridianDecisionLogAll},
		{"porte off -> off", domain.VeridianDecisionLogAll, domain.VeridianDecisionLogOff, domain.VeridianDecisionLogOff},
		{"valeur inconnue -> normalisee en transitions", domain.VeridianDecisionLogAll, "verbose", domain.VeridianDecisionLogTransitions},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			service, repo, auth := newLot2WorkspaceService(t)
			existing := &domain.Workspace{ID: "ws", Name: "W", Settings: domain.WorkspaceSettings{
				Timezone: "UTC", VeridianDecisionLogLevel: tc.existing,
			}}
			lot2ExpectOwner(ctx, repo, auth, "ws")
			repo.EXPECT().GetByID(ctx, "ws").Return(existing, nil)
			var saved *domain.Workspace
			repo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(
				func(_ context.Context, w *domain.Workspace) error { saved = w; return nil })

			settings := domain.WorkspaceSettings{
				Timezone: "UTC", DefaultLanguage: "en", Languages: []string{"en"},
				VeridianDecisionLogLevel: tc.sent,
			}
			_, err := service.UpdateWorkspace(ctx, "ws", "W", settings)
			require.NoError(t, err)
			require.NotNil(t, saved)
			assert.Equal(t, tc.want, saved.Settings.VeridianDecisionLogLevel)
		})
	}
}

// Parcours complet par le service : cle du workspace, cle d'un autre workspace, lecture seule.
func TestWorkspaceService_IntegrationsByAPIKey(t *testing.T) {
	ctx := context.Background()
	keyUser := &domain.User{ID: "key-a", Type: domain.UserTypeAPIKey}
	newProvider := func() domain.EmailProvider { return lot2SMTPIntegration("p").EmailProvider }
	var denied *domain.ErrUnauthorized

	t.Run("cle du workspace en ecriture : cree un profil SMTP", func(t *testing.T) {
		svc, repo, auth := newLot2WorkspaceService(t)
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, keyUser, nil, nil)
		repo.EXPECT().GetUserWorkspace(ctx, "key-a", "ws").Return(&domain.UserWorkspace{UserID: "key-a", WorkspaceID: "ws", Role: "member", Permissions: domain.FullPermissions}, nil)
		repo.EXPECT().GetByID(ctx, "ws").Return(&domain.Workspace{ID: "ws"}, nil)
		repo.EXPECT().Update(ctx, gomock.Any()).Return(nil)
		id, err := svc.CreateIntegration(ctx, domain.CreateIntegrationRequest{WorkspaceID: "ws", Name: "n", Type: domain.IntegrationTypeEmail, Provider: newProvider()})
		require.NoError(t, err)
		assert.NotEmpty(t, id)
	})

	t.Run("cle d'un AUTRE workspace : refusee par l'authentification, rien n'est lu ni ecrit", func(t *testing.T) {
		svc, _, auth := newLot2WorkspaceService(t)
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws-b").Return(ctx, nil, nil, &domain.ErrUnauthorized{Message: "user is not authorized for this workspace"}).Times(2)
		_, err := svc.CreateIntegration(ctx, domain.CreateIntegrationRequest{WorkspaceID: "ws-b", Name: "n", Type: domain.IntegrationTypeEmail, Provider: newProvider()})
		require.ErrorAs(t, err, &denied)
		err = svc.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{WorkspaceID: "ws-b", IntegrationID: "p", Name: "n", Provider: newProvider()})
		require.ErrorAs(t, err, &denied)
	})

	t.Run("cle en lecture seule : refusee en creation et en modification", func(t *testing.T) {
		svc, repo, auth := newLot2WorkspaceService(t)
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, keyUser, nil, nil).Times(2)
		repo.EXPECT().GetUserWorkspace(ctx, "key-a", "ws").Return(authzKeyWith(false, true), nil).Times(2)
		_, err := svc.CreateIntegration(ctx, domain.CreateIntegrationRequest{WorkspaceID: "ws", Name: "n", Type: domain.IntegrationTypeEmail, Provider: newProvider()})
		require.ErrorAs(t, err, &denied)
		err = svc.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{WorkspaceID: "ws", IntegrationID: "p", Name: "n", Provider: newProvider()})
		require.ErrorAs(t, err, &denied)
	})

	t.Run("cle en ecriture : pas d'integration LLM, et jamais de suppression", func(t *testing.T) {
		svc, repo, auth := newLot2WorkspaceService(t)
		llm := domain.Integration{ID: "l", Name: "l", Type: domain.IntegrationTypeLLM}
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, keyUser, nil, nil).Times(2)
		repo.EXPECT().GetUserWorkspace(ctx, "key-a", "ws").Return(authzKeyWith(true, true), nil).Times(2)
		repo.EXPECT().GetByID(ctx, "ws").Return(&domain.Workspace{ID: "ws", Integrations: []domain.Integration{llm}}, nil)
		err := svc.UpdateIntegration(ctx, domain.UpdateIntegrationRequest{WorkspaceID: "ws", IntegrationID: "l", Name: "x"})
		require.ErrorAs(t, err, &denied)
		err = svc.DeleteIntegration(ctx, "ws", "p")
		require.ErrorAs(t, err, &denied)
	})

	t.Run("erreur d'authentification quelconque : propagee", func(t *testing.T) {
		svc, _, auth := newLot2WorkspaceService(t)
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, nil, nil, errors.New("boom"))
		_, err := svc.CreateIntegration(ctx, domain.CreateIntegrationRequest{WorkspaceID: "ws", Type: domain.IntegrationTypeEmail})
		require.Error(t, err)
	})
}

// Rôle admin (fiche 95) : UpdateWorkspace passe le contrôle pour un admin, jamais pour un membre à tous droits.
func TestWorkspaceService_UpdateWorkspace_AdminRole(t *testing.T) {
	for role, allowed := range map[string]bool{"owner": true, "admin": true, "member": false} {
		h := newRoleHarness(t, role, true)
		if allowed {
			h.repo.EXPECT().GetByID(gomock.Any(), "ws").Return(nil, errStop).Times(1)
		}
		_, err := h.s.UpdateWorkspace(context.Background(), "ws", "n", domain.WorkspaceSettings{})
		require.Error(t, err, role)
		assert.Equal(t, allowed, errors.Is(err, errStop), role)
	}
}

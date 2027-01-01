package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testSecretKey = "test-secret-key-for-encryption-tests"

// StringArrayConverter is a custom ValueConverter for pq.StringArray to handle it in sqlmock.
// This is needed because sqlmock doesn't natively support PostgreSQL array types.
//
// Usage in tests:
//   - Use pq.Array(value) when expecting array arguments in WithArgs()
//   - Use "{}" string format for empty arrays in mock return rows (AddRow)
type StringArrayConverter struct{}

// ConvertValue converts pq.StringArray to a driver.Value for sqlmock compatibility.
func (s StringArrayConverter) ConvertValue(v interface{}) (driver.Value, error) {
	switch x := v.(type) {
	case pq.StringArray:
		return x, nil
	default:
		return driver.DefaultParameterConverter.ConvertValue(v)
	}
}

func setupMessageHistoryTest(t *testing.T) (*mocks.MockWorkspaceRepository, domain.MessageHistoryRepository, sqlmock.Sqlmock, *sql.DB, func()) {
	ctrl := gomock.NewController(t)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)

	// Create a real DB connection with sqlmock.
	// The custom ValueConverter helps sqlmock handle pq.StringArray types.
	db, mock, err := sqlmock.New(sqlmock.ValueConverterOption(StringArrayConverter{}))
	require.NoError(t, err)

	repo := NewMessageHistoryRepository(mockWorkspaceRepo)

	// Set up cleanup function
	cleanup := func() {
		_ = db.Close()
		ctrl.Finish()
	}

	return mockWorkspaceRepo, repo, mock, db, cleanup
}

func createSampleMessageHistory() *domain.MessageHistory {
	// Use a fixed timestamp to avoid timing issues in CI
	now := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	externalID := "ext-123"
	broadcastID := "broadcast-123"
	messageData := domain.MessageData{
		Data: map[string]interface{}{
			"subject": "Test Subject",
			"body":    "Test Body",
		},
	}

	return &domain.MessageHistory{
		ID:              "msg-123",
		ExternalID:      &externalID,
		ContactEmail:    "test@example.com",
		BroadcastID:     &broadcastID,
		ListID:          nil, // No list
		TemplateID:      "template-123",
		TemplateVersion: 1,
		Channel:         "email",
		StatusInfo:      nil,
		MessageData:     messageData,
		SentAt:          &now,
		DeliveredAt:     nil,
		FailedAt:        nil,
		OpenedAt:        nil,
		ClickedAt:       nil,
		BouncedAt:       nil,
		ComplainedAt:    nil,
		UnsubscribedAt:  nil,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
}

func TestMessageHistoryRepository_Create(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	message := createSampleMessageHistory()

	t.Run("successful creation", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectExec(`INSERT INTO message_history`).
			WithArgs(
				message.ID,
				message.ExternalID,
				message.ContactEmail,
				message.BroadcastID,
				message.AutomationID,
				message.TransactionalNotificationID,
				message.ListID,
				message.TemplateID,
				message.TemplateVersion,
				message.Channel,
				message.StatusInfo,
				sqlmock.AnyArg(), // message_data
				sqlmock.AnyArg(), // channel_options
				sqlmock.AnyArg(), // attachments
				message.SentAt,
				message.DeliveredAt,
				message.FailedAt,
				message.OpenedAt,
				message.ClickedAt,
				message.BouncedAt,
				message.ComplainedAt,
				message.UnsubscribedAt,
				message.CreatedAt,
				message.UpdatedAt,
				message.VeridianContentHash,
				message.VeridianSenderEmail,
				message.VeridianProviderClass,
				message.VeridianProfileID,
				message.VeridianMessageType,
			).
			WillReturnResult(sqlmock.NewResult(1, 1))

		err := repo.Create(ctx, workspaceID, testSecretKey, message)
		require.NoError(t, err)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.Create(ctx, workspaceID, testSecretKey, message)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("execution error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectExec(`INSERT INTO message_history`).
			WithArgs(
				message.ID,
				message.ExternalID,
				message.ContactEmail,
				message.BroadcastID,
				message.AutomationID,
				message.TransactionalNotificationID,
				message.ListID,
				message.TemplateID,
				message.TemplateVersion,
				message.Channel,
				message.StatusInfo,
				sqlmock.AnyArg(), // message_data
				sqlmock.AnyArg(), // channel_options
				sqlmock.AnyArg(), // attachments
				message.SentAt,
				message.DeliveredAt,
				message.FailedAt,
				message.OpenedAt,
				message.ClickedAt,
				message.BouncedAt,
				message.ComplainedAt,
				message.UnsubscribedAt,
				message.CreatedAt,
				message.UpdatedAt,
				message.VeridianContentHash,
				message.VeridianSenderEmail,
				message.VeridianProviderClass,
			).
			WillReturnError(errors.New("execution error"))

		err := repo.Create(ctx, workspaceID, testSecretKey, message)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to create message history")
	})
}

func TestMessageHistoryRepository_UpsertRefreshesSentAtOnRetry(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	message := createSampleMessageHistory()
	refreshedSentAt := message.SentAt.Add(24 * time.Hour)
	message.SentAt = &refreshedSentAt
	message.UpdatedAt = refreshedSentAt

	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), workspaceID).
		Return(db, nil)

	mock.ExpectExec(`(?s)INSERT INTO message_history.*ON CONFLICT ON CONSTRAINT message_history_pkey DO UPDATE SET.*sent_at = EXCLUDED.sent_at`).
		WithArgs(
			message.ID,
			message.ExternalID,
			message.ContactEmail,
			message.BroadcastID,
			message.AutomationID,
			message.TransactionalNotificationID,
			message.ListID,
			message.TemplateID,
			message.TemplateVersion,
			message.Channel,
			message.StatusInfo,
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			message.SentAt,
			message.DeliveredAt,
			message.FailedAt,
			message.OpenedAt,
			message.ClickedAt,
			message.BouncedAt,
			message.ComplainedAt,
			message.UnsubscribedAt,
			message.CreatedAt,
			message.UpdatedAt,
			message.VeridianContentHash,
			message.VeridianSenderEmail,
			message.VeridianProviderClass,
			message.VeridianProfileID,
			message.VeridianMessageType,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	require.NoError(t, repo.Upsert(ctx, workspaceID, testSecretKey, message))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageHistoryRepository_Update(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	message := createSampleMessageHistory()

	t.Run("successful update", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE message_history SET`).
			WithArgs(
				message.ID,
				message.ExternalID,
				message.ContactEmail,
				message.BroadcastID,
				message.AutomationID,
				message.TransactionalNotificationID,
				message.ListID,
				message.TemplateID,
				message.TemplateVersion,
				message.Channel,
				message.StatusInfo,
				sqlmock.AnyArg(), // message_data
				sqlmock.AnyArg(), // channel_options
				sqlmock.AnyArg(), // attachments
				message.SentAt,
				message.DeliveredAt,
				message.FailedAt,
				message.OpenedAt,
				message.ClickedAt,
				message.BouncedAt,
				message.ComplainedAt,
				message.UnsubscribedAt,
				sqlmock.AnyArg(), // updated_at
			).
			WillReturnResult(sqlmock.NewResult(1, 1))

		err := repo.Update(ctx, workspaceID, testSecretKey, message)
		require.NoError(t, err)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.Update(ctx, workspaceID, testSecretKey, message)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("execution error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE message_history SET`).
			WithArgs(
				message.ID,
				message.ExternalID,
				message.ContactEmail,
				message.BroadcastID,
				message.AutomationID,
				message.TransactionalNotificationID,
				message.ListID,
				message.TemplateID,
				message.TemplateVersion,
				message.Channel,
				message.StatusInfo,
				sqlmock.AnyArg(), // message_data
				sqlmock.AnyArg(), // channel_options
				sqlmock.AnyArg(), // attachments
				message.SentAt,
				message.DeliveredAt,
				message.FailedAt,
				message.OpenedAt,
				message.ClickedAt,
				message.BouncedAt,
				message.ComplainedAt,
				message.UnsubscribedAt,
				sqlmock.AnyArg(), // updated_at
			).
			WillReturnError(errors.New("execution error"))

		err := repo.Update(ctx, workspaceID, testSecretKey, message)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to update message history")
	})
}

// plaintextAbsent matches a message_data argument that must NOT carry the
// clear-text template variables (magic codes, tokens) and must be encrypted.
type plaintextAbsent struct {
	t         *testing.T
	forbidden string
}

func (p plaintextAbsent) Match(v driver.Value) bool {
	var raw string
	switch x := v.(type) {
	case []byte:
		raw = string(x)
	case string:
		raw = x
	default:
		return false
	}
	return !strings.Contains(raw, p.forbidden) && strings.Contains(raw, "_encrypted")
}

// TestMessageHistoryRepository_UpdateEncryptsMessageData verrouille le défaut
// message_data : Create et Upsert chiffrent, Update écrivait les variables du
// template (codes magiques, jetons) en clair après l'envoi.
func TestMessageHistoryRepository_UpdateEncryptsMessageData(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	message := createSampleMessageHistory()
	message.MessageData = domain.MessageData{
		Data: map[string]interface{}{"code": "738291"},
	}

	mockWorkspaceRepo.EXPECT().
		GetConnection(gomock.Any(), workspaceID).
		Return(db, nil)

	mock.ExpectExec(`UPDATE message_history SET`).
		WithArgs(
			message.ID,
			message.ExternalID,
			message.ContactEmail,
			message.BroadcastID,
			message.AutomationID,
			message.TransactionalNotificationID,
			message.ListID,
			message.TemplateID,
			message.TemplateVersion,
			message.Channel,
			message.StatusInfo,
			plaintextAbsent{t: t, forbidden: "738291"}, // message_data
			sqlmock.AnyArg(),                           // channel_options
			sqlmock.AnyArg(),                           // attachments
			message.SentAt,
			message.DeliveredAt,
			message.FailedAt,
			message.OpenedAt,
			message.ClickedAt,
			message.BouncedAt,
			message.ComplainedAt,
			message.UnsubscribedAt,
			sqlmock.AnyArg(), // updated_at
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	err := repo.Update(ctx, workspaceID, testSecretKey, message)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	// Le message en mémoire de l'appelant reste en clair (copie chiffrée uniquement en écriture).
	assert.Equal(t, "738291", message.MessageData.Data["code"])
}

func TestMessageHistoryRepository_Get(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	messageID := "msg-123"
	message := createSampleMessageHistory()

	// Convert the MessageData to JSON for proper DB response mocking
	messageDataJSON, _ := json.Marshal(message.MessageData)

	t.Run("successful retrieval", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).AddRow(
			message.ID,
			message.ExternalID,
			message.ContactEmail,
			message.BroadcastID,
			message.AutomationID,
			nil, // transactional_notification_id
			nil, // list_id (empty array)
			message.TemplateID,
			message.TemplateVersion,
			message.Channel,
			message.StatusInfo,
			messageDataJSON, // Use the actual JSON bytes
			nil,             // channel_options (null)
			[]byte("[]"),    // attachments (empty array)
			message.SentAt,
			message.DeliveredAt,
			message.FailedAt,
			message.OpenedAt,
			message.ClickedAt,
			message.BouncedAt,
			message.ComplainedAt,
			message.UnsubscribedAt,
			message.CreatedAt,
			message.UpdatedAt,
		)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE id = \$1`).
			WithArgs(messageID).
			WillReturnRows(rows)

		result, err := repo.Get(ctx, workspaceID, testSecretKey, messageID)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, message.ID, result.ID)
		assert.Equal(t, message.ContactEmail, result.ContactEmail)
		assert.Equal(t, *message.BroadcastID, *result.BroadcastID)
	})

	t.Run("not found", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE id = \$1`).
			WithArgs(messageID).
			WillReturnError(sql.ErrNoRows)

		result, err := repo.Get(ctx, workspaceID, testSecretKey, messageID)
		require.Error(t, err)
		require.Nil(t, result)
		require.Contains(t, err.Error(), "message history with id msg-123 not found")
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		result, err := repo.Get(ctx, workspaceID, testSecretKey, messageID)
		require.Error(t, err)
		require.Nil(t, result)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("scan error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
		}).AddRow(
			message.ID,
			message.ExternalID,
			message.ContactEmail,
			message.BroadcastID,
			message.AutomationID,
			nil, // transactional_notification_id
			nil, // list_id (empty array)
			message.TemplateID,
			message.TemplateVersion,
		) // Incomplete row to cause scan error

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE id = \$1`).
			WithArgs(messageID).
			WillReturnRows(rows)

		result, err := repo.Get(ctx, workspaceID, testSecretKey, messageID)
		require.Error(t, err)
		require.Nil(t, result)
		require.Contains(t, err.Error(), "failed to get message history")
	})
}

func TestMessageHistoryRepository_GetByExternalID(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	externalID := "ext-123"
	message := createSampleMessageHistory()

	// Convert the MessageData to JSON for proper DB response mocking
	messageDataJSON, _ := json.Marshal(message.MessageData)

	t.Run("successful retrieval", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).AddRow(
			message.ID,
			message.ExternalID,
			message.ContactEmail,
			message.BroadcastID,
			message.AutomationID,
			nil, // transactional_notification_id
			nil, // list_id (empty array)
			message.TemplateID,
			message.TemplateVersion,
			message.Channel,
			message.StatusInfo,
			messageDataJSON, // Use the actual JSON bytes
			nil,             // channel_options (null)
			[]byte("[]"),    // attachments (empty array)
			message.SentAt,
			message.DeliveredAt,
			message.FailedAt,
			message.OpenedAt,
			message.ClickedAt,
			message.BouncedAt,
			message.ComplainedAt,
			message.UnsubscribedAt,
			message.CreatedAt,
			message.UpdatedAt,
		)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE external_id = \$1`).
			WithArgs(externalID).
			WillReturnRows(rows)

		result, err := repo.GetByExternalID(ctx, workspaceID, testSecretKey, externalID)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, message.ID, result.ID)
		assert.Equal(t, message.ContactEmail, result.ContactEmail)
		assert.Equal(t, *message.ExternalID, *result.ExternalID)
	})

	t.Run("not found", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE external_id = \$1`).
			WithArgs(externalID).
			WillReturnError(sql.ErrNoRows)

		result, err := repo.GetByExternalID(ctx, workspaceID, testSecretKey, externalID)
		require.Error(t, err)
		require.Nil(t, result)
		require.Contains(t, err.Error(), "message history with external_id ext-123 not found")
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		result, err := repo.GetByExternalID(ctx, workspaceID, testSecretKey, externalID)
		require.Error(t, err)
		require.Nil(t, result)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("scan error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
		}).AddRow(
			message.ID,
			message.ExternalID,
			message.ContactEmail,
			message.BroadcastID,
			message.AutomationID,
			nil, // transactional_notification_id
			nil, // list_id (empty array)
			message.TemplateID,
			message.TemplateVersion,
		) // Incomplete row to cause scan error

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE external_id = \$1`).
			WithArgs(externalID).
			WillReturnRows(rows)

		result, err := repo.GetByExternalID(ctx, workspaceID, testSecretKey, externalID)
		require.Error(t, err)
		require.Nil(t, result)
		require.Contains(t, err.Error(), "failed to get message history by external_id")
	})
}

func TestMessageHistoryRepository_GetByContact(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	contactEmail := "contact@example.com"
	message := createSampleMessageHistory()
	limit := 10
	offset := 0

	// Convert the MessageData to JSON for proper DB response mocking
	messageDataJSON, _ := json.Marshal(message.MessageData)

	t.Run("successful retrieval", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Set up count query
		countRows := sqlmock.NewRows([]string{"count"}).AddRow(1)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE contact_email = \$1`).
			WithArgs(contactEmail).
			WillReturnRows(countRows)

		// Set up data query
		dataRows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
			"veridian_sender_email", "veridian_profile_id", "veridian_message_type", "bounce_type",
		}).AddRow(
			message.ID,
			message.ExternalID,
			message.ContactEmail,
			message.BroadcastID,
			message.AutomationID,
			nil, // transactional_notification_id
			nil, // list_id (empty array)
			message.TemplateID,
			message.TemplateVersion,
			message.Channel,
			message.StatusInfo,
			messageDataJSON, // Use the actual JSON bytes
			nil,             // channel_options (null)
			[]byte("[]"),    // attachments (empty array)
			message.SentAt,
			message.DeliveredAt,
			message.FailedAt,
			message.OpenedAt,
			message.ClickedAt,
			message.BouncedAt,
			message.ComplainedAt,
			message.UnsubscribedAt,
			message.CreatedAt,
			message.UpdatedAt,
			"robert.brunon@messagerie-nord-776.fr", // veridian_sender_email
			"5eb51181-7321-4b63-8c9c-bf2df154a889", // veridian_profile_id
			"",                                     // veridian_message_type (NULL -> chaine vide par COALESCE)
			"PolicyBounce",                         // bounce_type : le worker en tire « premier mail refuse »
		)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE contact_email = \$1 ORDER BY sent_at DESC LIMIT \$2 OFFSET \$3`).
			WithArgs(contactEmail, limit, offset).
			WillReturnRows(dataRows)

		results, count, err := repo.GetByContact(ctx, workspaceID, testSecretKey, contactEmail, limit, offset)
		require.NoError(t, err)
		require.NotNil(t, results)
		require.Equal(t, 1, count)
		require.Len(t, results, 1)
		assert.Equal(t, message.ID, results[0].ID)
		assert.Equal(t, message.ContactEmail, results[0].ContactEmail)
		// Colonnes Veridian : sans elles l'ancre de sequence et le fil des relances ne
		// retrouvent jamais le premier mail (constat du 12/10/2026).
		assert.Equal(t, "robert.brunon@messagerie-nord-776.fr", results[0].VeridianSenderEmail)
		assert.Equal(t, "5eb51181-7321-4b63-8c9c-bf2df154a889", results[0].VeridianProfileID)
		assert.Equal(t, "", results[0].VeridianMessageType)
		assert.Equal(t, "PolicyBounce", results[0].BounceType)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		results, count, err := repo.GetByContact(ctx, workspaceID, testSecretKey, contactEmail, limit, offset)
		require.Error(t, err)
		require.Nil(t, results)
		require.Zero(t, count)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("count query error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE contact_email = \$1`).
			WithArgs(contactEmail).
			WillReturnError(errors.New("count error"))

		results, count, err := repo.GetByContact(ctx, workspaceID, testSecretKey, contactEmail, limit, offset)
		require.Error(t, err)
		require.Nil(t, results)
		require.Zero(t, count)
		require.Contains(t, err.Error(), "failed to count message history")
	})

	t.Run("data query error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Set up count query
		countRows := sqlmock.NewRows([]string{"count"}).AddRow(1)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE contact_email = \$1`).
			WithArgs(contactEmail).
			WillReturnRows(countRows)

		// But data query fails
		mock.ExpectQuery(`SELECT .* FROM message_history WHERE contact_email = \$1 ORDER BY sent_at DESC LIMIT \$2 OFFSET \$3`).
			WithArgs(contactEmail, limit, offset).
			WillReturnError(errors.New("query error"))

		results, count, err := repo.GetByContact(ctx, workspaceID, testSecretKey, contactEmail, limit, offset)
		require.Error(t, err)
		require.Nil(t, results)
		require.Zero(t, count)
		require.Contains(t, err.Error(), "failed to query message history")
	})

	t.Run("scan error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Set up count query
		countRows := sqlmock.NewRows([]string{"count"}).AddRow(1)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE contact_email = \$1`).
			WithArgs(contactEmail).
			WillReturnRows(countRows)

		// Return incomplete row to cause scan error
		dataRows := sqlmock.NewRows([]string{"id", "contact_email"}).
			AddRow("msg-123", "contact-123")

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE contact_email = \$1 ORDER BY sent_at DESC LIMIT \$2 OFFSET \$3`).
			WithArgs(contactEmail, limit, offset).
			WillReturnRows(dataRows)

		results, count, err := repo.GetByContact(ctx, workspaceID, testSecretKey, contactEmail, limit, offset)
		require.Error(t, err)
		require.Nil(t, results)
		require.Zero(t, count)
		require.Contains(t, err.Error(), "failed to scan message history")
	})

	t.Run("default limit and offset", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Set up count query
		countRows := sqlmock.NewRows([]string{"count"}).AddRow(1)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE contact_email = \$1`).
			WithArgs(contactEmail).
			WillReturnRows(countRows)

		// Should use default limit of 50 and offset of 0
		mock.ExpectQuery(`SELECT .* FROM message_history WHERE contact_email = \$1 ORDER BY sent_at DESC LIMIT \$2 OFFSET \$3`).
			WithArgs(contactEmail, 50, 0).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
				"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
				"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
				"unsubscribed_at", "created_at", "updated_at",
				"veridian_sender_email", "veridian_profile_id", "veridian_message_type", "bounce_type",
			}).AddRow(
				message.ID,
				message.ExternalID,
				message.ContactEmail,
				message.BroadcastID,
				message.AutomationID,
				nil, // transactional_notification_id
				nil, // list_id (empty array)
				message.TemplateID,
				message.TemplateVersion,
				message.Channel,
				message.StatusInfo,
				messageDataJSON, // Use the actual JSON bytes
				nil,             // channel_options (null)
				[]byte("[]"),    // attachments (empty array)
				message.SentAt,
				message.DeliveredAt,
				message.FailedAt,
				message.OpenedAt,
				message.ClickedAt,
				message.BouncedAt,
				message.ComplainedAt,
				message.UnsubscribedAt,
				message.CreatedAt,
				message.UpdatedAt,
				"robert.brunon@messagerie-nord-776.fr", // veridian_sender_email
				"5eb51181-7321-4b63-8c9c-bf2df154a889", // veridian_profile_id
				"",                                     // veridian_message_type (NULL -> chaine vide par COALESCE)
				"",                                     // bounce_type
			))

		// Call with negative limit and offset
		results, count, err := repo.GetByContact(ctx, workspaceID, testSecretKey, contactEmail, -5, -10)
		require.NoError(t, err)
		require.NotNil(t, results)
		require.Equal(t, 1, count)
		require.Len(t, results, 1)
	})
}

func TestMessageHistoryRepository_GetByBroadcast(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	broadcastID := "broadcast-123"
	message := createSampleMessageHistory()
	limit := 10
	offset := 0

	// Convert the MessageData to JSON for proper DB response mocking
	messageDataJSON, _ := json.Marshal(message.MessageData)

	t.Run("successful retrieval", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Set up count query
		countRows := sqlmock.NewRows([]string{"count"}).AddRow(1)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE broadcast_id = \$1`).
			WithArgs(broadcastID).
			WillReturnRows(countRows)

		// Set up data query
		dataRows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).AddRow(
			message.ID,
			message.ExternalID,
			message.ContactEmail,
			message.BroadcastID,
			message.AutomationID,
			nil, // transactional_notification_id
			nil, // list_id (empty array)
			message.TemplateID,
			message.TemplateVersion,
			message.Channel,
			message.StatusInfo,
			messageDataJSON, // Use the actual JSON bytes
			nil,             // channel_options (null)
			[]byte("[]"),    // attachments (empty array)
			message.SentAt,
			message.DeliveredAt,
			message.FailedAt,
			message.OpenedAt,
			message.ClickedAt,
			message.BouncedAt,
			message.ComplainedAt,
			message.UnsubscribedAt,
			message.CreatedAt,
			message.UpdatedAt,
		)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE broadcast_id = \$1 ORDER BY sent_at DESC LIMIT \$2 OFFSET \$3`).
			WithArgs(broadcastID, limit, offset).
			WillReturnRows(dataRows)

		results, count, err := repo.GetByBroadcast(ctx, workspaceID, testSecretKey, broadcastID, limit, offset)
		require.NoError(t, err)
		require.NotNil(t, results)
		require.Equal(t, 1, count)
		require.Len(t, results, 1)
		assert.Equal(t, message.ID, results[0].ID)
		assert.Equal(t, *message.BroadcastID, *results[0].BroadcastID)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		results, count, err := repo.GetByBroadcast(ctx, workspaceID, testSecretKey, broadcastID, limit, offset)
		require.Error(t, err)
		require.Nil(t, results)
		require.Zero(t, count)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("count query error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE broadcast_id = \$1`).
			WithArgs(broadcastID).
			WillReturnError(errors.New("count error"))

		results, count, err := repo.GetByBroadcast(ctx, workspaceID, testSecretKey, broadcastID, limit, offset)
		require.Error(t, err)
		require.Nil(t, results)
		require.Zero(t, count)
		require.Contains(t, err.Error(), "failed to count message history")
	})

	t.Run("data query error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Set up count query
		countRows := sqlmock.NewRows([]string{"count"}).AddRow(1)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE broadcast_id = \$1`).
			WithArgs(broadcastID).
			WillReturnRows(countRows)

		// But data query fails
		mock.ExpectQuery(`SELECT .* FROM message_history WHERE broadcast_id = \$1 ORDER BY sent_at DESC LIMIT \$2 OFFSET \$3`).
			WithArgs(broadcastID, limit, offset).
			WillReturnError(errors.New("query error"))

		results, count, err := repo.GetByBroadcast(ctx, workspaceID, testSecretKey, broadcastID, limit, offset)
		require.Error(t, err)
		require.Nil(t, results)
		require.Zero(t, count)
		require.Contains(t, err.Error(), "failed to query message history")
	})

	t.Run("scan error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Set up count query
		countRows := sqlmock.NewRows([]string{"count"}).AddRow(1)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE broadcast_id = \$1`).
			WithArgs(broadcastID).
			WillReturnRows(countRows)

		// Return incomplete row to cause scan error
		dataRows := sqlmock.NewRows([]string{"id", "contact_email"}).
			AddRow("msg-123", "contact-123")

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE broadcast_id = \$1 ORDER BY sent_at DESC LIMIT \$2 OFFSET \$3`).
			WithArgs(broadcastID, limit, offset).
			WillReturnRows(dataRows)

		results, count, err := repo.GetByBroadcast(ctx, workspaceID, testSecretKey, broadcastID, limit, offset)
		require.Error(t, err)
		require.Nil(t, results)
		require.Zero(t, count)
		require.Contains(t, err.Error(), "failed to scan message history")
	})

	t.Run("default limit and offset", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Set up count query
		countRows := sqlmock.NewRows([]string{"count"}).AddRow(1)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE broadcast_id = \$1`).
			WithArgs(broadcastID).
			WillReturnRows(countRows)

		// Should use default limit of 50 and offset of 0
		mock.ExpectQuery(`SELECT .* FROM message_history WHERE broadcast_id = \$1 ORDER BY sent_at DESC LIMIT \$2 OFFSET \$3`).
			WithArgs(broadcastID, 50, 0).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
				"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
				"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
				"unsubscribed_at", "created_at", "updated_at",
			}).AddRow(
				message.ID,
				message.ExternalID,
				message.ContactEmail,
				message.BroadcastID,
				message.AutomationID,
				nil, // transactional_notification_id
				nil, // list_id (empty array)
				message.TemplateID,
				message.TemplateVersion,
				message.Channel,
				message.StatusInfo,
				messageDataJSON, // Use the actual JSON bytes
				nil,             // channel_options (null)
				[]byte("[]"),    // attachments (empty array)
				message.SentAt,
				message.DeliveredAt,
				message.FailedAt,
				message.OpenedAt,
				message.ClickedAt,
				message.BouncedAt,
				message.ComplainedAt,
				message.UnsubscribedAt,
				message.CreatedAt,
				message.UpdatedAt,
			))

		// Call with negative limit and offset
		results, count, err := repo.GetByBroadcast(ctx, workspaceID, testSecretKey, broadcastID, -5, -10)
		require.NoError(t, err)
		require.NotNil(t, results)
		require.Equal(t, 1, count)
		require.Len(t, results, 1)
	})
}

func TestMessageHistoryRepository_SetClicked(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	messageID := "msg-123"
	// Use a fixed timestamp to avoid timing issues in CI
	timestamp := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)

	t.Run("successful click update", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Expect the clicked_at update query
		mock.ExpectExec(`UPDATE message_history SET clicked_at = \$1, updated_at = NOW\(\) WHERE id = \$2 AND clicked_at IS NULL`).
			WithArgs(timestamp, messageID).
			WillReturnResult(sqlmock.NewResult(1, 1))

		// Expect the opened_at update query
		mock.ExpectExec(`UPDATE message_history SET opened_at = \$1, updated_at = NOW\(\) WHERE id = \$2 AND opened_at IS NULL`).
			WithArgs(timestamp, messageID).
			WillReturnResult(sqlmock.NewResult(1, 1))

		err := repo.SetClicked(ctx, workspaceID, messageID, timestamp)
		require.NoError(t, err)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.SetClicked(ctx, workspaceID, messageID, timestamp)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("clicked update error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// First query fails
		mock.ExpectExec(`UPDATE message_history SET clicked_at = \$1, updated_at = NOW\(\) WHERE id = \$2 AND clicked_at IS NULL`).
			WithArgs(timestamp, messageID).
			WillReturnError(errors.New("execution error"))

		err := repo.SetClicked(ctx, workspaceID, messageID, timestamp)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to set clicked")
	})

	t.Run("opened update error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// First query succeeds
		mock.ExpectExec(`UPDATE message_history SET clicked_at = \$1, updated_at = NOW\(\) WHERE id = \$2 AND clicked_at IS NULL`).
			WithArgs(timestamp, messageID).
			WillReturnResult(sqlmock.NewResult(1, 1))

		// Second query fails
		mock.ExpectExec(`UPDATE message_history SET opened_at = \$1, updated_at = NOW\(\) WHERE id = \$2 AND opened_at IS NULL`).
			WithArgs(timestamp, messageID).
			WillReturnError(errors.New("execution error"))

		err := repo.SetClicked(ctx, workspaceID, messageID, timestamp)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to set opened")
	})
}

func TestMessageHistoryRepository_SetOpened(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	messageID := "msg-123"
	// Use a fixed timestamp to avoid timing issues in CI
	timestamp := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)

	t.Run("successful open update", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Expect the opened_at update query
		mock.ExpectExec(`UPDATE message_history SET opened_at = \$1, updated_at = NOW\(\) WHERE id = \$2 AND opened_at IS NULL`).
			WithArgs(timestamp, messageID).
			WillReturnResult(sqlmock.NewResult(1, 1))

		err := repo.SetOpened(ctx, workspaceID, messageID, timestamp)
		require.NoError(t, err)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.SetOpened(ctx, workspaceID, messageID, timestamp)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("opened update error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Query fails
		mock.ExpectExec(`UPDATE message_history SET opened_at = \$1, updated_at = NOW\(\) WHERE id = \$2 AND opened_at IS NULL`).
			WithArgs(timestamp, messageID).
			WillReturnError(errors.New("execution error"))

		err := repo.SetOpened(ctx, workspaceID, messageID, timestamp)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to set opened")
	})
}

func TestMessageHistoryRepository_GetBroadcastStats(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	broadcastID := "broadcast-123"

	t.Run("successful retrieval", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"total_sent", "total_delivered", "total_failed", "total_opened",
			"total_clicked", "total_bounced", "total_complained", "total_unsubscribed",
		}).AddRow(10, 8, 2, 5, 3, 1, 0, 1)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE broadcast_id = \$1`).
			WithArgs(broadcastID).
			WillReturnRows(rows)

		stats, err := repo.GetBroadcastStats(ctx, workspaceID, broadcastID)

		require.NoError(t, err)
		require.NotNil(t, stats)
		assert.Equal(t, 10, stats.TotalSent)
		assert.Equal(t, 8, stats.TotalDelivered)
		assert.Equal(t, 2, stats.TotalFailed)
		assert.Equal(t, 5, stats.TotalOpened)
		assert.Equal(t, 3, stats.TotalClicked)
		assert.Equal(t, 1, stats.TotalBounced)
		assert.Equal(t, 0, stats.TotalComplained)
		assert.Equal(t, 1, stats.TotalUnsubscribed)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		stats, err := repo.GetBroadcastStats(ctx, workspaceID, broadcastID)
		require.Error(t, err)
		require.Nil(t, stats)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("sql error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE broadcast_id = \$1`).
			WithArgs(broadcastID).
			WillReturnError(errors.New("sql error"))

		stats, err := repo.GetBroadcastStats(ctx, workspaceID, broadcastID)
		require.Error(t, err)
		require.Nil(t, stats)
		require.Contains(t, err.Error(), "failed to get broadcast stats")
	})

	t.Run("no rows", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE broadcast_id = \$1`).
			WithArgs(broadcastID).
			WillReturnError(sql.ErrNoRows)

		stats, err := repo.GetBroadcastStats(ctx, workspaceID, broadcastID)
		require.NoError(t, err)
		require.NotNil(t, stats)
		assert.Equal(t, 0, stats.TotalSent)
		assert.Equal(t, 0, stats.TotalDelivered)
		assert.Equal(t, 0, stats.TotalFailed)
		assert.Equal(t, 0, stats.TotalOpened)
		assert.Equal(t, 0, stats.TotalClicked)
		assert.Equal(t, 0, stats.TotalBounced)
		assert.Equal(t, 0, stats.TotalComplained)
		assert.Equal(t, 0, stats.TotalUnsubscribed)
	})

	t.Run("null values", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Create mock rows with some NULL values
		rows := sqlmock.NewRows([]string{
			"total_sent", "total_delivered", "total_failed", "total_opened",
			"total_clicked", "total_bounced", "total_complained", "total_unsubscribed",
		}).AddRow(10, nil, 2, nil, 3, nil, nil, 1)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE broadcast_id = \$1`).
			WithArgs(broadcastID).
			WillReturnRows(rows)

		stats, err := repo.GetBroadcastStats(ctx, workspaceID, broadcastID)
		require.NoError(t, err)
		require.NotNil(t, stats)
		assert.Equal(t, 10, stats.TotalSent)
		assert.Equal(t, 0, stats.TotalDelivered) // Should be 0 for NULL
		assert.Equal(t, 2, stats.TotalFailed)
		assert.Equal(t, 0, stats.TotalOpened) // Should be 0 for NULL
		assert.Equal(t, 3, stats.TotalClicked)
		assert.Equal(t, 0, stats.TotalBounced)    // Should be 0 for NULL
		assert.Equal(t, 0, stats.TotalComplained) // Should be 0 for NULL
		assert.Equal(t, 1, stats.TotalUnsubscribed)
	})
}

func TestMessageHistoryRepository_GetBroadcastVariationStats(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	broadcastID := "broadcast-123"
	templateID := "template-123"

	t.Run("successful retrieval", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"total_sent", "total_delivered", "total_failed", "total_opened",
			"total_clicked", "total_bounced", "total_complained", "total_unsubscribed",
		}).AddRow(10, 8, 2, 5, 3, 1, 0, 1)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE broadcast_id = \$1 AND template_id = \$2`).
			WithArgs(broadcastID, templateID).
			WillReturnRows(rows)

		stats, err := repo.GetBroadcastVariationStats(ctx, workspaceID, broadcastID, templateID)

		require.NoError(t, err)
		require.NotNil(t, stats)
		assert.Equal(t, 10, stats.TotalSent)
		assert.Equal(t, 8, stats.TotalDelivered)
		assert.Equal(t, 2, stats.TotalFailed)
		assert.Equal(t, 5, stats.TotalOpened)
		assert.Equal(t, 3, stats.TotalClicked)
		assert.Equal(t, 1, stats.TotalBounced)
		assert.Equal(t, 0, stats.TotalComplained)
		assert.Equal(t, 1, stats.TotalUnsubscribed)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		stats, err := repo.GetBroadcastVariationStats(ctx, workspaceID, broadcastID, templateID)
		require.Error(t, err)
		require.Nil(t, stats)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("sql error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE broadcast_id = \$1 AND template_id = \$2`).
			WithArgs(broadcastID, templateID).
			WillReturnError(errors.New("sql error"))

		stats, err := repo.GetBroadcastVariationStats(ctx, workspaceID, broadcastID, templateID)
		require.Error(t, err)
		require.Nil(t, stats)
		require.Contains(t, err.Error(), "failed to get broadcast variation stats")
	})

	t.Run("no rows", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE broadcast_id = \$1 AND template_id = \$2`).
			WithArgs(broadcastID, templateID).
			WillReturnError(sql.ErrNoRows)

		stats, err := repo.GetBroadcastVariationStats(ctx, workspaceID, broadcastID, templateID)
		require.NoError(t, err)
		require.NotNil(t, stats)
		assert.Equal(t, 0, stats.TotalSent)
		assert.Equal(t, 0, stats.TotalDelivered)
		assert.Equal(t, 0, stats.TotalFailed)
		assert.Equal(t, 0, stats.TotalOpened)
		assert.Equal(t, 0, stats.TotalClicked)
		assert.Equal(t, 0, stats.TotalBounced)
		assert.Equal(t, 0, stats.TotalComplained)
		assert.Equal(t, 0, stats.TotalUnsubscribed)
	})

	t.Run("null values", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Create mock rows with some NULL values
		rows := sqlmock.NewRows([]string{
			"total_sent", "total_delivered", "total_failed", "total_opened",
			"total_clicked", "total_bounced", "total_complained", "total_unsubscribed",
		}).AddRow(10, nil, 2, nil, 3, nil, nil, 1)

		mock.ExpectQuery(`SELECT .* FROM message_history WHERE broadcast_id = \$1 AND template_id = \$2`).
			WithArgs(broadcastID, templateID).
			WillReturnRows(rows)

		stats, err := repo.GetBroadcastVariationStats(ctx, workspaceID, broadcastID, templateID)
		require.NoError(t, err)
		require.NotNil(t, stats)
		assert.Equal(t, 10, stats.TotalSent)
		assert.Equal(t, 0, stats.TotalDelivered) // Should be 0 for NULL
		assert.Equal(t, 2, stats.TotalFailed)
		assert.Equal(t, 0, stats.TotalOpened) // Should be 0 for NULL
		assert.Equal(t, 3, stats.TotalClicked)
		assert.Equal(t, 0, stats.TotalBounced)    // Should be 0 for NULL
		assert.Equal(t, 0, stats.TotalComplained) // Should be 0 for NULL
		assert.Equal(t, 1, stats.TotalUnsubscribed)
	})
}

func TestMessageHistoryRepository_SetStatusesIfNotSet(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	// Use a fixed timestamp to avoid timing issues in CI
	now := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)

	// Create a batch of status updates
	updates := []domain.MessageEventUpdate{
		{
			ID:        "msg-123",
			Event:     domain.MessageEventDelivered,
			Timestamp: now,
		},
		{
			ID:        "msg-456",
			Event:     domain.MessageEventDelivered,
			Timestamp: now,
		},
		{
			ID:        "msg-789",
			Event:     domain.MessageEventBounced,
			Timestamp: now,
		},
	}

	t.Run("successful batch update - delivered status only", func(t *testing.T) {
		// Test with only delivered status updates to avoid order dependency
		deliveredUpdates := []domain.MessageEventUpdate{
			{
				ID:        "msg-123",
				Event:     domain.MessageEventDelivered,
				Timestamp: now,
			},
			{
				ID:        "msg-456",
				Event:     domain.MessageEventDelivered,
				Timestamp: now,
			},
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Expect batch query for delivered status updates (2 messages)
		mock.ExpectExec(`UPDATE message_history SET delivered_at = updates\.timestamp, status_info = COALESCE\(LEFT\(updates\.status_info, 255\), message_history\.status_info\), updated_at = \$1::TIMESTAMP WITH TIME ZONE FROM \(VALUES \(\$2, \$3::TIMESTAMP WITH TIME ZONE, \$4\), \(\$5, \$6::TIMESTAMP WITH TIME ZONE, \$7\)\) AS updates\(id, timestamp, status_info\) WHERE message_history\.id = updates\.id AND delivered_at IS NULL`).
			WithArgs(
				sqlmock.AnyArg(), // updated_at timestamp
				"msg-123",
				now,
				nil, // status_info for msg-123
				"msg-456",
				now,
				nil, // status_info for msg-456
			).
			WillReturnResult(sqlmock.NewResult(0, 2))

		err := repo.SetStatusesIfNotSet(ctx, workspaceID, deliveredUpdates)
		require.NoError(t, err)
	})

	t.Run("successful batch update - bounced status only", func(t *testing.T) {
		// Test with only bounced status updates to avoid order dependency
		bouncedUpdates := []domain.MessageEventUpdate{
			{
				ID:        "msg-789",
				Event:     domain.MessageEventBounced,
				Timestamp: now,
			},
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Expect batch query for bounced status updates (1 message). Veridian
		// fork — the bounced group now carries a 4th VALUES column bounce_type
		// (COALESCE keeps existing value), powering the KPI count_bounced_hard.
		mock.ExpectExec(`UPDATE message_history SET bounced_at = updates\.timestamp, status_info = COALESCE\(LEFT\(updates\.status_info, 255\), message_history\.status_info\), bounce_type = CASE WHEN message_history\.bounce_type = 'PolicyBounce' THEN updates\.bounce_type ELSE COALESCE\(message_history\.bounce_type, updates\.bounce_type\) END, updated_at = \$1::TIMESTAMP WITH TIME ZONE FROM \(VALUES \(\$2, \$3::TIMESTAMP WITH TIME ZONE, \$4, \$5\)\) AS updates\(id, timestamp, status_info, bounce_type\) WHERE message_history\.id = updates\.id AND bounced_at IS NULL`).
			WithArgs(
				sqlmock.AnyArg(), // updated_at timestamp
				"msg-789",
				now,
				nil, // status_info for msg-789
				nil, // bounce_type for msg-789
			).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.SetStatusesIfNotSet(ctx, workspaceID, bouncedUpdates)
		require.NoError(t, err)
	})

	t.Run("successful batch update - single status", func(t *testing.T) {
		// Only one status type
		singleStatusUpdates := []domain.MessageEventUpdate{
			{
				ID:        "msg-123",
				Event:     domain.MessageEventOpened,
				Timestamp: now,
			},
			{
				ID:        "msg-456",
				Event:     domain.MessageEventOpened,
				Timestamp: now.Add(1 * time.Second),
			},
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Expect single batch query for opened status updates (2 messages)
		mock.ExpectExec(`UPDATE message_history SET opened_at = updates\.timestamp, status_info = COALESCE\(LEFT\(updates\.status_info, 255\), message_history\.status_info\), updated_at = \$1::TIMESTAMP WITH TIME ZONE FROM \(VALUES \(\$2, \$3::TIMESTAMP WITH TIME ZONE, \$4\), \(\$5, \$6::TIMESTAMP WITH TIME ZONE, \$7\)\) AS updates\(id, timestamp, status_info\) WHERE message_history\.id = updates\.id AND opened_at IS NULL`).
			WithArgs(
				sqlmock.AnyArg(), // updated_at timestamp
				"msg-123",
				now,
				nil, // status_info for msg-123
				"msg-456",
				now.Add(1*time.Second),
				nil, // status_info for msg-456
			).
			WillReturnResult(sqlmock.NewResult(0, 2))

		err := repo.SetStatusesIfNotSet(ctx, workspaceID, singleStatusUpdates)
		require.NoError(t, err)
	})

	t.Run("empty updates", func(t *testing.T) {
		// No database calls should be made when the updates slice is empty
		err := repo.SetStatusesIfNotSet(ctx, workspaceID, []domain.MessageEventUpdate{})
		require.NoError(t, err)
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.SetStatusesIfNotSet(ctx, workspaceID, updates)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("invalid status", func(t *testing.T) {
		invalidUpdates := []domain.MessageEventUpdate{
			{
				ID:        "msg-123",
				Event:     domain.MessageEvent("invalid"),
				Timestamp: now,
			},
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		err := repo.SetStatusesIfNotSet(ctx, workspaceID, invalidUpdates)
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid status")
	})

	t.Run("database execution error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE message_history SET delivered_at = updates\.timestamp, status_info = COALESCE\(LEFT\(updates\.status_info, 255\), message_history\.status_info\), updated_at = \$1::TIMESTAMP WITH TIME ZONE FROM \(VALUES \(\$2, \$3::TIMESTAMP WITH TIME ZONE, \$4\), \(\$5, \$6::TIMESTAMP WITH TIME ZONE, \$7\)\) AS updates\(id, timestamp, status_info\) WHERE message_history\.id = updates\.id AND delivered_at IS NULL`).
			WithArgs(
				sqlmock.AnyArg(),
				"msg-123",
				now,
				nil, // status_info for msg-123
				"msg-456",
				now,
				nil, // status_info for msg-456
			).
			WillReturnError(errors.New("database error"))

		// Only include the delivered status updates to trigger the first query error
		deliveredUpdates := []domain.MessageEventUpdate{
			{
				ID:        "msg-123",
				Event:     domain.MessageEventDelivered,
				Timestamp: now,
			},
			{
				ID:        "msg-456",
				Event:     domain.MessageEventDelivered,
				Timestamp: now,
			},
		}

		err := repo.SetStatusesIfNotSet(ctx, workspaceID, deliveredUpdates)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to batch update message statuses for status")
	})

	t.Run("integration with single status method", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Expect the batch version to be called with a single update
		mock.ExpectExec(`UPDATE message_history SET delivered_at = updates\.timestamp, status_info = COALESCE\(LEFT\(updates\.status_info, 255\), message_history\.status_info\), updated_at = \$1::TIMESTAMP WITH TIME ZONE FROM \(VALUES \(\$2, \$3::TIMESTAMP WITH TIME ZONE, \$4\)\) AS updates\(id, timestamp, status_info\) WHERE message_history\.id = updates\.id AND delivered_at IS NULL`).
			WithArgs(
				sqlmock.AnyArg(),
				"msg-123",
				now,
				nil, // status_info for msg-123
			).
			WillReturnResult(sqlmock.NewResult(0, 1))

		// Call the single status method
		err := repo.SetStatusesIfNotSet(ctx, workspaceID, []domain.MessageEventUpdate{
			{
				ID:        "msg-123",
				Event:     domain.MessageEventDelivered,
				Timestamp: now,
			},
		})
		require.NoError(t, err)
	})

	t.Run("successful batch update with status_info", func(t *testing.T) {
		// Test updates with status_info provided - use only one event type to avoid order issues
		statusInfo1 := "Hard bounce: mailbox does not exist"

		updatesWithStatusInfo := []domain.MessageEventUpdate{
			{
				ID:         "msg-123",
				Event:      domain.MessageEventBounced,
				Timestamp:  now,
				StatusInfo: &statusInfo1,
			},
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Expect batch query for bounced status updates (1 message with status_info).
		// Veridian fork — 4th VALUES column bounce_type (nil here: this update
		// carries no typed classification).
		mock.ExpectExec(`UPDATE message_history SET bounced_at = updates\.timestamp, status_info = COALESCE\(LEFT\(updates\.status_info, 255\), message_history\.status_info\), bounce_type = CASE WHEN message_history\.bounce_type = 'PolicyBounce' THEN updates\.bounce_type ELSE COALESCE\(message_history\.bounce_type, updates\.bounce_type\) END, updated_at = \$1::TIMESTAMP WITH TIME ZONE FROM \(VALUES \(\$2, \$3::TIMESTAMP WITH TIME ZONE, \$4, \$5\)\) AS updates\(id, timestamp, status_info, bounce_type\) WHERE message_history\.id = updates\.id AND bounced_at IS NULL`).
			WithArgs(
				sqlmock.AnyArg(), // updated_at timestamp
				"msg-123",
				now,
				&statusInfo1, // status_info for msg-123
				nil,          // bounce_type for msg-123
			).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.SetStatusesIfNotSet(ctx, workspaceID, updatesWithStatusInfo)
		require.NoError(t, err)
	})

	// Veridian fork — bounced update WITH a typed bounce_type label (KPI
	// count_bounced_hard). Asserts the label is passed as the 4th VALUES column.
	t.Run("bounced status with typed bounce_type (veridian)", func(t *testing.T) {
		bounceType := domain.VeridianBounceTypeHard
		typedUpdates := []domain.MessageEventUpdate{
			{
				ID:         "msg-hard",
				Event:      domain.MessageEventBounced,
				Timestamp:  now,
				BounceType: &bounceType,
			},
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE message_history SET bounced_at = updates\.timestamp, status_info = COALESCE\(LEFT\(updates\.status_info, 255\), message_history\.status_info\), bounce_type = CASE WHEN message_history\.bounce_type = 'PolicyBounce' THEN updates\.bounce_type ELSE COALESCE\(message_history\.bounce_type, updates\.bounce_type\) END, updated_at = \$1::TIMESTAMP WITH TIME ZONE FROM \(VALUES \(\$2, \$3::TIMESTAMP WITH TIME ZONE, \$4, \$5\)\) AS updates\(id, timestamp, status_info, bounce_type\) WHERE message_history\.id = updates\.id AND bounced_at IS NULL`).
			WithArgs(
				sqlmock.AnyArg(), // updated_at timestamp
				"msg-hard",
				now,
				nil,         // status_info
				&bounceType, // bounce_type = "HardBounce"
			).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.SetStatusesIfNotSet(ctx, workspaceID, typedUpdates)
		require.NoError(t, err)
	})
}

func TestMessageHistoryRepository_ListMessages(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"

	// Create sample messages for testing
	// Use a fixed timestamp to avoid timing issues in CI
	now := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	oneHourAgo := now.Add(-1 * time.Hour)
	twoHoursAgo := now.Add(-2 * time.Hour)

	message1 := &domain.MessageHistory{
		ID:              "msg-1",
		ContactEmail:    "user1@example.com",
		BroadcastID:     stringPtr("broadcast-1"),
		TemplateID:      "template-1",
		TemplateVersion: 1,
		Channel:         "email",
		StatusInfo:      nil,
		MessageData:     domain.MessageData{Data: map[string]interface{}{"subject": "Test 1"}},
		SentAt:          &twoHoursAgo,
		DeliveredAt:     &oneHourAgo,
		CreatedAt:       twoHoursAgo,
		UpdatedAt:       twoHoursAgo,
	}

	message2 := &domain.MessageHistory{
		ID:              "msg-2",
		ContactEmail:    "user2@example.com",
		BroadcastID:     stringPtr("broadcast-2"),
		TemplateID:      "template-2",
		TemplateVersion: 1,
		Channel:         "sms",
		StatusInfo:      nil,
		MessageData:     domain.MessageData{Data: map[string]interface{}{"body": "Test SMS"}},
		SentAt:          &oneHourAgo,
		DeliveredAt:     &now,
		OpenedAt:        &now,
		CreatedAt:       oneHourAgo,
		UpdatedAt:       oneHourAgo,
	}

	t.Run("successful listing with default parameters", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit: 20,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Convert MessageData to JSON for proper DB response mocking
		messageData1JSON, _ := json.Marshal(message1.MessageData)
		messageData2JSON, _ := json.Marshal(message2.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message2.ID, message2.ExternalID, message2.ContactEmail, message2.BroadcastID, nil, nil, "{}", message2.TemplateID, message2.TemplateVersion,
				message2.Channel, message2.StatusInfo, messageData2JSON, nil, []byte("[]"), message2.SentAt, message2.DeliveredAt,
				message2.FailedAt, message2.OpenedAt, message2.ClickedAt, message2.BouncedAt, message2.ComplainedAt,
				message2.UnsubscribedAt, message2.CreatedAt, message2.UpdatedAt,
			).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history ORDER BY created_at DESC, id DESC LIMIT 21`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 2)
		assert.Equal(t, "", nextCursor) // No next cursor since we have fewer than limit+1 results
		assert.Equal(t, "msg-2", messages[0].ID)
		assert.Equal(t, "msg-1", messages[1].ID)
	})

	t.Run("successful listing with channel filter", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit:   10,
			Channel: "email",
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE channel = \$1 ORDER BY created_at DESC, id DESC LIMIT 11`).
			WithArgs("email").
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
		assert.Equal(t, "email", messages[0].Channel)
	})

	t.Run("successful listing with contact email filter", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit:        10,
			ContactEmail: "user1@example.com",
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE contact_email = \$1 ORDER BY created_at DESC, id DESC LIMIT 11`).
			WithArgs("user1@example.com").
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
		assert.Equal(t, "user1@example.com", messages[0].ContactEmail)
	})

	t.Run("successful listing with broadcast ID filter", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit:       10,
			BroadcastID: "broadcast-1",
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE broadcast_id = \$1 ORDER BY created_at DESC, id DESC LIMIT 11`).
			WithArgs("broadcast-1").
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
		assert.Equal(t, "broadcast-1", *messages[0].BroadcastID)
	})

	t.Run("successful listing with template ID filter", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit:      10,
			TemplateID: "template-1",
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE template_id = \$1 ORDER BY created_at DESC, id DESC LIMIT 11`).
			WithArgs("template-1").
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
		assert.Equal(t, "template-1", messages[0].TemplateID)
	})

	t.Run("successful listing with boolean filters", func(t *testing.T) {
		isDelivered := true
		isOpened := false

		params := domain.MessageListParams{
			Limit:       10,
			IsDelivered: &isDelivered,
			IsOpened:    &isOpened,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		// Boolean filters are correctly implemented as IS NOT NULL / IS NULL checks
		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE delivered_at IS NOT NULL AND opened_at IS NULL ORDER BY created_at DESC, id DESC LIMIT 11`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
	})

	t.Run("successful listing with time range filters", func(t *testing.T) {
		sentAfter := twoHoursAgo.Add(-30 * time.Minute)
		sentBefore := now.Add(-30 * time.Minute)

		params := domain.MessageListParams{
			Limit:      10,
			SentAfter:  &sentAfter,
			SentBefore: &sentBefore,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE sent_at >= \$1 AND sent_at <= \$2 ORDER BY created_at DESC, id DESC LIMIT 11`).
			WithArgs(sentAfter, sentBefore).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
	})

	t.Run("successful listing with cursor pagination", func(t *testing.T) {
		// Create a cursor based on message1's timestamp and ID
		// Use the exact same time format that will be parsed back
		cursorTime := message1.CreatedAt.Truncate(time.Second) // Remove nanoseconds to match RFC3339 precision
		cursorStr := cursorTime.Format(time.RFC3339) + "~" + message1.ID
		cursor := base64.StdEncoding.EncodeToString([]byte(cursorStr))

		params := domain.MessageListParams{
			Limit:  10,
			Cursor: cursor,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData2JSON, _ := json.Marshal(message2.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message2.ID, message2.ExternalID, message2.ContactEmail, message2.BroadcastID, nil, nil, "{}", message2.TemplateID, message2.TemplateVersion,
				message2.Channel, message2.StatusInfo, messageData2JSON, nil, []byte("[]"), message2.SentAt, message2.DeliveredAt,
				message2.FailedAt, message2.OpenedAt, message2.ClickedAt, message2.BouncedAt, message2.ComplainedAt,
				message2.UnsubscribedAt, message2.CreatedAt, message2.UpdatedAt,
			)

		// The query should include cursor-based WHERE clause
		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE \(created_at < \$1 OR \(created_at = \$2 AND id < \$3\)\) ORDER BY created_at DESC, id DESC LIMIT 11`).
			WithArgs(cursorTime, cursorTime, message1.ID).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
		assert.Equal(t, "msg-2", messages[0].ID)
	})

	t.Run("successful listing with pagination and next cursor", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit: 1, // Small limit to trigger pagination
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)
		messageData2JSON, _ := json.Marshal(message2.MessageData)

		// Return 2 rows (limit + 1) to indicate there are more results
		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message2.ID, message2.ExternalID, message2.ContactEmail, message2.BroadcastID, nil, nil, "{}", message2.TemplateID, message2.TemplateVersion,
				message2.Channel, message2.StatusInfo, messageData2JSON, nil, []byte("[]"), message2.SentAt, message2.DeliveredAt,
				message2.FailedAt, message2.OpenedAt, message2.ClickedAt, message2.BouncedAt, message2.ComplainedAt,
				message2.UnsubscribedAt, message2.CreatedAt, message2.UpdatedAt,
			).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		// No cursor provided, so no WHERE clause for cursor pagination
		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history ORDER BY created_at DESC, id DESC LIMIT 2`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)        // Should return only the limit, not the extra row
		assert.NotEqual(t, "", nextCursor) // Should have a next cursor
		assert.Equal(t, "msg-2", messages[0].ID)

		// Verify cursor is properly encoded
		decodedCursor, err := base64.StdEncoding.DecodeString(nextCursor)
		require.NoError(t, err)
		cursorParts := strings.Split(string(decodedCursor), "~")
		require.Len(t, cursorParts, 2)
		assert.Equal(t, message2.ID, cursorParts[1])
	})

	t.Run("workspace connection error", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit: 10,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
		require.Nil(t, messages)
		require.Equal(t, "", nextCursor)
	})

	t.Run("invalid cursor encoding", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit:  10,
			Cursor: "invalid-base64!@#",
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid cursor encoding")
		require.Nil(t, messages)
		require.Equal(t, "", nextCursor)
	})

	t.Run("invalid cursor format", func(t *testing.T) {
		// Create a cursor with invalid format (missing ~)
		invalidCursor := base64.StdEncoding.EncodeToString([]byte("invalid-format"))

		params := domain.MessageListParams{
			Limit:  10,
			Cursor: invalidCursor,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid cursor format")
		require.Nil(t, messages)
		require.Equal(t, "", nextCursor)
	})

	t.Run("invalid cursor timestamp", func(t *testing.T) {
		// Create a cursor with invalid timestamp
		invalidCursor := base64.StdEncoding.EncodeToString([]byte("invalid-timestamp~msg-1"))

		params := domain.MessageListParams{
			Limit:  10,
			Cursor: invalidCursor,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid cursor timestamp format")
		require.Nil(t, messages)
		require.Equal(t, "", nextCursor)
	})

	t.Run("query execution error", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit: 10,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history ORDER BY created_at DESC, id DESC LIMIT 11`).
			WillReturnError(errors.New("query execution error"))

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to query message history")
		require.Nil(t, messages)
		require.Equal(t, "", nextCursor)
	})

	t.Run("row scanning error", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit: 10,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Create rows with invalid data that will cause scanning error
		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				"msg-1", "external-123", "user@example.com", nil, nil, nil, "{}", "template-1", "invalid-version", // invalid template_version type
				"email", nil, `{"data":{}}`, nil, []byte("[]"), now, nil,
				nil, nil, nil, nil, nil,
				nil, now, now,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history ORDER BY created_at DESC, id DESC LIMIT 11`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to scan message history row")
		require.Nil(t, messages)
		require.Equal(t, "", nextCursor)
	})

	t.Run("rows iteration error", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit: 10,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		// Add a valid row and use CloseError to trigger rows.Err()
		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			).
			CloseError(errors.New("row iteration error"))

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history ORDER BY created_at DESC, id DESC LIMIT 11`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.Error(t, err)
		require.Contains(t, err.Error(), "error iterating message history rows")
		require.Nil(t, messages)
		require.Equal(t, "", nextCursor)
	})

	t.Run("default limit when zero provided", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit: 0, // Should default to 20
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		})

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history ORDER BY created_at DESC, id DESC LIMIT 21`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 0)
		assert.Equal(t, "", nextCursor)
	})

	t.Run("successful listing with IsSent filter", func(t *testing.T) {
		isSent := true
		params := domain.MessageListParams{
			Limit:  10,
			IsSent: &isSent,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE sent_at IS NOT NULL ORDER BY created_at DESC, id DESC LIMIT 11`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
	})

	t.Run("successful listing with IsSent false filter", func(t *testing.T) {
		isSent := false
		params := domain.MessageListParams{
			Limit:  10,
			IsSent: &isSent,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		})

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE sent_at IS NULL ORDER BY created_at DESC, id DESC LIMIT 11`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 0)
		assert.Equal(t, "", nextCursor)
	})

	t.Run("successful listing with IsFailed filter", func(t *testing.T) {
		isFailed := true
		params := domain.MessageListParams{
			Limit:    10,
			IsFailed: &isFailed,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		})

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE failed_at IS NOT NULL ORDER BY created_at DESC, id DESC LIMIT 11`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 0)
		assert.Equal(t, "", nextCursor)
	})

	t.Run("successful listing with IsClicked filter", func(t *testing.T) {
		isClicked := false
		params := domain.MessageListParams{
			Limit:     10,
			IsClicked: &isClicked,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE clicked_at IS NULL ORDER BY created_at DESC, id DESC LIMIT 11`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
	})

	t.Run("successful listing with IsBounced filter", func(t *testing.T) {
		isBounced := true
		params := domain.MessageListParams{
			Limit:     10,
			IsBounced: &isBounced,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		})

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE bounced_at IS NOT NULL ORDER BY created_at DESC, id DESC LIMIT 11`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 0)
		assert.Equal(t, "", nextCursor)
	})

	t.Run("successful listing with IsComplained filter", func(t *testing.T) {
		isComplained := false
		params := domain.MessageListParams{
			Limit:        10,
			IsComplained: &isComplained,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE complained_at IS NULL ORDER BY created_at DESC, id DESC LIMIT 11`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
	})

	t.Run("successful listing with IsUnsubscribed filter", func(t *testing.T) {
		isUnsubscribed := true
		params := domain.MessageListParams{
			Limit:          10,
			IsUnsubscribed: &isUnsubscribed,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		})

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE unsubscribed_at IS NOT NULL ORDER BY created_at DESC, id DESC LIMIT 11`).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 0)
		assert.Equal(t, "", nextCursor)
	})

	t.Run("successful listing with UpdatedAfter and UpdatedBefore filters", func(t *testing.T) {
		updatedAfter := twoHoursAgo.Add(-30 * time.Minute)
		updatedBefore := now.Add(-30 * time.Minute)

		params := domain.MessageListParams{
			Limit:         10,
			UpdatedAfter:  &updatedAfter,
			UpdatedBefore: &updatedBefore,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE updated_at >= \$1 AND updated_at <= \$2 ORDER BY created_at DESC, id DESC LIMIT 11`).
			WithArgs(updatedAfter, updatedBefore).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
	})

	t.Run("successful listing with ID filter", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit: 10,
			ID:    "msg-1",
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE id = \$1 ORDER BY created_at DESC, id DESC LIMIT 11`).
			WithArgs("msg-1").
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
		assert.Equal(t, "msg-1", messages[0].ID)
	})

	t.Run("successful listing with ExternalID filter", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit:      10,
			ExternalID: "ext-123",
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)
		externalID := "ext-123"
		message1.ExternalID = &externalID

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE external_id = \$1 ORDER BY created_at DESC, id DESC LIMIT 11`).
			WithArgs("ext-123").
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
		assert.Equal(t, "ext-123", *messages[0].ExternalID)
	})

	t.Run("successful listing with ListID filter", func(t *testing.T) {
		params := domain.MessageListParams{
			Limit:  10,
			ListID: "list-abc",
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "list-abc", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		// The query should use simple equality check for list_id
		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE list_id = \$1 ORDER BY created_at DESC, id DESC LIMIT 11`).
			WithArgs("list-abc").
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
		// Verify the list_id equals the filtered list ID
		require.NotNil(t, messages[0].ListID)
		assert.Equal(t, "list-abc", *messages[0].ListID)
	})

	t.Run("multiple filters combined", func(t *testing.T) {
		isDelivered := true

		params := domain.MessageListParams{
			Limit:        10,
			Channel:      "email",
			ContactEmail: "user1@example.com",
			BroadcastID:  "broadcast-1",
			TemplateID:   "template-1",
			IsDelivered:  &isDelivered,
			SentAfter:    &twoHoursAgo,
		}

		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		messageData1JSON, _ := json.Marshal(message1.MessageData)

		rows := sqlmock.NewRows([]string{
			"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
			"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
			"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
			"unsubscribed_at", "created_at", "updated_at",
		}).
			AddRow(
				message1.ID, message1.ExternalID, message1.ContactEmail, message1.BroadcastID, nil, nil, "{}", message1.TemplateID, message1.TemplateVersion,
				message1.Channel, message1.StatusInfo, messageData1JSON, nil, []byte("[]"), message1.SentAt, message1.DeliveredAt,
				message1.FailedAt, message1.OpenedAt, message1.ClickedAt, message1.BouncedAt, message1.ComplainedAt,
				message1.UnsubscribedAt, message1.CreatedAt, message1.UpdatedAt,
			)

		// The query should include all the filters with IS NOT NULL for boolean delivered filter
		mock.ExpectQuery(`SELECT id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version, channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at, failed_at, opened_at, clicked_at, bounced_at, complained_at, unsubscribed_at, created_at, updated_at FROM message_history WHERE channel = \$1 AND contact_email = \$2 AND broadcast_id = \$3 AND template_id = \$4 AND delivered_at IS NOT NULL AND sent_at >= \$5 ORDER BY created_at DESC, id DESC LIMIT 11`).
			WithArgs("email", "user1@example.com", "broadcast-1", "template-1", twoHoursAgo).
			WillReturnRows(rows)

		messages, nextCursor, err := repo.ListMessages(ctx, workspaceID, testSecretKey, params)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		assert.Equal(t, "", nextCursor)
		assert.Equal(t, "email", messages[0].Channel)
	})
}

func TestMessageHistoryRepository_DeleteForEmail(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	email := "test@example.com"

	t.Run("successful deletion", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE message_history SET contact_email = \$1 WHERE contact_email = \$2`).
			WithArgs("DELETED_EMAIL", email).
			WillReturnResult(sqlmock.NewResult(0, 3)) // 3 rows affected

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		require.NoError(t, err)
	})

	t.Run("no rows affected", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE message_history SET contact_email = \$1 WHERE contact_email = \$2`).
			WithArgs("DELETED_EMAIL", email).
			WillReturnResult(sqlmock.NewResult(0, 0)) // 0 rows affected

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		require.NoError(t, err) // Should not error even if no rows affected
	})

	t.Run("workspace connection error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("connection error"))

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get workspace connection")
	})

	t.Run("execution error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		mock.ExpectExec(`UPDATE message_history SET contact_email = \$1 WHERE contact_email = \$2`).
			WithArgs("DELETED_EMAIL", email).
			WillReturnError(errors.New("execution error"))

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to redact email in message history")
	})

	t.Run("rows affected error", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().
			GetConnection(gomock.Any(), workspaceID).
			Return(db, nil)

		// Create a result that will error when RowsAffected is called
		result := sqlmock.NewErrorResult(errors.New("rows affected error"))
		mock.ExpectExec(`UPDATE message_history SET contact_email = \$1 WHERE contact_email = \$2`).
			WithArgs("DELETED_EMAIL", email).
			WillReturnResult(result)

		err := repo.DeleteForEmail(ctx, workspaceID, email)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get affected rows")
	})
}

// Helper function to create string pointers
func stringPtr(s string) *string {
	return &s
}

func TestMessageHistoryRepository_CountSentSinceForContact(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	email := "lead@gmail.com"
	since := time.Date(2026, 6, 14, 0, 0, 0, 0, time.UTC)

	t.Run("returns count", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE contact_email = \$1 AND sent_at >= \$2`).
			WithArgs(email, since).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))

		got, err := repo.CountSentSinceForContact(ctx, workspaceID, email, since)
		require.NoError(t, err)
		assert.Equal(t, 3, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("connection error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("no conn"))
		_, err := repo.CountSentSinceForContact(ctx, workspaceID, email, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})

	t.Run("query error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE contact_email = \$1 AND sent_at >= \$2`).
			WithArgs(email, since).
			WillReturnError(errors.New("boom"))
		_, err := repo.CountSentSinceForContact(ctx, workspaceID, email, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "count messages sent to contact")
	})
}

func TestMessageHistoryRepository_CountSentSinceForSender(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	sender := "warmup@send.fr"
	since := time.Date(2026, 6, 16, 0, 0, 0, 0, time.UTC)

	t.Run("returns count (sender lowered in SQL)", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE veridian_sender_email = lower\(\$1\) AND sent_at >= \$2`).
			WithArgs(sender, since).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))

		got, err := repo.CountSentSinceForSender(ctx, workspaceID, sender, since)
		require.NoError(t, err)
		assert.Equal(t, 2, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("connection error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("no conn"))
		_, err := repo.CountSentSinceForSender(ctx, workspaceID, sender, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})

	t.Run("query error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE veridian_sender_email = lower\(\$1\) AND sent_at >= \$2`).
			WithArgs(sender, since).
			WillReturnError(errors.New("boom"))
		_, err := repo.CountSentSinceForSender(ctx, workspaceID, sender, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "count messages sent from sender")
	})
}

func TestMessageHistoryRepository_CountSentSinceForSenderDomain(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	const senderDomain = "agences-veridian.fr"
	since := time.Date(2026, 6, 19, 0, 0, 0, 0, time.UTC)

	// COUNT TOTAL par domaine émetteur, AUCUN filtre sur le domaine destinataire
	// (warmup holistique). 2 placeholders : $1=since, $2=senderDomain.
	t.Run("returns total count (sender domain lowered in SQL, no recipient filter)", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE sent_at >= \$1 AND failed_at IS NULL AND lower\(split_part\(veridian_sender_email, '@', 2\)\) = lower\(\$2\)`).
			WithArgs(since, senderDomain).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(5))

		got, err := repo.CountSentSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		require.NoError(t, err)
		assert.Equal(t, 5, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty sender domain → 0 without query", func(t *testing.T) {
		// Aucun GetConnection attendu : court-circuit avant la DB.
		got, err := repo.CountSentSinceForSenderDomain(ctx, workspaceID, "", since)
		require.NoError(t, err)
		assert.Zero(t, got)
	})

	t.Run("connection error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("no conn"))
		_, err := repo.CountSentSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})

	t.Run("query error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE sent_at >= \$1 AND failed_at IS NULL AND lower\(split_part\(veridian_sender_email, '@', 2\)\) = lower\(\$2\)`).
			WithArgs(since, senderDomain).
			WillReturnError(errors.New("boom"))
		_, err := repo.CountSentSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "count messages sent from sender domain")
	})
}

// Correctif 2026-09-29 (fusible de réputation) : CountHardBouncedSinceForSenderDomain
// est le numérateur du taux de bounce dur ; même pattern SQL que
// CountSentSinceForSenderDomain (dénominateur), avec le filtre bounce_type en plus.
func TestMessageHistoryRepository_CountHardBouncedSinceForSenderDomain(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	const senderDomain = "agences-veridian.fr"
	since := time.Date(2026, 6, 19, 0, 0, 0, 0, time.UTC)

	t.Run("returns hard-bounce count for sender domain", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE sent_at >= \$1 AND \(\(bounced_at IS NOT NULL AND bounce_type = 'HardBounce'\) OR bounce_type = 'PolicyBounce'\) AND lower\(split_part\(veridian_sender_email, '@', 2\)\) = lower\(\$2\)`).
			WithArgs(since, senderDomain).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))

		got, err := repo.CountHardBouncedSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		require.NoError(t, err)
		assert.Equal(t, 3, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty sender domain → 0 without query", func(t *testing.T) {
		got, err := repo.CountHardBouncedSinceForSenderDomain(ctx, workspaceID, "", since)
		require.NoError(t, err)
		assert.Zero(t, got)
	})

	t.Run("connection error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("no conn"))
		_, err := repo.CountHardBouncedSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})

	t.Run("query error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE sent_at >= \$1 AND \(\(bounced_at IS NOT NULL AND bounce_type = 'HardBounce'\) OR bounce_type = 'PolicyBounce'\) AND lower\(split_part\(veridian_sender_email, '@', 2\)\) = lower\(\$2\)`).
			WithArgs(since, senderDomain).
			WillReturnError(errors.New("boom"))
		_, err := repo.CountHardBouncedSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "count hard-bounced messages")
	})
}

// Gel par couple (2026-10-07) : ReputationCountsByClassSinceForSenderDomain ventile
// envois / rejets durs / refus de politique par classe destinataire persistee.
func TestMessageHistoryRepository_ReputationCountsByClassSinceForSenderDomain(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	const senderDomain = "agences-veridian.fr"
	since := time.Date(2026, 6, 19, 0, 0, 0, 0, time.UTC)
	const q = `SELECT COALESCE\(veridian_provider_class, ''\), COUNT\(\*\), COUNT\(\*\) FILTER \(WHERE bounced_at IS NOT NULL AND bounce_type = 'HardBounce'\), COUNT\(\*\) FILTER \(WHERE bounce_type = 'PolicyBounce'\) FROM message_history WHERE sent_at >= \$1 AND failed_at IS NULL AND lower\(split_part\(veridian_sender_email, '@', 2\)\) = lower\(\$2\) AND veridian_message_type IS DISTINCT FROM 'transactional' AND transactional_notification_id IS NULL GROUP BY 1`

	t.Run("groups counts by class", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(q).WithArgs(since, senderDomain).
			WillReturnRows(sqlmock.NewRows([]string{"class", "sent", "hard", "policy"}).
				AddRow("ionos", 30, 6, 2).AddRow("ovh", 60, 1, 0).AddRow("", 4, 0, 0))

		got, err := repo.ReputationCountsByClassSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		require.NoError(t, err)
		assert.Equal(t, domain.VeridianReputationCounts{Sent: 30, HardBounces: 6, PolicyRefusals: 2}, got["ionos"])
		assert.Equal(t, domain.VeridianReputationCounts{Sent: 60, HardBounces: 1}, got["ovh"])
		assert.Equal(t, 4, got[""].Sent)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty sender domain gives empty map without query", func(t *testing.T) {
		got, err := repo.ReputationCountsByClassSinceForSenderDomain(ctx, workspaceID, "", since)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("connection error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(nil, errors.New("no conn"))
		_, err := repo.ReputationCountsByClassSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})

	t.Run("query error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(q).WithArgs(since, senderDomain).WillReturnError(errors.New("boom"))
		_, err := repo.ReputationCountsByClassSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "count reputation by class")
	})

	t.Run("scan error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(q).WithArgs(since, senderDomain).
			WillReturnRows(sqlmock.NewRows([]string{"class", "sent", "hard", "policy"}).AddRow("ionos", "x", 0, 0))
		_, err := repo.ReputationCountsByClassSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan reputation counts")
	})
}

// Refus en bloc (2026-10-07) : RecentClassOutcomesForSenderDomain lit les N derniers
// envois d'un couple et compte les refus de politique 5.7.x.
func TestMessageHistoryRepository_RecentClassOutcomesForSenderDomain(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	const senderDomain = "agences-veridian.fr"
	since := time.Date(2026, 6, 19, 0, 0, 0, 0, time.UTC)
	const q = `SELECT COUNT\(\*\), COUNT\(\*\) FILTER \(WHERE bounce_type = 'PolicyBounce'\) FROM \(SELECT bounce_type FROM message_history WHERE sent_at >= \$1 AND failed_at IS NULL AND veridian_provider_class = \$2 AND lower\(split_part\(veridian_sender_email, '@', 2\)\) = lower\(\$3\) AND veridian_message_type IS DISTINCT FROM 'transactional' AND transactional_notification_id IS NULL ORDER BY sent_at DESC LIMIT \$4\) recent`

	t.Run("returns sent and policy refusals of the last N", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(q).WithArgs(since, "ionos", senderDomain, 20).
			WillReturnRows(sqlmock.NewRows([]string{"sent", "policy"}).AddRow(20, 12))
		sent, policy, err := repo.RecentClassOutcomesForSenderDomain(ctx, workspaceID, senderDomain, "ionos", 20, since)
		require.NoError(t, err)
		assert.Equal(t, 20, sent)
		assert.Equal(t, 12, policy)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty domain, class or N gives zero without query", func(t *testing.T) {
		for _, c := range []struct {
			d, cl string
			n     int
		}{{"", "ionos", 20}, {senderDomain, "", 20}, {senderDomain, "ionos", 0}} {
			sent, policy, err := repo.RecentClassOutcomesForSenderDomain(ctx, workspaceID, c.d, c.cl, c.n, since)
			require.NoError(t, err)
			assert.Zero(t, sent+policy)
		}
	})

	t.Run("connection error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(nil, errors.New("no conn"))
		_, _, err := repo.RecentClassOutcomesForSenderDomain(ctx, workspaceID, senderDomain, "ionos", 20, since)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})

	t.Run("query error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(q).WithArgs(since, "ionos", senderDomain, 20).WillReturnError(errors.New("boom"))
		_, _, err := repo.RecentClassOutcomesForSenderDomain(ctx, workspaceID, senderDomain, "ionos", 20, since)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "recent class outcomes")
	})
}

// Correctif 2026-09-29 (fusible de réputation) : CountComplainedSinceForSenderDomain
// est le déclencheur "plainte" du fusible — une seule ligne suffit à geler.
func TestMessageHistoryRepository_CountComplainedSinceForSenderDomain(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	const senderDomain = "agences-veridian.fr"
	since := time.Date(2026, 6, 19, 0, 0, 0, 0, time.UTC)

	t.Run("returns complaint count for sender domain", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE sent_at >= \$1 AND complained_at IS NOT NULL AND lower\(split_part\(veridian_sender_email, '@', 2\)\) = lower\(\$2\)`).
			WithArgs(since, senderDomain).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

		got, err := repo.CountComplainedSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		require.NoError(t, err)
		assert.Equal(t, 1, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty sender domain → 0 without query", func(t *testing.T) {
		got, err := repo.CountComplainedSinceForSenderDomain(ctx, workspaceID, "", since)
		require.NoError(t, err)
		assert.Zero(t, got)
	})

	t.Run("connection error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("no conn"))
		_, err := repo.CountComplainedSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})

	t.Run("query error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE sent_at >= \$1 AND complained_at IS NOT NULL AND lower\(split_part\(veridian_sender_email, '@', 2\)\) = lower\(\$2\)`).
			WithArgs(since, senderDomain).
			WillReturnError(errors.New("boom"))
		_, err := repo.CountComplainedSinceForSenderDomain(ctx, workspaceID, senderDomain, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "count complained messages")
	})
}

func TestMessageHistoryRepository_CountSentSinceForDomains(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	since := time.Date(2026, 6, 14, 0, 0, 0, 0, time.UTC)
	domains := []string{"gmail.com", "googlemail.com"}

	t.Run("inclusion (= ANY) returns count", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE sent_at >= \$1 AND failed_at IS NULL AND lower\(split_part\(contact_email, '@', 2\)\) = ANY\(\$2\)`).
			WithArgs(since, pq.Array(domains)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(42))

		got, err := repo.CountSentSinceForDomains(ctx, workspaceID, domains, false, since)
		require.NoError(t, err)
		assert.Equal(t, 42, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("exclusion (<> ALL) for corporate", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE sent_at >= \$1 AND failed_at IS NULL AND lower\(split_part\(contact_email, '@', 2\)\) <> ALL\(\$2\)`).
			WithArgs(since, pq.Array(domains)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(7))

		got, err := repo.CountSentSinceForDomains(ctx, workspaceID, domains, true, since)
		require.NoError(t, err)
		assert.Equal(t, 7, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty domains, inclusion → 0 without query", func(t *testing.T) {
		// Aucun GetConnection attendu : court-circuit avant la DB.
		got, err := repo.CountSentSinceForDomains(ctx, workspaceID, nil, false, since)
		require.NoError(t, err)
		assert.Zero(t, got)
	})

	t.Run("connection error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("no conn"))
		_, err := repo.CountSentSinceForDomains(ctx, workspaceID, domains, false, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})
}

func TestMessageHistoryRepository_CountSentSinceForDomainsAndSenderDomain(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	since := time.Date(2026, 6, 18, 0, 0, 0, 0, time.UTC)
	domains := []string{"gmail.com", "googlemail.com"}
	const senderDomain = "agences-veridian.fr"

	// Le COUNT filtre destinataire (= ANY / <> ALL) ET émetteur (split_part du
	// veridian_sender_email = lower($3)). 3 placeholders : $1=since, $2=domains,
	// $3=senderDomain (attention au drift de l'ordre).
	t.Run("inclusion (= ANY) + sender domain returns count", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history\s+WHERE sent_at >= \$1\s+AND failed_at IS NULL\s+AND lower\(split_part\(contact_email, '@', 2\)\) = ANY\(\$2\)\s+AND lower\(split_part\(veridian_sender_email, '@', 2\)\) = lower\(\$3\)`).
			WithArgs(since, pq.Array(domains), senderDomain).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))

		got, err := repo.CountSentSinceForDomainsAndSenderDomain(ctx, workspaceID, domains, false, senderDomain, since)
		require.NoError(t, err)
		assert.Equal(t, 3, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("exclusion (<> ALL) + sender domain for corporate", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`AND failed_at IS NULL\s+AND lower\(split_part\(contact_email, '@', 2\)\) <> ALL\(\$2\)\s+AND lower\(split_part\(veridian_sender_email, '@', 2\)\) = lower\(\$3\)`).
			WithArgs(since, pq.Array(domains), senderDomain).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(5))

		got, err := repo.CountSentSinceForDomainsAndSenderDomain(ctx, workspaceID, domains, true, senderDomain, since)
		require.NoError(t, err)
		assert.Equal(t, 5, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty sender domain → 0 without query", func(t *testing.T) {
		// Aucun GetConnection attendu : court-circuit avant la DB (pas d'attribution infra).
		got, err := repo.CountSentSinceForDomainsAndSenderDomain(ctx, workspaceID, domains, false, "", since)
		require.NoError(t, err)
		assert.Zero(t, got)
	})

	t.Run("empty domains inclusion → 0 without query", func(t *testing.T) {
		got, err := repo.CountSentSinceForDomainsAndSenderDomain(ctx, workspaceID, nil, false, senderDomain, since)
		require.NoError(t, err)
		assert.Zero(t, got)
	})

	t.Run("connection error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("no conn"))
		_, err := repo.CountSentSinceForDomainsAndSenderDomain(ctx, workspaceID, domains, false, senderDomain, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})

	t.Run("query error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history`).
			WithArgs(since, pq.Array(domains), senderDomain).
			WillReturnError(errors.New("boom"))
		_, err := repo.CountSentSinceForDomainsAndSenderDomain(ctx, workspaceID, domains, false, senderDomain, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "count messages sent to domain class from sender domain")
	})
}

// Veridian — correctif du 28/09 (incident workspace robertbrunon, 20 envois
// other_hoster au-delà du plafond) : CountSentSinceForClass compte sur la
// colonne message_history.veridian_provider_class PERSISTÉE (match exact),
// PAS sur une dérivation par liste de domaines (VeridianDomainsForClass, qui
// renvoie [] pour toute classe issue de la classification MX). Cette requête
// fonctionne IDENTIQUEMENT quelle que soit la classe : "google" comme
// "other_hoster".
func TestMessageHistoryRepository_CountSentSinceForClass(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	since := time.Date(2026, 9, 28, 0, 0, 0, 0, time.UTC)

	t.Run("MX-derived class other_hoster returns count (the bug this fixes)", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE veridian_provider_class = \$1 AND sent_at >= \$2 AND failed_at IS NULL`).
			WithArgs("other_hoster", since).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(20))

		got, err := repo.CountSentSinceForClass(ctx, workspaceID, "other_hoster", since)
		require.NoError(t, err)
		assert.Equal(t, 20, got, "une classe MX se compte, contrairement à CountSentSinceForDomains qui renvoyait toujours 0")
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("historical suffix class google returns count identically", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history WHERE veridian_provider_class = \$1 AND sent_at >= \$2 AND failed_at IS NULL`).
			WithArgs("google", since).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(4))

		got, err := repo.CountSentSinceForClass(ctx, workspaceID, "google", since)
		require.NoError(t, err)
		assert.Equal(t, 4, got)
	})

	t.Run("empty class → 0 without query", func(t *testing.T) {
		got, err := repo.CountSentSinceForClass(ctx, workspaceID, "", since)
		require.NoError(t, err)
		assert.Zero(t, got)
	})

	t.Run("connection error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("no conn"))
		_, err := repo.CountSentSinceForClass(ctx, workspaceID, "other_hoster", since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})

	t.Run("query error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history`).
			WithArgs("other_hoster", since).
			WillReturnError(errors.New("boom"))
		_, err := repo.CountSentSinceForClass(ctx, workspaceID, "other_hoster", since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "count messages sent to provider class")
	})
}

// Veridian — jumeau PAR INFRA ÉMETTRICE (= par intégration) de
// CountSentSinceForClass : deux intégrations distinctes frappant la même classe
// MX ont des compteurs séparés (warm-up multi-domaine, cf. veridian_daily_cap.go).
func TestMessageHistoryRepository_CountSentSinceForClassAndSenderDomain(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	since := time.Date(2026, 9, 28, 0, 0, 0, 0, time.UTC)

	t.Run("class + sender domain returns count for that integration only", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history\s+WHERE veridian_provider_class = \$1\s+AND sent_at >= \$2\s+AND failed_at IS NULL\s+AND lower\(split_part\(veridian_sender_email, '@', 2\)\) = lower\(\$3\)`).
			WithArgs("other_hoster", since, "nord-propre-1.fr").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(5))

		got, err := repo.CountSentSinceForClassAndSenderDomain(ctx, workspaceID, "other_hoster", "nord-propre-1.fr", since)
		require.NoError(t, err)
		assert.Equal(t, 5, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty class → 0 without query", func(t *testing.T) {
		got, err := repo.CountSentSinceForClassAndSenderDomain(ctx, workspaceID, "", "nord-propre-1.fr", since)
		require.NoError(t, err)
		assert.Zero(t, got)
	})

	t.Run("empty sender domain → 0 without query", func(t *testing.T) {
		got, err := repo.CountSentSinceForClassAndSenderDomain(ctx, workspaceID, "other_hoster", "", since)
		require.NoError(t, err)
		assert.Zero(t, got)
	})

	t.Run("connection error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("no conn"))
		_, err := repo.CountSentSinceForClassAndSenderDomain(ctx, workspaceID, "other_hoster", "nord-propre-1.fr", since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})

	t.Run("query error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM message_history`).
			WithArgs("other_hoster", since, "nord-propre-1.fr").
			WillReturnError(errors.New("boom"))
		_, err := repo.CountSentSinceForClassAndSenderDomain(ctx, workspaceID, "other_hoster", "nord-propre-1.fr", since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "count messages sent to provider class from sender domain")
	})
}

func TestMessageHistoryRepository_ReserveDailyQuotaRejectsInvalidInput(t *testing.T) {
	repo := NewMessageHistoryRepository(nil)
	_, err := repo.ReserveDailyQuota(context.Background(), "ws", domain.VeridianDailyQuotaReservation{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid daily quota reservation")
}

func TestMessageHistoryRepository_ReleaseDailyQuotaPropagatesConnectionError(t *testing.T) {
	ctrl := gomock.NewController(t)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws").Return(nil, errors.New("db down"))
	repo := NewMessageHistoryRepository(workspaceRepo)
	require.Error(t, repo.ReleaseDailyQuota(context.Background(), "ws", "msg", domain.VeridianDailyQuotaKindWarmup))
}

func TestMessageHistoryRepository_ListUnclassifiedSuccessfulMessagesSincePropagatesConnectionError(t *testing.T) {
	ctrl := gomock.NewController(t)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws").Return(nil, errors.New("db down"))
	repo := NewMessageHistoryRepository(workspaceRepo)
	_, err := repo.ListUnclassifiedSuccessfulMessagesSince(context.Background(), "ws", time.Now())
	require.Error(t, err)
}

func TestMessageHistoryRepository_SetMessageProviderClassIfEmptyPropagatesConnectionError(t *testing.T) {
	ctrl := gomock.NewController(t)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), "ws").Return(nil, errors.New("db down"))
	repo := NewMessageHistoryRepository(workspaceRepo)
	require.Error(t, repo.SetMessageProviderClassIfEmpty(context.Background(), "ws", "msg", "microsoft"))
}

func TestMessageHistoryRepository_ExistsContentHashSince(t *testing.T) {
	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	ctx := context.Background()
	workspaceID := "workspace-123"
	since := time.Date(2026, 6, 14, 0, 0, 0, 0, time.UTC)
	domains := []string{"gmail.com", "googlemail.com"}
	const hash = "deadbeefdeadbeefdeadbeefdeadbeef"

	t.Run("empty hash → false without query", func(t *testing.T) {
		got, err := repo.ExistsContentHashSince(ctx, workspaceID, "", domains, false, since)
		require.NoError(t, err)
		assert.False(t, got)
	})

	t.Run("empty domains non-exclude → false without query (graceful MX degradation)", func(t *testing.T) {
		got, err := repo.ExistsContentHashSince(ctx, workspaceID, hash, nil, false, since)
		require.NoError(t, err)
		assert.False(t, got)
	})

	t.Run("inclusion (= ANY) returns existence", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT EXISTS\(\s*SELECT 1 FROM message_history\s+WHERE veridian_content_hash = \$1\s+AND sent_at >= \$2\s+AND lower\(split_part\(contact_email, '@', 2\)\) = ANY\(\$3\)\s*\)`).
			WithArgs(hash, since, pq.Array(domains)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

		got, err := repo.ExistsContentHashSince(ctx, workspaceID, hash, domains, false, since)
		require.NoError(t, err)
		assert.True(t, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("exclusion (<> ALL) for corporate", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`AND lower\(split_part\(contact_email, '@', 2\)\) <> ALL\(\$3\)`).
			WithArgs(hash, since, pq.Array(domains)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

		got, err := repo.ExistsContentHashSince(ctx, workspaceID, hash, domains, true, since)
		require.NoError(t, err)
		assert.False(t, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("connection error propagated", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).
			Return(nil, errors.New("no conn"))
		_, err := repo.ExistsContentHashSince(ctx, workspaceID, hash, domains, false, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})

	t.Run("query error surfaced", func(t *testing.T) {
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT EXISTS`).
			WithArgs(hash, since, pq.Array(domains)).
			WillReturnError(errors.New("boom"))
		_, err := repo.ExistsContentHashSince(ctx, workspaceID, hash, domains, false, since)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "content hash existence")
	})
}

func TestMessageHistoryRepository_FindContactEmailByMessageID(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "ws1"

	t.Run("found returns email", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT contact_email FROM message_history WHERE id = \$1 OR id = \$2`).
			WithArgs("msg-1", "msg-1").
			WillReturnRows(sqlmock.NewRows([]string{"contact_email"}).AddRow("prospect@acme.fr"))

		email, found, err := repo.FindContactEmailByMessageID(ctx, workspaceID, "msg-1")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "prospect@acme.fr", email)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("not found returns found=false without error", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT contact_email FROM message_history WHERE id = \$1 OR id = \$2`).
			WithArgs("nope", "nope").
			WillReturnError(sql.ErrNoRows)

		email, found, err := repo.FindContactEmailByMessageID(ctx, workspaceID, "nope")
		require.NoError(t, err)
		assert.False(t, found)
		assert.Empty(t, email)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("query error surfaced", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT contact_email FROM message_history WHERE id = \$1 OR id = \$2`).
			WithArgs("x", "x").
			WillReturnError(errors.New("db down"))

		_, found, err := repo.FindContactEmailByMessageID(ctx, workspaceID, "x")
		require.Error(t, err)
		assert.False(t, found)
	})

	t.Run("connection error surfaced", func(t *testing.T) {
		mockWorkspaceRepo, repo, _, _, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(nil, errors.New("conn fail"))
		_, _, err := repo.FindContactEmailByMessageID(ctx, workspaceID, "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})

	// Veridian fork (2026-09-28) : le Message-ID RFC822 envoyé n'expose plus que
	// l'UUID nu (cf veridian_send_message_id.go) ; un prospect qui répond cite donc
	// cet UUID nu dans In-Reply-To/References. message_history.id N'A PAS UN
	// FORMAT UNIQUE (constat E2E cold-lifecycle.spec.ts, 2026-09-28) : préfixé
	// `<workspace_id>_<uuid>` sur les chemins broadcast/automation, mais UUID NU
	// sur d'autres (broadcast_service.go:958, seeding de
	// veridian_cold_simulate_handler.go). Le lookup tente donc les DEUX candidats
	// dans la même requête (id = PK, OR sans ambiguïté possible).
	t.Run("bare UUID tries both the as-given and the workspace-reconstructed id", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		bareUUID := "fc75fbbd-05d3-4938-b722-59388edcf803"
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT contact_email FROM message_history WHERE id = \$1 OR id = \$2`).
			WithArgs(bareUUID, workspaceID+"_"+bareUUID).
			WillReturnRows(sqlmock.NewRows([]string{"contact_email"}).AddRow("prospect@acme.fr"))

		email, found, err := repo.FindContactEmailByMessageID(ctx, workspaceID, bareUUID)
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "prospect@acme.fr", email)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	// Régression directe du raté CI (cold-lifecycle.spec.ts:195, run 36402062507,
	// "le prospect doit être marqué replied") : un message_history seedé SANS
	// préfixe workspace (comme /api/veridian/admin/cold-simulate mode
	// inbound_reply, ou l'ancien broadcast_service.go:958) doit matcher sur le
	// PREMIER candidat (id tel que cité), pas seulement sur la forme reconstruite.
	t.Run("bare UUID matches a row stored without any workspace prefix", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		bareUUID := "fc75fbbd-05d3-4938-b722-59388edcf803"
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT contact_email FROM message_history WHERE id = \$1 OR id = \$2`).
			WithArgs(bareUUID, workspaceID+"_"+bareUUID).
			WillReturnRows(sqlmock.NewRows([]string{"contact_email"}).AddRow("prospect-non-prefixe@acme.fr"))

		email, found, err := repo.FindContactEmailByMessageID(ctx, workspaceID, bareUUID)
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "prospect-non-prefixe@acme.fr", email)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	// Une ligne écrite AVANT ce changement (ou tout appelant qui passerait déjà la
	// forme complète) continue de matcher sans double-préfixage.
	t.Run("already workspace-prefixed id is used as-is (legacy rows)", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		fullID := workspaceID + "_fc75fbbd-05d3-4938-b722-59388edcf803"
		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT contact_email FROM message_history WHERE id = \$1 OR id = \$2`).
			WithArgs(fullID, fullID).
			WillReturnRows(sqlmock.NewRows([]string{"contact_email"}).AddRow("legacy@acme.fr"))

		email, found, err := repo.FindContactEmailByMessageID(ctx, workspaceID, fullID)
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "legacy@acme.fr", email)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

// Constat 06/10/2026 : le NDR cite `uuid@domaine`, message_history.id vaut
// `robertbrunon_<uuid>`. Le rapprochement exact ne trouvait rien et bounced_at restait
// vide sur les 4 rejets reels (cotentin, gizeh, abh, dallmayr).
func TestMessageHistoryRepository_ResolveBounceTargetMessageID(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "robertbrunon"
	const bare = "5b2f6c1e-1d0a-4c1b-9a77-0c8d2f4e9a10"
	const stored = workspaceID + "_" + bare

	t.Run("raw uuid@domain resolves to the workspace-prefixed id", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT id FROM message_history WHERE id = \$1 OR id = \$2`).
			WithArgs(bare, stored).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(stored))

		id, found, err := repo.ResolveBounceTargetMessageID(ctx, workspaceID, "<"+bare+"@agence-veridian.fr>", "cotentin@x.fr")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, stored, id)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty Message-ID falls back to the latest unbounced send to the recipient", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		// Pas de requete par id : Message-ID vide (cas dallmayr).
		mock.ExpectQuery(`SELECT id FROM message_history WHERE lower\(contact_email\) = \$1 AND bounced_at IS NULL AND sent_at IS NOT NULL ORDER BY sent_at DESC LIMIT 1`).
			WithArgs("dallmayr@x.fr").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(stored))

		id, found, err := repo.ResolveBounceTargetMessageID(ctx, workspaceID, "", " Dallmayr@X.fr ")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, stored, id)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unknown id then recipient fallback", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT id FROM message_history WHERE id = \$1 OR id = \$2`).
			WithArgs(bare, stored).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM message_history WHERE lower\(contact_email\) = \$1`).
			WithArgs("a@b.fr").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("other-id"))

		id, found, err := repo.ResolveBounceTargetMessageID(ctx, workspaceID, bare+"@d.fr", "a@b.fr")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "other-id", id)
	})

	t.Run("nothing matches: found=false, no error", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT id FROM message_history WHERE id = \$1 OR id = \$2`).
			WithArgs(bare, stored).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM message_history WHERE lower\(contact_email\)`).
			WillReturnError(sql.ErrNoRows)

		id, found, err := repo.ResolveBounceTargetMessageID(ctx, workspaceID, bare, "a@b.fr")
		require.NoError(t, err)
		assert.False(t, found)
		assert.Empty(t, id)
	})

	t.Run("no Message-ID and no recipient: no query beyond the connection", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		id, found, err := repo.ResolveBounceTargetMessageID(ctx, workspaceID, "", "")
		require.NoError(t, err)
		assert.False(t, found)
		assert.Empty(t, id)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error surfaced", func(t *testing.T) {
		mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
		mock.ExpectQuery(`SELECT id FROM message_history`).WillReturnError(errors.New("db down"))

		_, found, err := repo.ResolveBounceTargetMessageID(ctx, workspaceID, bare, "a@b.fr")
		require.Error(t, err)
		assert.False(t, found)
	})

	t.Run("connection error surfaced", func(t *testing.T) {
		mockWorkspaceRepo, repo, _, _, cleanup := setupMessageHistoryTest(t)
		defer cleanup()

		mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(nil, errors.New("no conn"))
		_, _, err := repo.ResolveBounceTargetMessageID(ctx, workspaceID, bare, "a@b.fr")
		require.Error(t, err)
	})
}

// 5.7.x : le refus de politique est inscrit sur l'envoi (bounce_type PolicyBounce) mais
// NE pose PAS bounced_at, donc le trigger message_history ne supprime pas le contact.
func TestMessageHistoryRepository_SetStatusesIfNotSet_PolicyRefusal(t *testing.T) {
	ctx := context.Background()
	const workspaceID = "ws1"

	mockWorkspaceRepo, repo, mock, db, cleanup := setupMessageHistoryTest(t)
	defer cleanup()

	mockWorkspaceRepo.EXPECT().GetConnection(gomock.Any(), workspaceID).Return(db, nil)
	mock.ExpectExec(`UPDATE message_history SET bounce_type = updates\.bounce_type, status_info = COALESCE\(LEFT\(updates\.status_info, 255\), message_history\.status_info\), updated_at = \$1::TIMESTAMP WITH TIME ZONE FROM \(VALUES \(\$2, \$3, \$4\)\) AS updates\(id, status_info, bounce_type\) WHERE message_history\.id = updates\.id AND message_history\.bounced_at IS NULL AND message_history\.bounce_type IS NULL`).
		WithArgs(sqlmock.AnyArg(), "msg-1", "policy 5.7.133", "PolicyBounce").
		WillReturnResult(sqlmock.NewResult(0, 1))

	reason := "policy 5.7.133"
	bounceType := domain.VeridianBounceTypePolicy
	err := repo.SetStatusesIfNotSet(ctx, workspaceID, []domain.MessageEventUpdate{{
		ID: "msg-1", Event: domain.MessageEventPolicyRefused, Timestamp: time.Now(),
		StatusInfo: &reason, BounceType: &bounceType,
	}})
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

package repository

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/repository/testutil"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewEmailQueueRepository(t *testing.T) {
	repo := NewEmailQueueRepository(nil)
	require.NotNil(t, repo)
}

func TestNewEmailQueueRepositoryWithDB(t *testing.T) {
	db, _, cleanup := testutil.SetupMockDB(t)
	defer cleanup()

	repo := NewEmailQueueRepositoryWithDB(db)
	require.NotNil(t, repo)
}

func TestEmailQueueRepository_Enqueue(t *testing.T) {
	ctx := context.Background()

	t.Run("successfully enqueues single entry", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		entry := &domain.EmailQueueEntry{
			ID:            "entry-123",
			SourceType:    domain.EmailQueueSourceBroadcast,
			SourceID:      "broadcast-456",
			IntegrationID: "integration-789",
			ProviderKind:  domain.EmailProviderKindSMTP,
			ContactEmail:  "test@example.com",
			MessageID:     "msg-001",
			TemplateID:    "tpl-001",
			Payload: domain.EmailQueuePayload{
				FromAddress: "sender@example.com",
				Subject:     "Test Subject",
			},
		}

		mock.ExpectBegin()
		mock.ExpectExec(`LOCK TABLE email_queue IN ROW EXCLUSIVE MODE`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO email_queue`).
			WithArgs(
				sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
				sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
				sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
				sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		err := repo.Enqueue(ctx, "workspace-123", []*domain.EmailQueueEntry{entry})
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles empty entries slice", func(t *testing.T) {
		db, _, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		err := repo.Enqueue(ctx, "workspace-123", []*domain.EmailQueueEntry{})
		assert.NoError(t, err)
	})

	t.Run("returns error on begin transaction failure", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		entry := &domain.EmailQueueEntry{
			ID:         "entry-123",
			SourceType: domain.EmailQueueSourceBroadcast,
		}

		mock.ExpectBegin().WillReturnError(errors.New("connection error"))

		err := repo.Enqueue(ctx, "workspace-123", []*domain.EmailQueueEntry{entry})
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to begin transaction")
	})

	t.Run("returns error on insert failure", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		entry := &domain.EmailQueueEntry{
			ID:         "entry-123",
			SourceType: domain.EmailQueueSourceBroadcast,
		}

		mock.ExpectBegin()
		mock.ExpectExec(`LOCK TABLE email_queue IN ROW EXCLUSIVE MODE`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO email_queue`).
			WillReturnError(errors.New("insert error"))
		mock.ExpectRollback()

		err := repo.Enqueue(ctx, "workspace-123", []*domain.EmailQueueEntry{entry})
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to insert queue entries")
	})

	t.Run("sets default values when not provided", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// Entry without ID, status, priority, max_attempts
		entry := &domain.EmailQueueEntry{
			SourceType:   domain.EmailQueueSourceAutomation,
			SourceID:     "automation-001",
			ContactEmail: "test@example.com",
		}

		mock.ExpectBegin()
		mock.ExpectExec(`LOCK TABLE email_queue IN ROW EXCLUSIVE MODE`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO email_queue`).
			WithArgs(
				sqlmock.AnyArg(), // ID should be generated
				domain.EmailQueueStatusPending,
				domain.EmailQueuePriorityMarketing,
				sqlmock.AnyArg(), sqlmock.AnyArg(),
				sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
				sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
				3, // max_attempts default
				sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		err := repo.Enqueue(ctx, "workspace-123", []*domain.EmailQueueEntry{entry})
		assert.NoError(t, err)

		// Verify defaults were set on the entry
		assert.NotEmpty(t, entry.ID)
		assert.Equal(t, domain.EmailQueueStatusPending, entry.Status)
		assert.Equal(t, domain.EmailQueuePriorityMarketing, entry.Priority)
		assert.Equal(t, 3, entry.MaxAttempts)
	})

	t.Run("successfully enqueues multiple entries batch", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		entries := []*domain.EmailQueueEntry{
			{ID: "entry-1", SourceType: domain.EmailQueueSourceBroadcast, ContactEmail: "user1@example.com"},
			{ID: "entry-2", SourceType: domain.EmailQueueSourceBroadcast, ContactEmail: "user2@example.com"},
		}

		mock.ExpectBegin()
		mock.ExpectExec(`LOCK TABLE email_queue IN ROW EXCLUSIVE MODE`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO email_queue`).
			WillReturnResult(sqlmock.NewResult(2, 2))
		mock.ExpectCommit()

		err := repo.Enqueue(ctx, "workspace-123", entries)
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

var fetchPendingCols = []string{
	"id", "status", "priority", "source_type", "source_id", "integration_id", "provider_kind",
	"contact_email", "message_id", "template_id", "payload", "attempts", "max_attempts",
	"last_error", "next_retry_at", "created_at", "updated_at", "processed_at",
	"node_id", "defer_reason", "defer_detail", "defer_profile", "deferred_at", "defer_count",
	"first_examined_at", "last_examined_at", "decision_logged_at", "is_followup",
}

func TestEmailQueueRepository_FetchPending(t *testing.T) {
	ctx := context.Background()
	const fairQuery = `WITH RECURSIVE sources AS .+q.source_id > s.source_id ORDER BY q.source_id LIMIT 1.+CROSS JOIN LATERAL .+q.source_id = s.source_id.+LIMIT \$2.+due AS .+q.id = ANY\(ARRAY\(SELECT id FROM pool\)\).+ROW_NUMBER\(\) OVER .+PARTITION BY priority, source_id, is_followup.+r.rn <= \$1.+e.id = ANY\(ARRAY\(SELECT id FROM ranked WHERE rn <= \$1\)\).+FOR UPDATE OF e SKIP LOCKED`

	t.Run("returns pending entries ordered by priority", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		now := time.Now().UTC()
		payload := domain.EmailQueuePayload{FromAddress: "sender@example.com"}
		payloadJSON, _ := json.Marshal(payload)

		rows := sqlmock.NewRows(fetchPendingCols).AddRow(
			"entry-2", "pending", 5, "automation", "auto-1", "integ-2", "ses",
			"user2@example.com", "msg-2", "tpl-2", payloadJSON, 0, 3,
			nil, nil, now, now, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, false,
		).AddRow(
			"entry-1", "pending", 1, "broadcast", "bcast-1", "integ-1", "smtp",
			"user@example.com", "msg-1", "tpl-1", payloadJSON, 0, 3,
			nil, nil, now, now, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, false,
		)

		mock.ExpectQuery(fairQuery).
			WithArgs(10, 50).
			WillReturnRows(rows)

		entries, err := repo.FetchPending(ctx, "workspace-123", 10)
		require.NoError(t, err)
		assert.Len(t, entries, 2)
		// The SQL returned priority 5 first: the explicit priority still wins.
		assert.Equal(t, "entry-1", entries[0].ID)
		assert.Equal(t, 1, entries[0].Priority)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("follow-ups first then round robin between automations", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		t0 := time.Date(2026, 9, 30, 9, 0, 0, 0, time.UTC)
		payloadJSON, _ := json.Marshal(domain.EmailQueuePayload{FromAddress: "s@example.com"})
		rows := sqlmock.NewRows(fetchPendingCols)
		// Legacy order (created_at): three oldest are "devenir" J0, then the
		// other segments and the follow-up, which the old code never reached.
		add := func(id, source string, age time.Duration, followup bool) {
			rows.AddRow(id, "pending", 5, "automation", source, "integ", "smtp",
				id+"@example.com", "msg-"+id, "tpl", payloadJSON, 0, 3,
				nil, nil, t0.Add(age), t0.Add(age), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, followup)
		}
		add("dev-1", "devenir", 0, false)
		add("dev-2", "devenir", time.Second, false)
		add("dev-3", "devenir", 2*time.Second, false)
		add("vet-1", "vetuste", time.Hour, false)
		add("sca-1", "scale", 2*time.Hour, false)
		add("rel-1", "devenir", 3*time.Hour, true)

		mock.ExpectQuery(fairQuery).WithArgs(4, 50).WillReturnRows(rows)

		entries, err := repo.FetchPending(ctx, "workspace-123", 4)
		require.NoError(t, err)
		require.Len(t, entries, 4)
		assert.Equal(t, "rel-1", entries[0].ID, "relance en tete")
		got := map[string]bool{}
		for _, e := range entries[1:] {
			got[e.SourceID] = true
		}
		assert.Len(t, got, 3, "un tour = une entree par automation (devenir, vetuste, scale)")
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("returns empty slice when no pending entries", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(fairQuery).
			WithArgs(10, 50).
			WillReturnRows(sqlmock.NewRows(fetchPendingCols))

		entries, err := repo.FetchPending(ctx, "workspace-123", 10)
		require.NoError(t, err)
		assert.Empty(t, entries)
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(fairQuery).
			WithArgs(10, 50).
			WillReturnError(errors.New("database error"))

		entries, err := repo.FetchPending(ctx, "workspace-123", 10)
		assert.Error(t, err)
		assert.Nil(t, entries)
		assert.Contains(t, err.Error(), "failed to query pending emails")
	})
}

func TestEmailQueueRepository_MarkAsProcessing(t *testing.T) {
	ctx := context.Background()

	t.Run("successfully marks pending entry as processing", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue SET status = 'processing'`).
			WithArgs("entry-123").
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.MarkAsProcessing(ctx, "workspace-123", "entry-123")
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("returns error if entry not found", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue SET status = 'processing'`).
			WithArgs("nonexistent").
			WillReturnResult(sqlmock.NewResult(0, 0))

		err := repo.MarkAsProcessing(ctx, "workspace-123", "nonexistent")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "email not found or already processing")
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue SET status = 'processing'`).
			WithArgs("entry-123").
			WillReturnError(errors.New("database error"))

		err := repo.MarkAsProcessing(ctx, "workspace-123", "entry-123")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to mark email as processing")
	})
}

func TestEmailQueueRepository_MarkAsSent(t *testing.T) {
	ctx := context.Background()

	t.Run("successfully deletes entry after send", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue WHERE id = \$1`).
			WithArgs("entry-123").
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.MarkAsSent(ctx, "workspace-123", "entry-123")
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue WHERE id = \$1`).
			WithArgs("entry-123").
			WillReturnError(errors.New("database error"))

		err := repo.MarkAsSent(ctx, "workspace-123", "entry-123")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to delete sent email")
	})
}

func TestEmailQueueRepository_MarkAsFailed(t *testing.T) {
	ctx := context.Background()

	t.Run("marks as failed with error message and retry time", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		nextRetry := time.Now().Add(time.Minute)

		mock.ExpectExec(`UPDATE email_queue SET status = 'failed'`).
			WithArgs("entry-123", sqlmock.AnyArg(), "send failed", &nextRetry).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.MarkAsFailed(ctx, "workspace-123", "entry-123", "send failed", &nextRetry)
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles nil nextRetryAt", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue SET status = 'failed'`).
			WithArgs("entry-123", sqlmock.AnyArg(), "permanent failure", nil).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.MarkAsFailed(ctx, "workspace-123", "entry-123", "permanent failure", nil)
		assert.NoError(t, err)
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue SET status = 'failed'`).
			WillReturnError(errors.New("database error"))

		err := repo.MarkAsFailed(ctx, "workspace-123", "entry-123", "error", nil)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to mark email as failed")
	})
}

func TestEmailQueueRepository_Delete(t *testing.T) {
	ctx := context.Background()

	t.Run("successfully deletes entry", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue WHERE id = \$1`).
			WithArgs("entry-123").
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.Delete(ctx, "workspace-123", "entry-123")
		assert.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue WHERE id = \$1`).
			WithArgs("entry-123").
			WillReturnError(errors.New("database error"))

		err := repo.Delete(ctx, "workspace-123", "entry-123")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to delete queue entry")
	})
}

func TestEmailQueueRepository_SetNextRetryAndRefundAttempt(t *testing.T) {
	db, mock, cleanup := testutil.SetupMockDB(t)
	defer cleanup()
	repo := NewEmailQueueRepositoryWithDB(db)
	nextRetry := time.Now().UTC().Add(time.Hour)

	mock.ExpectExec(`UPDATE email_queue\s+SET next_retry_at=\$1, attempts=GREATEST\(attempts-1, 0\), status='pending'`).
		WithArgs(nextRetry, "entry-123").
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, repo.SetNextRetryAndRefundAttempt(context.Background(), "workspace-123", "entry-123", nextRetry))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestEmailQueueRepository_WakePendingByIntegration(t *testing.T) {
	db, mock, cleanup := testutil.SetupMockDB(t)
	defer cleanup()
	repo := NewEmailQueueRepositoryWithDB(db)
	policyRepo, ok := repo.(domain.EmailIntegrationPolicyQueueRepository)
	require.True(t, ok)

	mock.ExpectExec(`(?s)UPDATE email_queue\s+SET next_retry_at = NULL, updated_at = NOW\(\),\s+defer_reason = NULL, defer_detail = NULL, defer_profile = NULL\s+WHERE integration_id = \$1\s+AND status = 'pending'\s+AND next_retry_at IS NOT NULL`).
		WithArgs("profile-1").
		WillReturnResult(sqlmock.NewResult(0, 3))

	woken, err := policyRepo.WakePendingByIntegration(context.Background(), "workspace-123", "profile-1")
	require.NoError(t, err)
	assert.EqualValues(t, 3, woken)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestEmailQueueRepository_GetStats(t *testing.T) {
	ctx := context.Background()

	t.Run("returns correct counts by status", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// Queue stats (no "sent" column - sent entries are deleted immediately)
		mock.ExpectQuery(`SELECT .+ FROM email_queue`).
			WillReturnRows(sqlmock.NewRows([]string{"pending", "processing", "failed"}).
				AddRow(10, 5, 3))

		stats, err := repo.GetStats(ctx, "workspace-123")
		require.NoError(t, err)
		assert.Equal(t, int64(10), stats.Pending)
		assert.Equal(t, int64(5), stats.Processing)
		assert.Equal(t, int64(3), stats.Failed)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT .+ FROM email_queue`).
			WillReturnError(errors.New("database error"))

		stats, err := repo.GetStats(ctx, "workspace-123")
		assert.Error(t, err)
		assert.Nil(t, stats)
	})
}

func TestEmailQueueRepository_GetBySourceID(t *testing.T) {
	ctx := context.Background()

	t.Run("returns entries for broadcast source", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		now := time.Now().UTC()
		payload := domain.EmailQueuePayload{FromAddress: "sender@example.com"}
		payloadJSON, _ := json.Marshal(payload)

		rows := sqlmock.NewRows([]string{
			"id", "status", "priority", "source_type", "source_id", "integration_id", "provider_kind",
			"contact_email", "message_id", "template_id", "payload", "attempts", "max_attempts",
			"last_error", "next_retry_at", "created_at", "updated_at", "processed_at",
		}).AddRow(
			"entry-1", "pending", 5, "broadcast", "bcast-123", "integ-1", "smtp",
			"user@example.com", "msg-1", "tpl-1", payloadJSON, 0, 3,
			nil, nil, now, now, nil,
		)

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE source_type = \$1 AND source_id = \$2`).
			WithArgs(domain.EmailQueueSourceBroadcast, "bcast-123").
			WillReturnRows(rows)

		entries, err := repo.GetBySourceID(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123")
		require.NoError(t, err)
		assert.Len(t, entries, 1)
		assert.Equal(t, "entry-1", entries[0].ID)
	})

	t.Run("returns empty for unknown source", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		rows := sqlmock.NewRows([]string{
			"id", "status", "priority", "source_type", "source_id", "integration_id", "provider_kind",
			"contact_email", "message_id", "template_id", "payload", "attempts", "max_attempts",
			"last_error", "next_retry_at", "created_at", "updated_at", "processed_at",
		})

		mock.ExpectQuery(`SELECT .+ FROM email_queue WHERE source_type = \$1 AND source_id = \$2`).
			WithArgs(domain.EmailQueueSourceBroadcast, "nonexistent").
			WillReturnRows(rows)

		entries, err := repo.GetBySourceID(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "nonexistent")
		require.NoError(t, err)
		assert.Empty(t, entries)
	})
}

func TestEmailQueueRepository_CountBySourceAndStatus(t *testing.T) {
	ctx := context.Background()

	t.Run("counts correctly by source and status", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM email_queue WHERE source_type = \$1 AND source_id = \$2 AND status = \$3`).
			WithArgs(domain.EmailQueueSourceBroadcast, "bcast-123", domain.EmailQueueStatusPending).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(42))

		count, err := repo.CountBySourceAndStatus(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123", domain.EmailQueueStatusPending)
		require.NoError(t, err)
		assert.Equal(t, int64(42), count)
	})

	t.Run("handles database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectQuery(`SELECT COUNT\(\*\)`).
			WillReturnError(errors.New("database error"))

		count, err := repo.CountBySourceAndStatus(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "bcast-123", domain.EmailQueueStatusPending)
		assert.Error(t, err)
		assert.Equal(t, int64(0), count)
	})
}

// Note: CleanupSent test removed - sent entries are now deleted immediately
// so there's no need for a cleanup operation

func TestEmailQueueRepository_EnqueueTx(t *testing.T) {
	ctx := context.Background()

	t.Run("enqueues within existing transaction", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db).(*EmailQueueRepository)

		entry := &domain.EmailQueueEntry{
			ID:           "entry-123",
			SourceType:   domain.EmailQueueSourceAutomation,
			ContactEmail: "test@example.com",
		}

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)

		mock.ExpectExec(`LOCK TABLE email_queue IN ROW EXCLUSIVE MODE`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO email_queue`).
			WillReturnResult(sqlmock.NewResult(1, 1))

		err = repo.EnqueueTx(ctx, tx, "workspace-123", []*domain.EmailQueueEntry{entry})
		assert.NoError(t, err)
	})

	t.Run("handles empty entries in transaction", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db).(*EmailQueueRepository)

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)

		err = repo.EnqueueTx(ctx, tx, "workspace-123", []*domain.EmailQueueEntry{})
		assert.NoError(t, err)
	})
}

func TestEmailQueueRepository_EnqueueTxRejectsDeletedIntegration(t *testing.T) {
	ctx := context.Background()
	db, mock, cleanup := testutil.SetupMockDB(t)
	defer cleanup()
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	repo := &EmailQueueRepository{db: db, workspaceRepo: workspaceRepo}
	entry := &domain.EmailQueueEntry{ID: "entry-1", IntegrationID: "deleted-profile"}

	mock.ExpectBegin()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	mock.ExpectExec(`LOCK TABLE email_queue IN ROW EXCLUSIVE MODE`).WillReturnResult(sqlmock.NewResult(0, 0))
	workspaceRepo.EXPECT().GetByID(gomock.Any(), "workspace-a").Return(&domain.Workspace{ID: "workspace-a"}, nil)
	mock.ExpectRollback()

	err = repo.EnqueueTx(ctx, tx, "workspace-a", []*domain.EmailQueueEntry{entry})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `email integration "deleted-profile" is not configured in workspace "workspace-a"`)
	require.NoError(t, tx.Rollback())
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Base partagée (fiche 119) : la table de la file est celle de tous les clients. Mise en file et suppression d'un profil prennent le verrou de
// LEUR espace, jamais celui de la table (sqlmock refuse toute instruction non attendue), et la règle ne change pas : verrou d'abord, lecture ensuite.
func TestEmailQueueRepository_BasePartagee_VerrouDeLEspaceSeul(t *testing.T) {
	ctx := context.Background()
	db, mock, cleanup := testutil.SetupMockDB(t)
	defer cleanup()
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-a").Return(db, nil).AnyTimes()
	workspaceRepo.EXPECT().GetByID(gomock.Any(), "workspace-a").Return(&domain.Workspace{ID: "workspace-a"}, nil)
	repo := &EmailQueueRepository{workspaceRepo: placement{WorkspaceRepository: workspaceRepo, shared: true}}

	mock.ExpectBegin()
	mock.ExpectExec(`pg_advisory_xact_lock_shared`).WithArgs("workspace-a").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()
	err := repo.Enqueue(ctx, "workspace-a", []*domain.EmailQueueEntry{{ID: "entry-1", IntegrationID: "deleted-profile"}})
	require.ErrorContains(t, err, "is not configured in workspace")

	mock.ExpectBegin()
	mock.ExpectExec(`pg_advisory_xact_lock\(`).WithArgs("workspace-a").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)SELECT EXISTS .*WHERE integration_id = \$1`).WithArgs("profile-1").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectCommit()
	appele := false
	require.NoError(t, repo.WithIntegrationQueueIdle(ctx, "workspace-a", "profile-1", func() error { appele = true; return nil }))
	require.True(t, appele)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestEmailQueueRepository_WithIntegrationQueueIdle(t *testing.T) {
	for _, tc := range []struct {
		name           string
		active         bool
		expectBlocked  bool
		callbackCalled bool
	}{
		{name: "pending entry blocks", active: true, expectBlocked: true},
		{name: "processing entry blocks", active: true, expectBlocked: true},
		{name: "finished entry does not block", active: false, callbackCalled: true},
		{name: "absent entry does not block", active: false, callbackCalled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, mock, cleanup := testutil.SetupMockDB(t)
			defer cleanup()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
			workspaceRepo.EXPECT().GetConnection(gomock.Any(), "workspace-a").Return(db, nil)
			repo := NewEmailQueueRepository(workspaceRepo)
			lifecycleRepo, ok := repo.(domain.EmailIntegrationLifecycleRepository)
			require.True(t, ok)

			mock.ExpectBegin()
			mock.ExpectExec(`LOCK TABLE email_queue IN SHARE MODE`).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery(`(?s)SELECT EXISTS .*WHERE integration_id = \$1.*status IN \('pending', 'processing'\)`).
				WithArgs("profile-1").
				WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(tc.active))
			if tc.expectBlocked {
				mock.ExpectRollback()
			} else {
				mock.ExpectCommit()
			}

			called := false
			err := lifecycleRepo.WithIntegrationQueueIdle(ctx, "workspace-a", "profile-1", func() error {
				called = true
				return nil
			})
			if tc.expectBlocked {
				require.Error(t, err)
				assert.ErrorIs(t, err, domain.ErrEmailIntegrationQueueActive)
				assert.Contains(t, err.Error(), "integration_id=profile-1")
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.callbackCalled, called)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestEmailQueueRepository_FetchPending_StuckProcessing(t *testing.T) {
	ctx := context.Background()

	t.Run("includes stuck processing entries older than 2 minutes", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		now := time.Now().UTC()
		stuckTime := now.Add(-3 * time.Minute) // 3 minutes ago = stuck
		payload := domain.EmailQueuePayload{FromAddress: "sender@example.com"}
		payloadJSON, _ := json.Marshal(payload)

		// Return a stuck processing entry
		rows := sqlmock.NewRows(fetchPendingCols).AddRow(
			"stuck-entry", "processing", 1, "broadcast", "bcast-1", "integ-1", "smtp",
			"user@example.com", "msg-1", "tpl-1", payloadJSON, 1, 3,
			"previous error", nil, stuckTime, stuckTime, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, false,
		)

		// The query should include the stuck processing condition
		mock.ExpectQuery(`q.status = 'processing' AND q.updated_at < NOW\(\) - INTERVAL '2 minutes'\s+LIMIT \$2.+FROM email_queue q\s+WHERE q.id = ANY\(ARRAY\(SELECT id FROM pool\)\).+ OR \(q.status = 'processing' AND q.updated_at < NOW\(\) - INTERVAL '2 minutes'\)`).
			WithArgs(10, 50).
			WillReturnRows(rows)

		entries, err := repo.FetchPending(ctx, "workspace-123", 10)
		require.NoError(t, err)
		assert.Len(t, entries, 1)
		assert.Equal(t, "stuck-entry", entries[0].ID)
		assert.Equal(t, domain.EmailQueueStatusProcessing, entries[0].Status)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestEmailQueueRepository_MarkAsProcessing_StuckRecovery(t *testing.T) {
	ctx := context.Background()

	t.Run("marks stuck processing entry as processing again", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// The query should include the stuck processing condition in WHERE clause
		mock.ExpectExec(`UPDATE email_queue SET status = 'processing'.+ WHERE id = \$1 AND \( status IN \('pending', 'failed'\) OR \(status = 'processing' AND updated_at < NOW\(\) - INTERVAL '2 minutes'\) \)`).
			WithArgs("stuck-entry").
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := repo.MarkAsProcessing(ctx, "workspace-123", "stuck-entry")
		require.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("returns error when entry not found or recently processing", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		// No rows affected - entry is either not found or recently processing
		mock.ExpectExec(`UPDATE email_queue`).
			WithArgs("recent-processing-entry").
			WillReturnResult(sqlmock.NewResult(0, 0))

		err := repo.MarkAsProcessing(ctx, "workspace-123", "recent-processing-entry")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "not found or already processing")
	})
}

func TestEmailQueueRepository_PauseBySource(t *testing.T) {
	ctx := context.Background()

	t.Run("pauses pending and failed entries for broadcast", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue\s+SET status = 'paused', updated_at = NOW\(\)\s+WHERE source_type = \$1 AND source_id = \$2\s+AND status IN \('pending', 'failed'\)`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 5))

		n, err := repo.PauseBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(5), n)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("returns zero when no rows match", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 0))

		n, err := repo.PauseBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(0), n)
	})

	t.Run("wraps database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue`).
			WillReturnError(errors.New("db down"))

		_, err := repo.PauseBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to pause queue entries by source")
	})
}

func TestEmailQueueRepository_PauseBySourceTx(t *testing.T) {
	ctx := context.Background()

	t.Run("pauses within existing transaction", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db).(*EmailQueueRepository)

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)

		mock.ExpectExec(`UPDATE email_queue\s+SET status = 'paused'`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 3))

		n, err := repo.PauseBySourceTx(ctx, tx, domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(3), n)
	})
}

func TestEmailQueueRepository_ResumeBySource(t *testing.T) {
	ctx := context.Background()

	t.Run("flips paused to pending and clears next_retry_at", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue\s+SET status = 'pending', next_retry_at = NULL, updated_at = NOW\(\),\s+defer_reason = NULL, defer_detail = NULL, defer_profile = NULL\s+WHERE source_type = \$1 AND source_id = \$2\s+AND status = 'paused'`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 4))

		n, err := repo.ResumeBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(4), n)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("wraps database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`UPDATE email_queue`).
			WillReturnError(errors.New("db down"))

		_, err := repo.ResumeBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to resume queue entries by source")
	})
}

func TestEmailQueueRepository_ResumeBySourceTx(t *testing.T) {
	ctx := context.Background()

	t.Run("resumes within existing transaction", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db).(*EmailQueueRepository)

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)

		mock.ExpectExec(`UPDATE email_queue\s+SET status = 'pending', next_retry_at = NULL`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 2))

		n, err := repo.ResumeBySourceTx(ctx, tx, domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(2), n)
	})
}

func TestEmailQueueRepository_DeleteBySource(t *testing.T) {
	ctx := context.Background()

	t.Run("deletes pending, failed, and paused; excludes processing", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue\s+WHERE source_type = \$1 AND source_id = \$2\s+AND status IN \('pending', 'failed', 'paused'\)`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 7))

		n, err := repo.DeleteBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(7), n)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("wraps database error", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db)

		mock.ExpectExec(`DELETE FROM email_queue`).
			WillReturnError(errors.New("db down"))

		_, err := repo.DeleteBySource(ctx, "workspace-123", domain.EmailQueueSourceBroadcast, "broadcast-1")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to delete queue entries by source")
	})
}

func TestEmailQueueRepository_DeleteBySourceTx(t *testing.T) {
	ctx := context.Background()

	t.Run("deletes within existing transaction", func(t *testing.T) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		defer cleanup()

		repo := NewEmailQueueRepositoryWithDB(db).(*EmailQueueRepository)

		mock.ExpectBegin()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)

		mock.ExpectExec(`DELETE FROM email_queue\s+WHERE source_type = \$1 AND source_id = \$2\s+AND status IN \('pending', 'failed', 'paused'\)`).
			WithArgs(domain.EmailQueueSourceBroadcast, "broadcast-1").
			WillReturnResult(sqlmock.NewResult(0, 6))

		n, err := repo.DeleteBySourceTx(ctx, tx, domain.EmailQueueSourceBroadcast, "broadcast-1")
		require.NoError(t, err)
		assert.Equal(t, int64(6), n)
	})
}

func TestEmailQueueRepository_SetDeferral(t *testing.T) {
	ctx := context.Background()
	until := time.Now().UTC().Add(90 * time.Minute)

	newRepo := func(t *testing.T) (domain.EmailQueueDeferralRepository, sqlmock.Sqlmock) {
		db, mock, cleanup := testutil.SetupMockDB(t)
		t.Cleanup(cleanup)
		repo, ok := NewEmailQueueRepositoryWithDB(db).(domain.EmailQueueDeferralRepository)
		require.True(t, ok, "le depot de file doit implementer EmailQueueDeferralRepository")
		return repo, mock
	}

	t.Run("report simple: raison, detail, profil, horodatages d'examen, une seule requete", func(t *testing.T) {
		repo, mock := newRepo(t)
		// $1 until, $2 raison, $3 detail, $4 profil, $5 last_error, $6 logged, $7 id.
		// Sans remboursement, attempts reste inchange ; une entree en pause reste en pause.
		mock.ExpectExec(`(?s)UPDATE email_queue\s+SET next_retry_at = \$1,\s+status = CASE WHEN status = 'paused' THEN 'paused' ELSE 'pending' END,\s+attempts = attempts,.*defer_reason = \$2, defer_detail = NULLIF\(\$3, ''\), defer_profile = NULLIF\(\$4, ''\),.*defer_count = COALESCE\(defer_count, 0\) \+ 1,\s+first_examined_at = COALESCE\(first_examined_at, NOW\(\)\), last_examined_at = NOW\(\),.*WHERE id = \$7`).
			WithArgs(until, "window_closed", "sending_window", "profile-1", "", false, "entry-1").
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, repo.SetDeferral(ctx, "ws", "entry-1", domain.EmailQueueDeferral{
			Reason: "window_closed", Detail: "sending_window", Profile: "profile-1", Until: until,
		}))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("RefundAttempt: la tentative est remboursee, jamais sous zero", func(t *testing.T) {
		repo, mock := newRepo(t)
		mock.ExpectExec(`(?s)attempts = GREATEST\(attempts - 1, 0\),`).
			WithArgs(until, "provider_class", "", "", "", false, "entry-2").
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, repo.SetDeferral(ctx, "ws", "entry-2", domain.EmailQueueDeferral{
			Reason: "provider_class", Until: until, RefundAttempt: true,
		}))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sans RefundAttempt la requete ne touche pas aux tentatives", func(t *testing.T) {
		repo, mock := newRepo(t)
		// Une requete qui rembourserait quand meme ne correspondrait pas a ce motif.
		mock.ExpectExec(`(?s)attempts = attempts,`).
			WithArgs(until, "r", "", "", "", false, "e").
			WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, repo.SetDeferral(ctx, "ws", "e", domain.EmailQueueDeferral{Reason: "r", Until: until}))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("last_error et journal: transmis dans les bons parametres", func(t *testing.T) {
		repo, mock := newRepo(t)
		mock.ExpectExec(`(?s)last_error = COALESCE\(NULLIF\(\$5, ''\), last_error\),\s+decision_logged_at = CASE WHEN \$6 THEN NOW\(\) ELSE decision_logged_at END`).
			WithArgs(until, "final_guard", "", "", "smtp 451", true, "entry-3").
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, repo.SetDeferral(ctx, "ws", "entry-3", domain.EmailQueueDeferral{
			Reason: "final_guard", Until: until, LastError: "smtp 451", Logged: true,
		}))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("erreur SQL -> enveloppee", func(t *testing.T) {
		repo, mock := newRepo(t)
		boom := errors.New("connection reset")
		mock.ExpectExec(`UPDATE email_queue`).WillReturnError(boom)

		err := repo.SetDeferral(ctx, "ws", "entry-4", domain.EmailQueueDeferral{Reason: "r", Until: until})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to set deferral")
		assert.ErrorIs(t, err, boom)
	})
}

// Le palier de relance lu par la requête équitable est porté par l'entrée rendue (tourniquet de classe, 02/12).
func TestEmailQueueRepository_FetchPending_CarriesFollowupTier(t *testing.T) {
	ctx := context.Background()
	const fairQuery = `WITH RECURSIVE sources AS .+q.source_id > s.source_id ORDER BY q.source_id LIMIT 1.+CROSS JOIN LATERAL .+q.source_id = s.source_id.+LIMIT \$2.+due AS .+q.id = ANY\(ARRAY\(SELECT id FROM pool\)\).+ROW_NUMBER\(\) OVER .+PARTITION BY priority, source_id, is_followup.+r.rn <= \$1.+e.id = ANY\(ARRAY\(SELECT id FROM ranked WHERE rn <= \$1\)\).+FOR UPDATE OF e SKIP LOCKED`
	db, mock, cleanup := testutil.SetupMockDB(t)
	defer cleanup()
	repo := NewEmailQueueRepositoryWithDB(db)

	now := time.Now().UTC()
	payloadJSON, _ := json.Marshal(domain.EmailQueuePayload{FromAddress: "s@example.com"})
	rows := sqlmock.NewRows(fetchPendingCols).AddRow(
		"fu-1", "pending", 5, "automation", "auto-1", "integ", "smtp",
		"fu@example.com", "msg-fu", "tpl", payloadJSON, 0, 3,
		nil, nil, now, now, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, true,
	).AddRow(
		"j0-1", "pending", 5, "automation", "auto-1", "integ", "smtp",
		"j0@example.com", "msg-j0", "tpl", payloadJSON, 0, 3,
		nil, nil, now, now, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, false,
	)
	mock.ExpectQuery(fairQuery).WithArgs(10, 50).WillReturnRows(rows)

	entries, err := repo.FetchPending(ctx, "workspace-123", 10)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	byID := map[string]*domain.EmailQueueEntry{}
	for _, e := range entries {
		byID[e.ID] = e
	}
	assert.True(t, byID["fu-1"].VeridianFollowup, "la relance porte son palier")
	assert.False(t, byID["j0-1"].VeridianFollowup, "le premier contact ne l'est pas")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Fiche 119 (25/12/2026) : la part du vivier par séquence est bornée, quel que soit le nombre d'entrées échues.
// Quatre lots, entre 50 et 500 lignes par chemin.
func TestVeridianFetchPoolSize(t *testing.T) {
	assert.Equal(t, 50, veridianFetchPoolSize(1))
	assert.Equal(t, 50, veridianFetchPoolSize(10))
	assert.Equal(t, 148, veridianFetchPoolSize(37))
	assert.Equal(t, 500, veridianFetchPoolSize(500))
}

// Le classement ne porte jamais sur la table entière : chaque chemin du vivier passe par un LIMIT, et la table n'est
// jointe qu'au vivier. Sans ces bornes, l'essai tombe.
func TestFetchPendingFairQuery_IsBoundedByThePool(t *testing.T) {
	assert.Equal(t, 4, strings.Count(fetchPendingFairQuery, "LIMIT $2"), "les quatre chemins du vivier sont bornés")
	assert.Contains(t, fetchPendingFairQuery, "q.id = ANY(ARRAY(SELECT id FROM pool))", "les lignes du vivier se relisent par leur clé")
	assert.Contains(t, fetchPendingFairQuery, "e.id = ANY(ARRAY(SELECT id FROM ranked WHERE rn <= $1))", "le choix se relit par sa clé")
	assert.Contains(t, fetchPendingFairQuery, "WHERE q.source_id = s.source_id AND q.status = 'pending'", "une part par séquence")
	assert.NotContains(t, fetchPendingFairQuery, "SELECT DISTINCT", "les séquences se listent par l'index, jamais par un parcours de la table")
	assert.Contains(t, fetchPendingFairQuery, "q.source_id > s.source_id ORDER BY q.source_id LIMIT 1", "saut de séquence en séquence")
}

// V101 (25/12/2026) : l'insertion en file ignore un doublon (même étape, même contact) au lieu d'échouer, ce qui ferait
// rejouer l'étape. Sans le suffixe, le mock ne reconnaît pas la requête et l'essai tombe.
func TestEmailQueueRepository_EnqueueTx_IgnoreLeDoublon(t *testing.T) {
	db, mock, cleanup := testutil.SetupMockDB(t)
	defer cleanup()
	repo := NewEmailQueueRepositoryWithDB(db)
	mock.ExpectBegin()
	tx, err := db.Begin()
	require.NoError(t, err)
	mock.ExpectExec(`LOCK TABLE email_queue IN ROW EXCLUSIVE MODE`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO email_queue .+ ON CONFLICT DO NOTHING`).WillReturnResult(sqlmock.NewResult(0, 0))
	entry := &domain.EmailQueueEntry{SourceType: domain.EmailQueueSourceAutomation, SourceID: "seq", IntegrationID: "integ",
		ProviderKind: "smtp", ContactEmail: "a@x.fr", MessageID: "m1", TemplateID: "tpl", NodeID: "j0"}
	require.NoError(t, repo.EnqueueTx(context.Background(), tx, "ws", []*domain.EmailQueueEntry{entry}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Une reprise de séquence ne remet pas en marche les jumeaux mis de côté (25/12/2026) : ils partiraient en double.
func TestResumeBySourceSQL_LaisseLesJumeauxDeCote(t *testing.T) {
	assert.Contains(t, resumeBySourceSQL, "defer_reason IS DISTINCT FROM 'doublon_deux_copies'")
}

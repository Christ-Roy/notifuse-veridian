package queue

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/emailerror"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultWorkerConfig(t *testing.T) {
	config := DefaultWorkerConfig()

	require.NotNil(t, config)
	assert.Equal(t, 5, config.WorkerCount)
	assert.Equal(t, 1*time.Second, config.PollInterval)
	assert.Equal(t, 50, config.BatchSize)
	assert.Equal(t, 3, config.MaxRetries)
}

func TestNewEmailQueueWorker(t *testing.T) {
	t.Run("creates worker with all dependencies", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		config := &EmailQueueWorkerConfig{
			WorkerCount:  3,
			PollInterval: 2 * time.Second,
			BatchSize:    25,
			MaxRetries:   5,
		}

		worker := NewEmailQueueWorker(
			mockQueueRepo,
			mockWorkspaceRepo,
			mockEmailService,
			mockMessageHistoryRepo,
			config,
			mockLogger,
		)

		require.NotNil(t, worker)
		assert.Equal(t, config, worker.config)
		assert.NotNil(t, worker.rateLimiter)
		// Veridian: le limiter par classe de provider destinataire doit être
		// initialisé inconditionnellement (le gate est no-op sans config,
		// mais un limiter nil paniquerait au premier broadcast configuré)
		assert.NotNil(t, worker.providerClassLimiter)
		assert.Empty(t, worker.GetProviderClassStats())
		assert.False(t, worker.finalSendGuardsConfigured)
	})

	t.Run("uses default config when nil provided", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		worker := NewEmailQueueWorker(
			mockQueueRepo,
			mockWorkspaceRepo,
			mockEmailService,
			mockMessageHistoryRepo,
			nil, // nil config
			mockLogger,
		)

		require.NotNil(t, worker)
		assert.Equal(t, 5, worker.config.WorkerCount)
		assert.Equal(t, 1*time.Second, worker.config.PollInterval)
	})
}

func TestEmailQueueWorker_StartStop(t *testing.T) {
	t.Run("start sets running to true", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		// Expect log calls
		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

		// Expect List to be called (worker polls workspaces)
		mockWorkspaceRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{}, nil).AnyTimes()

		worker := NewEmailQueueWorker(
			mockQueueRepo,
			mockWorkspaceRepo,
			mockEmailService,
			mockMessageHistoryRepo,
			&EmailQueueWorkerConfig{
				WorkerCount:  1,
				PollInterval: 100 * time.Millisecond, // Short interval for test
				BatchSize:    10,
				MaxRetries:   3,
			},
			mockLogger,
		)

		assert.False(t, worker.IsRunning())

		err := worker.Start(context.Background())
		assert.NoError(t, err)
		assert.True(t, worker.IsRunning())

		// Clean up
		worker.Stop()
	})

	t.Run("stop sets running to false", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		// Expect log calls
		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

		mockWorkspaceRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{}, nil).AnyTimes()

		worker := NewEmailQueueWorker(
			mockQueueRepo,
			mockWorkspaceRepo,
			mockEmailService,
			mockMessageHistoryRepo,
			&EmailQueueWorkerConfig{
				WorkerCount:  1,
				PollInterval: 100 * time.Millisecond,
				BatchSize:    10,
				MaxRetries:   3,
			},
			mockLogger,
		)

		_ = worker.Start(context.Background())
		assert.True(t, worker.IsRunning())

		worker.Stop()
		assert.False(t, worker.IsRunning())
	})

	t.Run("start is idempotent", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

		mockWorkspaceRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{}, nil).AnyTimes()

		worker := NewEmailQueueWorker(
			mockQueueRepo,
			mockWorkspaceRepo,
			mockEmailService,
			mockMessageHistoryRepo,
			&EmailQueueWorkerConfig{
				WorkerCount:  1,
				PollInterval: 100 * time.Millisecond,
				BatchSize:    10,
				MaxRetries:   3,
			},
			mockLogger,
		)

		// Start twice
		err1 := worker.Start(context.Background())
		err2 := worker.Start(context.Background())

		assert.NoError(t, err1)
		assert.NoError(t, err2)
		assert.True(t, worker.IsRunning())

		worker.Stop()
	})

	t.Run("stop is idempotent", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

		mockWorkspaceRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{}, nil).AnyTimes()

		worker := NewEmailQueueWorker(
			mockQueueRepo,
			mockWorkspaceRepo,
			mockEmailService,
			mockMessageHistoryRepo,
			&EmailQueueWorkerConfig{
				WorkerCount:  1,
				PollInterval: 100 * time.Millisecond,
				BatchSize:    10,
				MaxRetries:   3,
			},
			mockLogger,
		)

		_ = worker.Start(context.Background())

		// Stop twice - should not panic
		worker.Stop()
		worker.Stop()

		assert.False(t, worker.IsRunning())
	})
}

func TestEmailQueueWorker_ProcessEntry_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	// Setup logger
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	integrationID := "integration-1"
	entryID := "entry-1"
	workspaceID := "workspace-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{
			{
				ID: integrationID,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 100,
				},
			},
		},
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "test@example.com",
		MessageID:     "msg-1",
		Payload: domain.EmailQueuePayload{
			FromAddress:        "sender@example.com",
			FromName:           "Sender",
			Subject:            "Test Subject",
			HTMLContent:        "<p>Hello</p>",
			RateLimitPerMinute: 100,
		},
		Attempts:    0,
		MaxAttempts: 3,
	}

	// Correctif 2026-09-29 : le fusible de réputation (veridianReputationGate)
	// tourne pour toute entrée dont le FROM est résolvable, quel que soit le
	// test — infra saine ici (aucune plainte, aucun volume sur la fenêtre).
	mockMessageHistoryRepo.EXPECT().
		CountComplainedSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)
	mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)

	// L'ordre compte : la ligne est prise avant l'envoi, et marquée envoyée AVANT l'historique (sinon une panne entre les deux renvoie le mail).
	gomock.InOrder(
		mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil),
		mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil),
		mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, entryID).Return(nil),
		mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil),
	)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	// Process the entry
	worker.processEntry(workspace, entry)
}

func TestEmailQueueWorker_ProcessEntry_NotifiesSentObserver(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	// Setup logger
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	integrationID := "integration-1"
	entryID := "entry-1"
	workspaceID := "workspace-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{
			{
				ID: integrationID,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 100,
				},
			},
		},
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "test@example.com",
		MessageID:     "msg-1",
		Payload: domain.EmailQueuePayload{
			FromAddress:        "sender@example.com",
			FromName:           "Sender",
			Subject:            "Test Subject",
			HTMLContent:        "<p>Hello</p>",
			RateLimitPerMinute: 100,
		},
		Attempts:    0,
		MaxAttempts: 3,
	}

	// Correctif 2026-09-29 : le fusible de réputation (veridianReputationGate)
	// tourne pour toute entrée dont le FROM est résolvable, quel que soit le
	// test — infra saine ici (aucune plainte, aucun volume sur la fenêtre).
	mockMessageHistoryRepo.EXPECT().
		CountComplainedSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)
	mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)

	// Expect calls in order
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
	mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, entryID).Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	obs := &recordingObserver{}
	SetVeridianSentObserver(obs)
	defer SetVeridianSentObserver(nil)

	worker.processEntry(workspace, entry)

	// boîte unifiée (L1) : l'observateur reçoit l'envoi accepté, avec le rendu exact parti
	require.Equal(t, []string{workspaceID + "/msg-1"}, obs.calls)
}

func TestEmailQueueWorker_ProcessEntry_AutomationWithoutFinalGuardFailsClosed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	emailSink := mocks.NewMockEmailServiceInterface(ctrl)
	historyRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Debug(gomock.Any()).AnyTimes()
	log.EXPECT().Warn(gomock.Any()).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()

	workspace := &domain.Workspace{
		ID: "workspace-1",
		Integrations: []domain.Integration{{
			ID: "smtp-1",
			EmailProvider: domain.EmailProvider{
				Kind:               domain.EmailProviderKindSMTP,
				RateLimitPerMinute: 6000,
			},
		}},
	}
	entry := &domain.EmailQueueEntry{
		ID:            "automation-entry-1",
		SourceType:    domain.EmailQueueSourceAutomation,
		SourceID:      "automation-1",
		IntegrationID: "smtp-1",
		ContactEmail:  "lead@example.com",
		MessageID:     "msg-1",
		Payload:       domain.EmailQueuePayload{ListID: "list-1"},
		MaxAttempts:   3,
	}

	queueRepo.EXPECT().MarkAsFailed(
		gomock.Any(), workspace.ID, entry.ID,
		"automation final guard is not configured", gomock.Not(gomock.Nil()),
	).Return(nil)
	// No SendEmail expectation is registered: an SMTP call fails this test.
	worker := NewEmailQueueWorker(queueRepo, workspaceRepo, emailSink, historyRepo, DefaultWorkerConfig(), log)
	worker.ctx = context.Background()
	worker.processEntry(workspace, entry)
}

// TestEmailQueueWorker_ProcessEntry_PersistsContentHash vérifie le diff worker.go
// de l'anti-hash : le VeridianContentHash posé sur le payload à l'enqueue est
// propagé dans le message_history persisté (alimente la fenêtre glissante). Le
// gate filet (veridianContentHashGate) est aussi traversé sans bloquer l'envoi.
func TestEmailQueueWorker_ProcessEntry_PersistsContentHash(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	const integrationID, entryID, workspaceID = "integration-1", "entry-1", "workspace-1"
	const hash = "0123456789abcdef0123456789abcdef"

	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{
			{ID: integrationID, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 100}},
		},
	}
	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "test@example.com",
		MessageID:     "msg-1",
		Payload: domain.EmailQueuePayload{
			FromAddress: "sender@example.com", FromName: "Sender",
			Subject: "Test", HTMLContent: "<p>Hello</p>", RateLimitPerMinute: 100,
			VeridianContentHash: hash,
		},
		MaxAttempts: 3,
	}

	// Le gate filet n'est PAS appelé ici : le payload porte un hash mais aucune
	// config rates/cold n'est posée → le gate lit le hash et fait l'EXISTS. On
	// l'attend donc (best-effort, retourne false = pas de collision).
	mockMessageHistoryRepo.EXPECT().
		ExistsContentHashSince(gomock.Any(), workspaceID, hash, gomock.Any(), gomock.Any(), gomock.Any()).
		Return(false, nil)

	// Correctif 2026-09-29 : fusible de réputation, infra saine dans ce test.
	mockMessageHistoryRepo.EXPECT().
		CountComplainedSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)
	mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)

	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	// Capture le message persisté pour vérifier la propagation du hash.
	mockMessageHistoryRepo.EXPECT().
		Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, m *domain.MessageHistory) error {
			assert.Equal(t, hash, m.VeridianContentHash, "le hash payload doit être persisté en message_history")
			return nil
		})
	mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, entryID).Return(nil)

	worker := NewEmailQueueWorker(mockQueueRepo, mockWorkspaceRepo, mockEmailService, mockMessageHistoryRepo, DefaultWorkerConfig(), mockLogger)
	worker.ctx = context.Background()
	worker.processEntry(workspace, entry)
}

// TestEmailQueueWorker_ProcessEntry_PersistsSenderEmail vérifie le diff worker.go
// du cap par sender (V53) : l'adresse FROM du payload est propagée dans le
// message_history persisté (veridian_sender_email), source de vérité du COUNT du
// plafond journalier par boîte émettrice (warmup IP). Aucun cap configuré ici →
// le gate veridianPerSenderCapGate est un no-op (pas de COUNT attendu), mais le
// FROM doit quand même être tracé pour les futurs envois.
func TestEmailQueueWorker_ProcessEntry_PersistsSenderEmail(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	const integrationID, entryID, workspaceID = "integration-1", "entry-1", "workspace-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{
			{ID: integrationID, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 100}},
		},
	}
	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "test@example.com",
		MessageID:     "msg-1",
		Payload: domain.EmailQueuePayload{
			FromAddress: "warmup@send.fr", FromName: "Warmup",
			Subject: "Test", HTMLContent: "<p>Hello</p>", RateLimitPerMinute: 100,
		},
		MaxAttempts: 3,
	}

	// Correctif 2026-09-29 : fusible de réputation, infra saine dans ce test.
	mockMessageHistoryRepo.EXPECT().
		CountComplainedSinceForSenderDomain(gomock.Any(), workspaceID, "send.fr", gomock.Any()).
		Return(0, nil)
	mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), workspaceID, "send.fr", gomock.Any()).
		Return(0, nil)

	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	mockMessageHistoryRepo.EXPECT().
		Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, m *domain.MessageHistory) error {
			assert.Equal(t, "warmup@send.fr", m.VeridianSenderEmail, "le FROM payload doit être persisté en message_history (cap sender)")
			return nil
		})
	mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, entryID).Return(nil)

	worker := NewEmailQueueWorker(mockQueueRepo, mockWorkspaceRepo, mockEmailService, mockMessageHistoryRepo, DefaultWorkerConfig(), mockLogger)
	worker.ctx = context.Background()
	worker.processEntry(workspace, entry)
}

// TestEmailQueueWorker_ProcessEntry_PrefilterSkipsInvalid vérifie le CÂBLAGE du
// gate de pré-filtrage Lot 7 dans processEntry : une adresse syntaxiquement
// invalide est routée vers l'échec PERMANENT (MarkAsProcessing → message_history
// FailedAt → Delete) SANS jamais ouvrir SMTP, et n'est pas re-planifiée.
// Complément du test colocalisé veridian_prefilter_test.go côté worker.go (le
// fichier upstream que ce lot modifie).
func TestEmailQueueWorker_ProcessEntry_PrefilterSkipsInvalid(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	workspace := &domain.Workspace{
		ID: "workspace-1",
		Integrations: []domain.Integration{
			{
				ID:            "integration-1",
				EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 100},
			},
		},
	}
	entry := &domain.EmailQueueEntry{
		ID:            "entry-bad",
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: "integration-1",
		ContactEmail:  "not-an-email", // syntaxe invalide → pré-filtré
		MessageID:     "msg-bad",
		Payload:       domain.EmailQueuePayload{RateLimitPerMinute: 100},
		MaxAttempts:   3,
	}

	// Chemin PERMANENT (handleError non-retryable) : MarkAsProcessing + Upsert
	// (FailedAt) + Delete. AUCUN SendEmail, AUCUN SetNextRetry → ctrl.Finish() le
	// garantit (re-tentative en boucle exclue).
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "workspace-1", "entry-bad").Return(nil)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "workspace-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, msg *domain.MessageHistory) error {
			assert.NotNil(t, msg.FailedAt, "échec permanent : FailedAt doit être posé")
			return nil
		})
	mockQueueRepo.EXPECT().Delete(gomock.Any(), "workspace-1", "entry-bad").Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	worker.processEntry(workspace, entry)
}

// TestEmailQueueWorker_ProcessEntry_OutsideSendingWindowReschedules vérifie le
// CÂBLAGE du gate sending-window dans processEntry (le diff worker.go de ce lot) :
// hors fenêtre, l'entrée est RE-PLANIFIÉE via SetNextRetry SANS MarkAsProcessing
// (donc sans incrément d'attempts) et SANS SendEmail. Complément du test
// colocalisé veridian_sending_window_gate_test.go pour le worker.go.
func TestEmailQueueWorker_ProcessEntry_OutsideSendingWindowReschedules(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	// Fenêtre GARANTIE fermée : un seul jour autorisé qui n'est pas aujourd'hui,
	// déterministe quelle que soit l'heure de CI (pas de dépendance à minuit).
	closedDay := int((time.Now().UTC().Weekday() + 3) % 7) // +3 jours = jamais aujourd'hui
	window := &domain.VeridianSendingWindow{
		Days: []int{closedDay}, StartHour: 9, EndHour: 18, Timezone: "UTC",
	}
	workspace := &domain.Workspace{
		ID:       "workspace-1",
		Settings: domain.WorkspaceSettings{VeridianSendingWindow: window},
		Integrations: []domain.Integration{
			{
				ID:            "integration-1",
				EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 100},
			},
		},
	}
	entry := &domain.EmailQueueEntry{
		ID:            "entry-windowed",
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: "integration-1",
		ContactEmail:  "test@gmail.com",
		MessageID:     "msg-w",
		Payload:       domain.EmailQueuePayload{RateLimitPerMinute: 100},
		Attempts:      0,
		MaxAttempts:   3,
	}

	// Seul SetNextRetry est attendu (skip-and-reschedule). AUCUN MarkAsProcessing,
	// AUCUN SendEmail → ctrl.Finish() garantit qu'aucune autre interaction n'a lieu.
	mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), "workspace-1", "entry-windowed", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, next time.Time) error {
			assert.True(t, next.After(time.Now()), "reprogrammé dans le futur")
			return nil
		})

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()
	// Classifier MX déterministe (zéro DNS) — cohérent avec les autres tests gate.
	worker.SetVeridianMXClassifier(domain.NewVeridianMXClassifier(&queueTestNXDOMAINResolver{}))

	// Vérifie qu'aucun attempt n'est consommé.
	assert.Equal(t, 0, entry.Attempts)
	worker.processEntry(workspace, entry)
	assert.Equal(t, 0, entry.Attempts, "skip hors fenêtre ne consomme pas d'attempt")
}

func TestEmailQueueWorker_ProcessEntry_SendFailure(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	// Setup logger
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

	integrationID := "integration-1"
	entryID := "entry-1"
	workspaceID := "workspace-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{
			{
				ID: integrationID,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 100,
				},
			},
		},
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "test@example.com",
		MessageID:     "msg-1",
		Payload: domain.EmailQueuePayload{
			FromAddress:        "sender@example.com",
			FromName:           "Sender",
			Subject:            "Test Subject",
			HTMLContent:        "<p>Hello</p>",
			RateLimitPerMinute: 100,
		},
		Attempts:    0,
		MaxAttempts: 3,
	}

	sendErr := errors.New("SMTP connection failed")

	// Correctif 2026-09-29 : fusible de réputation, infra saine dans ce test.
	mockMessageHistoryRepo.EXPECT().
		CountComplainedSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)
	mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)

	// Expect calls in order
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(sendErr)
	// Correctif 2026-09-29 (incident robertbrunon 28-29/09, automation ecomscale) :
	// un échec SMTP réel ne doit JAMAIS poser sent_at, même si failed_at et
	// status_info sont bien renseignés (visible + retry). Avant le correctif,
	// upsertMessageHistory posait SentAt=now inconditionnellement : ce test est
	// rouge sur le code non corrigé (msg.SentAt non-nil) et vert après.
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, msg *domain.MessageHistory) error {
			require.NotNil(t, msg)
			require.Nil(t, msg.SentAt, "un echec SMTP ne doit jamais poser sent_at")
			require.NotNil(t, msg.FailedAt, "un echec SMTP doit rester visible via FailedAt")
			require.NotNil(t, msg.StatusInfo, "un echec SMTP doit exposer l'erreur via StatusInfo")
			return nil
		}).Times(1)
	// After failure, should schedule retry
	mockQueueRepo.EXPECT().MarkAsFailed(gomock.Any(), workspaceID, entryID, sendErr.Error(), gomock.Any()).Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	// Process the entry
	worker.processEntry(workspace, entry)
}

func TestEmailQueueWorker_ProcessEntry_MaxAttemptsExceeded(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	// Setup logger
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

	integrationID := "integration-1"
	entryID := "entry-1"
	workspaceID := "workspace-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{
			{
				ID: integrationID,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 100,
				},
			},
		},
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "test@example.com",
		MessageID:     "msg-1",
		Payload: domain.EmailQueuePayload{
			FromAddress:        "sender@example.com",
			FromName:           "Sender",
			Subject:            "Test Subject",
			HTMLContent:        "<p>Hello</p>",
			RateLimitPerMinute: 100,
		},
		Attempts:    2, // Already 2 attempts
		MaxAttempts: 3, // Max is 3, so after this attempt it should be deleted
	}

	sendErr := errors.New("SMTP connection failed")

	// Correctif 2026-09-29 : fusible de réputation, infra saine dans ce test.
	mockMessageHistoryRepo.EXPECT().
		CountComplainedSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)
	mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)

	// Expect calls in order
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(sendErr)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
	// Should delete the entry since attempts >= maxAttempts after increment (message_history tracks failure)
	mockQueueRepo.EXPECT().Delete(gomock.Any(), workspaceID, entryID).Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	// Process the entry
	worker.processEntry(workspace, entry)
}

func TestEmailQueueWorker_ProcessEntry_IntegrationNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	// Setup logger
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

	workspaceID := "workspace-1"
	entryID := "entry-1"

	workspace := &domain.Workspace{
		ID:           workspaceID,
		Integrations: []domain.Integration{}, // No integrations
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: "non-existent-integration",
		ContactEmail:  "test@example.com",
		MessageID:     "msg-1",
		Payload:       domain.EmailQueuePayload{},
		Attempts:      0,
		MaxAttempts:   3,
	}

	// Expect mark as processing
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil)
	// Upsert message history is called even when integration not found (error case)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
	// Expect mark as failed due to integration not found (will retry)
	mockQueueRepo.EXPECT().MarkAsFailed(gomock.Any(), workspaceID, entryID, gomock.Any(), gomock.Any()).Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	worker.processEntry(workspace, entry)
}

func TestEmailQueueWorker_ProcessEntry_MarkAsProcessingFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	// Setup logger
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	workspaceID := "workspace-1"
	entryID := "entry-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		IntegrationID: "integration-1",
	}

	// MarkAsProcessing fails (maybe another worker grabbed it)
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).
		Return(errors.New("entry already processing"))

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	// Should return early without sending
	worker.processEntry(workspace, entry)
	// No further expectations means the test passes if it doesn't try to send
}

func TestEmailQueueWorker_GetStats(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		nil,
		mockLogger,
	)

	// Prime the rate limiter with some entries
	worker.rateLimiter.GetOrCreateLimiter("integration-1", 60)
	worker.rateLimiter.GetOrCreateLimiter("integration-2", 120)

	stats := worker.GetStats()

	assert.Len(t, stats, 2)
	_, ok1 := stats["integration-1"]
	assert.True(t, ok1)
	_, ok2 := stats["integration-2"]
	assert.True(t, ok2)
}

func TestEmailQueueWorker_GetConfig(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	customConfig := &EmailQueueWorkerConfig{
		WorkerCount:  10,
		PollInterval: 5 * time.Second,
		BatchSize:    100,
		MaxRetries:   5,
	}

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		customConfig,
		mockLogger,
	)

	config := worker.GetConfig()

	assert.Equal(t, customConfig, config)
	assert.Equal(t, 10, config.WorkerCount)
	assert.Equal(t, 5*time.Second, config.PollInterval)
	assert.Equal(t, 100, config.BatchSize)
	assert.Equal(t, 5, config.MaxRetries)
}

func TestEmailQueueWorker_ProcessWorkspace(t *testing.T) {
	t.Run("processes pending entries", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

		integrationID := "integration-1"
		workspaceID := "workspace-1"

		workspace := &domain.Workspace{
			ID: workspaceID,
			Integrations: []domain.Integration{
				{
					ID: integrationID,
					EmailProvider: domain.EmailProvider{
						Kind:               domain.EmailProviderKindSMTP,
						RateLimitPerMinute: 6000, // High rate for test
					},
				},
			},
		}

		entries := []*domain.EmailQueueEntry{
			{
				ID:            "entry-1",
				Status:        domain.EmailQueueStatusPending,
				SourceType:    domain.EmailQueueSourceBroadcast,
				SourceID:      "broadcast-1",
				IntegrationID: integrationID,
				ContactEmail:  "test1@example.com",
				MessageID:     "msg-1",
				Payload: domain.EmailQueuePayload{
					RateLimitPerMinute: 6000,
				},
				Attempts:    0,
				MaxAttempts: 3,
			},
		}

		mockQueueRepo.EXPECT().FetchPending(gomock.Any(), workspaceID, gomock.Any()).Return(entries, nil)
		mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, "entry-1").Return(nil)
		mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
		mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
		mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, "entry-1").Return(nil)

		worker := NewEmailQueueWorker(
			mockQueueRepo,
			mockWorkspaceRepo,
			mockEmailService,
			mockMessageHistoryRepo,
			DefaultWorkerConfig(),
			mockLogger,
		)

		worker.ctx = context.Background()
		worker.processWorkspace(workspace)
	})

	t.Run("handles empty queue", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		workspaceID := "workspace-1"
		workspace := &domain.Workspace{ID: workspaceID}

		// Return empty entries
		mockQueueRepo.EXPECT().FetchPending(gomock.Any(), workspaceID, gomock.Any()).Return([]*domain.EmailQueueEntry{}, nil)

		worker := NewEmailQueueWorker(
			mockQueueRepo,
			mockWorkspaceRepo,
			mockEmailService,
			mockMessageHistoryRepo,
			DefaultWorkerConfig(),
			mockLogger,
		)

		worker.ctx = context.Background()
		worker.processWorkspace(workspace)
		// Should complete without processing anything
	})

	t.Run("handles fetch error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

		workspaceID := "workspace-1"
		workspace := &domain.Workspace{ID: workspaceID}

		// Return error
		mockQueueRepo.EXPECT().FetchPending(gomock.Any(), workspaceID, gomock.Any()).
			Return(nil, errors.New("database error"))

		worker := NewEmailQueueWorker(
			mockQueueRepo,
			mockWorkspaceRepo,
			mockEmailService,
			mockMessageHistoryRepo,
			DefaultWorkerConfig(),
			mockLogger,
		)

		worker.ctx = context.Background()
		worker.processWorkspace(workspace)
		// Should log error and return
	})
}

func TestEmailQueueWorker_ProcessAllWorkspaces(t *testing.T) {
	t.Run("processes multiple workspaces", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		workspaces := []*domain.Workspace{
			{ID: "workspace-1"},
			{ID: "workspace-2"},
		}

		mockWorkspaceRepo.EXPECT().List(gomock.Any()).Return(workspaces, nil)

		// Each workspace will fetch (and return empty)
		mockQueueRepo.EXPECT().FetchPending(gomock.Any(), "workspace-1", gomock.Any()).Return([]*domain.EmailQueueEntry{}, nil)
		mockQueueRepo.EXPECT().FetchPending(gomock.Any(), "workspace-2", gomock.Any()).Return([]*domain.EmailQueueEntry{}, nil)

		worker := NewEmailQueueWorker(
			mockQueueRepo,
			mockWorkspaceRepo,
			mockEmailService,
			mockMessageHistoryRepo,
			DefaultWorkerConfig(),
			mockLogger,
		)

		worker.ctx = context.Background()
		worker.processAllWorkspaces()
	})

	t.Run("handles workspace list error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
		mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
		mockLogger := pkgmocks.NewMockLogger(ctrl)

		mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

		mockWorkspaceRepo.EXPECT().List(gomock.Any()).Return(nil, errors.New("database error"))

		worker := NewEmailQueueWorker(
			mockQueueRepo,
			mockWorkspaceRepo,
			mockEmailService,
			mockMessageHistoryRepo,
			DefaultWorkerConfig(),
			mockLogger,
		)

		worker.ctx = context.Background()
		worker.processAllWorkspaces()
		// Should log error and return
	})
}

// Start : une lecture ratée de la liste des espaces n'arrête pas la boucle. Base système coupée quelques secondes, les envois reprennent seuls.
func TestEmailQueueWorker_StartSurvivesWorkspaceListError(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error("Failed to list workspaces").Times(1)

	gomock.InOrder(
		mockWorkspaceRepo.EXPECT().List(gomock.Any()).Return(nil, errors.New("connection refused")),
		mockWorkspaceRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{{ID: "workspace-1"}}, nil).MinTimes(1),
	)
	served := make(chan struct{}, 1)
	mockQueueRepo.EXPECT().FetchPending(gomock.Any(), "workspace-1", gomock.Any()).DoAndReturn(
		func(context.Context, string, int) ([]*domain.EmailQueueEntry, error) {
			select {
			case served <- struct{}{}:
			default:
			}
			return nil, nil
		}).MinTimes(1)

	worker := NewEmailQueueWorker(mockQueueRepo, mockWorkspaceRepo, mocks.NewMockEmailServiceInterface(ctrl), mocks.NewMockMessageHistoryRepository(ctrl),
		&EmailQueueWorkerConfig{WorkerCount: 1, PollInterval: 10 * time.Millisecond, BatchSize: 10, MaxRetries: 3}, mockLogger)
	require.NoError(t, worker.Start(context.Background()))
	defer worker.Stop()
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("la boucle s'est arrêtée sur une erreur de lecture")
	}
}

func TestEmailQueueWorker_ProcessWithoutCallbacks(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

	integrationID := "integration-1"
	workspaceID := "workspace-1"
	entryID := "entry-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{
			{
				ID: integrationID,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 100,
				},
			},
		},
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "test@example.com",
		MessageID:     "msg-1",
		Payload: domain.EmailQueuePayload{
			RateLimitPerMinute: 100,
		},
		Attempts:    0,
		MaxAttempts: 3,
	}

	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
	mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, entryID).Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	// Should work without panicking (no callbacks needed anymore)
	worker.processEntry(workspace, entry)
}

func TestEmailQueueWorker_RateLimiting(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	integrationID := "integration-1"
	workspaceID := "workspace-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{
			{
				ID: integrationID,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 6000, // 100 per second
				},
			},
		},
	}

	// Process multiple entries to exercise rate limiting
	var processedCount int32

	for i := 0; i < 3; i++ {
		entry := &domain.EmailQueueEntry{
			ID:            "entry-" + string(rune('1'+i)),
			Status:        domain.EmailQueueStatusPending,
			SourceType:    domain.EmailQueueSourceBroadcast,
			SourceID:      "broadcast-1",
			IntegrationID: integrationID,
			ContactEmail:  "test@example.com",
			MessageID:     "msg-" + string(rune('1'+i)),
			Payload: domain.EmailQueuePayload{
				RateLimitPerMinute: 6000,
			},
			Attempts:    0,
			MaxAttempts: 3,
		}

		mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entry.ID).Return(nil)
		mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).DoAndReturn(
			func(ctx context.Context, req domain.SendEmailProviderRequest, isMarketing bool) error {
				atomic.AddInt32(&processedCount, 1)
				return nil
			},
		)
		mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
		mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, entry.ID).Return(nil)
	}

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	// Process entries
	for i := 0; i < 3; i++ {
		entry := &domain.EmailQueueEntry{
			ID:            "entry-" + string(rune('1'+i)),
			Status:        domain.EmailQueueStatusPending,
			SourceType:    domain.EmailQueueSourceBroadcast,
			SourceID:      "broadcast-1",
			IntegrationID: integrationID,
			ContactEmail:  "test@example.com",
			MessageID:     "msg-" + string(rune('1'+i)),
			Payload: domain.EmailQueuePayload{
				RateLimitPerMinute: 6000,
			},
			Attempts:    0,
			MaxAttempts: 3,
		}
		worker.processEntry(workspace, entry)
	}

	assert.Equal(t, int32(3), processedCount)
}

func TestEmailQueueWorker_DefaultRateLimit(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	integrationID := "integration-1"
	workspaceID := "workspace-1"

	// Workspace with no rate limit configured
	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{
			{
				ID: integrationID,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 0, // No rate limit configured
				},
			},
		},
	}

	entry := &domain.EmailQueueEntry{
		ID:            "entry-1",
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "test@example.com",
		MessageID:     "msg-1",
		Payload: domain.EmailQueuePayload{
			RateLimitPerMinute: 0, // No rate limit in payload either
		},
		Attempts:    0,
		MaxAttempts: 3,
	}

	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, "entry-1").Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
	mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, "entry-1").Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	// Should use default rate limit of 60 (1 per second)
	worker.processEntry(workspace, entry)

	// Check the rate limiter has the integration with default rate
	rate := worker.rateLimiter.GetCurrentRate(integrationID)
	// Default is 60/min = 1/sec
	assert.InDelta(t, 1.0, rate, 0.001)
}

func TestEmailQueueWorker_ProcessEntry_StoresTemplateDataInMessageHistory(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	// Setup logger
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

	integrationID := "integration-1"
	entryID := "entry-1"
	workspaceID := "workspace-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
		Settings: domain.WorkspaceSettings{
			SecretKey: "test-secret",
		},
		Integrations: []domain.Integration{
			{
				ID: integrationID,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 100,
				},
			},
		},
	}

	// Create entry with template data (as it would be after the fix)
	templateData := map[string]interface{}{
		"contact": map[string]interface{}{
			"email":      "test@example.com",
			"first_name": "John",
		},
		"unsubscribe_url":         "https://example.com/unsub?token=abc",
		"notification_center_url": "https://example.com/notification-center?wid=workspace-1",
		"broadcast": map[string]interface{}{
			"id":   "broadcast-1",
			"name": "Weekly Newsletter",
		},
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "test@example.com",
		MessageID:     "msg-1",
		TemplateID:    "template-1",
		Payload: domain.EmailQueuePayload{
			FromAddress:        "sender@example.com",
			FromName:           "Sender",
			Subject:            "Test Subject",
			HTMLContent:        "<p>Hello</p>",
			RateLimitPerMinute: 100,
			TemplateVersion:    1,
			ListID:             "list-1",
			TemplateData:       templateData, // This is what we're testing
		},
		Attempts:    0,
		MaxAttempts: 3,
	}

	// Correctif 2026-09-29 : fusible de réputation, infra saine dans ce test.
	mockMessageHistoryRepo.EXPECT().
		CountComplainedSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)
	mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)

	// Expect calls in order
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

	// Verify that message history receives the template data
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, wid, secretKey string, msg *domain.MessageHistory) error {
			// Verify template data is passed to message history
			assert.NotNil(t, msg.MessageData.Data, "MessageData.Data should not be nil")
			assert.Equal(t, templateData, msg.MessageData.Data, "Template data should be passed to message history")

			// Verify other fields are set correctly
			assert.Equal(t, "msg-1", msg.ID)
			assert.Equal(t, "test@example.com", msg.ContactEmail)
			assert.Equal(t, "template-1", msg.TemplateID)
			assert.Equal(t, int64(1), msg.TemplateVersion)
			assert.Equal(t, "email", msg.Channel)
			assert.NotNil(t, msg.BroadcastID)
			assert.Equal(t, "broadcast-1", *msg.BroadcastID)
			assert.NotNil(t, msg.ListID)
			assert.Equal(t, "list-1", *msg.ListID)

			return nil
		})

	mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, entryID).Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	// Process the entry
	worker.processEntry(workspace, entry)
}

func TestEmailQueueWorker_UpsertMessageHistory_UsesAttemptTimeForSentAt(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	historyRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	queuedAt := time.Now().UTC().Add(-12 * time.Hour)
	entry := &domain.EmailQueueEntry{
		ID:            "entry-overnight",
		IntegrationID: "gmail-profile-1",
		MessageID:     "message-overnight",
		ContactEmail:  "lead@example.com",
		TemplateID:    "template-1",
		CreatedAt:     queuedAt,
	}

	beforeAttempt := time.Now().UTC()
	historyRepo.EXPECT().
		Upsert(gomock.Any(), "workspace-1", "secret", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, message *domain.MessageHistory) error {
			assert.Equal(t, queuedAt, message.CreatedAt, "created_at must preserve the enqueue time")
			assert.False(t, message.SentAt.Before(beforeAttempt), "sent_at must use the actual attempt time")
			assert.False(t, message.SentAt.Equal(queuedAt), "sent_at must not reuse the enqueue time")
			assert.Equal(t, "gmail-profile-1", message.VeridianProfileID)
			return nil
		})

	worker := &EmailQueueWorker{messageHistoryRepo: historyRepo}
	worker.upsertMessageHistory(context.Background(), "workspace-1", "secret", entry, nil)
}

func TestEmailQueueWorker_GetMinEmailRateLimit(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		nil,
		mockLogger,
	)

	t.Run("returns default when no email integrations", func(t *testing.T) {
		workspace := &domain.Workspace{
			ID:           "workspace-1",
			Integrations: []domain.Integration{},
		}

		rate := worker.getMinEmailRateLimit(workspace)
		assert.Equal(t, 60, rate)
	})

	t.Run("returns single integration rate", func(t *testing.T) {
		workspace := &domain.Workspace{
			ID: "workspace-1",
			Integrations: []domain.Integration{
				{
					ID:   "integration-1",
					Type: domain.IntegrationTypeEmail,
					EmailProvider: domain.EmailProvider{
						Kind:               domain.EmailProviderKindSMTP,
						RateLimitPerMinute: 20,
					},
				},
			},
		}

		rate := worker.getMinEmailRateLimit(workspace)
		assert.Equal(t, 20, rate)
	})

	t.Run("returns minimum across multiple integrations", func(t *testing.T) {
		workspace := &domain.Workspace{
			ID: "workspace-1",
			Integrations: []domain.Integration{
				{
					ID:   "integration-1",
					Type: domain.IntegrationTypeEmail,
					EmailProvider: domain.EmailProvider{
						Kind:               domain.EmailProviderKindSMTP,
						RateLimitPerMinute: 100,
					},
				},
				{
					ID:   "integration-2",
					Type: domain.IntegrationTypeEmail,
					EmailProvider: domain.EmailProvider{
						Kind:               domain.EmailProviderKindSES,
						RateLimitPerMinute: 20, // This is the minimum
					},
				},
				{
					ID:   "integration-3",
					Type: domain.IntegrationTypeEmail,
					EmailProvider: domain.EmailProvider{
						Kind:               domain.EmailProviderKindSMTP,
						RateLimitPerMinute: 50,
					},
				},
			},
		}

		rate := worker.getMinEmailRateLimit(workspace)
		assert.Equal(t, 20, rate)
	})

	t.Run("ignores non-email integrations", func(t *testing.T) {
		workspace := &domain.Workspace{
			ID: "workspace-1",
			Integrations: []domain.Integration{
				{
					ID:   "integration-1",
					Type: domain.IntegrationTypeSupabase,
				},
				{
					ID:   "integration-2",
					Type: domain.IntegrationTypeEmail,
					EmailProvider: domain.EmailProvider{
						Kind:               domain.EmailProviderKindSMTP,
						RateLimitPerMinute: 30,
					},
				},
			},
		}

		rate := worker.getMinEmailRateLimit(workspace)
		assert.Equal(t, 30, rate)
	})

	// Veridian fork — alignement de capacité multi-SMTP : le batch sizing
	// dimensionne sur le débit EFFECTIF (RateLimitPerMinute · N senders).
	t.Run("multi-SMTP: capacity aligned on sender count", func(t *testing.T) {
		workspace := &domain.Workspace{
			ID: "workspace-1",
			Integrations: []domain.Integration{
				{
					ID:   "integration-1",
					Type: domain.IntegrationTypeEmail,
					EmailProvider: domain.EmailProvider{
						Kind:               domain.EmailProviderKindSMTP,
						RateLimitPerMinute: 10,
						Senders: []domain.EmailSender{
							{ID: "s1", Email: "a@agences-veridian.fr"},
							{ID: "s2", Email: "b@agences-veridian.fr"},
							{ID: "s3", Email: "c@agences-veridian.fr"},
						},
					},
				},
			},
		}
		// 3 senders à 10/min → 30/min effectif.
		assert.Equal(t, 30, worker.getMinEmailRateLimit(workspace))
	})

	t.Run("single sender: rate unchanged (non-regression)", func(t *testing.T) {
		workspace := &domain.Workspace{
			ID: "workspace-1",
			Integrations: []domain.Integration{
				{
					ID:   "integration-1",
					Type: domain.IntegrationTypeEmail,
					EmailProvider: domain.EmailProvider{
						Kind:               domain.EmailProviderKindSMTP,
						RateLimitPerMinute: 25,
						Senders:            []domain.EmailSender{{ID: "s1", Email: "a@a.fr"}},
					},
				},
			},
		}
		assert.Equal(t, 25, worker.getMinEmailRateLimit(workspace))
	})
}

func TestEmailQueueWorker_DynamicBatchSize(t *testing.T) {
	t.Run("calculates effective batch size based on rate limit", func(t *testing.T) {
		// Test the formula: (minRate * 45) / 60
		testCases := []struct {
			name              string
			minRate           int
			configBatchSize   int
			expectedBatchSize int
		}{
			{"low rate 20/min", 20, 50, 15},      // (20*45)/60 = 15
			{"medium rate 60/min", 60, 50, 45},   // (60*45)/60 = 45
			{"high rate 1000/min", 1000, 50, 50}, // (1000*45)/60 = 750, capped at 50
			{"very low rate 10/min", 10, 50, 7},  // (10*45)/60 = 7
			{"rate 1/min", 1, 50, 1},             // (1*45)/60 = 0, min is 1
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				// Apply the same formula as in processWorkspace
				effectiveBatchSize := (tc.minRate * 45) / 60
				if effectiveBatchSize < 1 {
					effectiveBatchSize = 1
				}
				if effectiveBatchSize > tc.configBatchSize {
					effectiveBatchSize = tc.configBatchSize
				}

				assert.Equal(t, tc.expectedBatchSize, effectiveBatchSize)
			})
		}
	})
}

// TestEmailQueueWorker_ProcessEntry_DailyCapSkips prouve le WIRING du gate de
// plafond journalier dans processEntry (Veridian fork) : quand le cap par
// destinataire est atteint, l'entrée est re-planifiée via SetNextRetry SANS
// consommer d'attempt (pas de MarkAsProcessing) ni envoyer (pas de SendEmail).
// Même contrat skip-and-reschedule que le circuit breaker et le throttle minute.
func TestEmailQueueWorker_ProcessEntry_DailyCapSkips(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	const integrationID = "integration-1"
	const entryID = "entry-cap"
	const workspaceID = "workspace-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
		Settings: domain.WorkspaceSettings{
			// 1 mail/jour/destinataire.
			VeridianPerRecipientDailyCap: 1,
		},
		Integrations: []domain.Integration{
			{
				ID: integrationID,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 100,
				},
			},
		},
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "victim@gmail.com",
		MessageID:     "msg-cap",
		Payload:       domain.EmailQueuePayload{RateLimitPerMinute: 100},
		Attempts:      0,
		MaxAttempts:   3,
	}

	// Déjà 1 envoi aujourd'hui → cap atteint.
	mockMessageHistoryRepo.EXPECT().
		CountSentSinceForContact(gomock.Any(), workspaceID, "victim@gmail.com", gomock.Any()).
		Return(1, nil)

	// Skip-and-reschedule : SetNextRetry appelé, mais PAS MarkAsProcessing,
	// PAS SendEmail (gomock échoue si ces appels non attendus surviennent).
	mockQueueRepo.EXPECT().
		SetNextRetry(gomock.Any(), workspaceID, entryID, gomock.Any()).
		Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	worker.processEntry(workspace, entry)

	// L'entrée n'a pas consommé d'attempt (skip avant MarkAsProcessing).
	assert.Equal(t, 0, entry.Attempts)
}

// TestEmailQueueWorker_ProcessEntry_NoDailyCapSends prouve la non-régression :
// sans cap configuré, processEntry envoie normalement (le gate est un no-op).
func TestEmailQueueWorker_ProcessEntry_NoDailyCapSends(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	const integrationID = "integration-1"
	const entryID = "entry-ok"
	const workspaceID = "workspace-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
		// Aucun cap → gate no-op, aucun COUNT attendu.
		Integrations: []domain.Integration{
			{
				ID: integrationID,
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: 100,
				},
			},
		},
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "ok@gmail.com",
		MessageID:     "msg-ok",
		Payload:       domain.EmailQueuePayload{RateLimitPerMinute: 100},
		MaxAttempts:   3,
	}

	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
	mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, entryID).Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()

	worker.processEntry(workspace, entry)
}

// TestEmailQueueWorker_ProcessEntry_VeridianInfraRateThrottle prouve que
// processEntry passe bien l'infra (integration.EmailProvider) au gate de
// throttle par classe (R2) : le débit Veridian est posé UNIQUEMENT sur
// l'intégration (ni broadcast ni workspace), et il doit s'appliquer. Le 1er
// envoi part (token burst), le 2e immédiat est reporté via SetNextRetry SANS
// MarkAsProcessing ni SendEmail (skip-and-reschedule).
func TestEmailQueueWorker_ProcessEntry_VeridianInfraRateThrottle(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	const workspaceID = "workspace-1"
	const integrationID = "integration-1"

	// Débit cold posé SUR L'INFRA uniquement (workspace.Settings vide, payload vide).
	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{
			{
				ID: integrationID,
				EmailProvider: domain.EmailProvider{
					Kind:                       domain.EmailProviderKindSMTP,
					RateLimitPerMinute:         6000,
					VeridianProviderClassRates: map[string]float64{"google": 1}, // 1 mail/min
				},
			},
		},
	}

	newEntry := func(id string) *domain.EmailQueueEntry {
		return &domain.EmailQueueEntry{
			ID:            id,
			Status:        domain.EmailQueueStatusPending,
			SourceType:    domain.EmailQueueSourceBroadcast,
			SourceID:      "broadcast-1",
			IntegrationID: integrationID,
			ContactEmail:  "lead@gmail.com",
			MessageID:     "msg-" + id,
			Payload:       domain.EmailQueuePayload{RateLimitPerMinute: 6000},
			MaxAttempts:   3,
		}
	}

	worker := NewEmailQueueWorker(
		mockQueueRepo, mockWorkspaceRepo, mockEmailService, mockMessageHistoryRepo,
		DefaultWorkerConfig(), mockLogger,
	)
	worker.ctx = context.Background()

	// 1er envoi : token dispo → traité normalement.
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, "e1").Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
	mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, "e1").Return(nil)
	worker.processEntry(workspace, newEntry("e1"))

	// 2e envoi immédiat : token épuisé (1/min) → reporté via SetNextRetry, AUCUN
	// MarkAsProcessing/SendEmail (preuve que le throttle INFRA s'applique via processEntry).
	mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), workspaceID, "e2", gomock.Any()).Return(nil)
	worker.processEntry(workspace, newEntry("e2"))
}

// TestNewEmailQueueWorker_InstallsMXClassifier verrouille la modif worker.go du
// Lot 4 : le constructeur installe un classifier MX non-nil (resolver réseau par
// défaut). Sans lui, veridianClassifyRecipient retomberait sur la classification
// pure par suffixe — on veut le MX réel sur le hot path.
func TestNewEmailQueueWorker_InstallsMXClassifier(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	worker := NewEmailQueueWorker(
		mockQueueRepo, mockWorkspaceRepo, mockEmailService, mockMessageHistoryRepo,
		DefaultWorkerConfig(), mockLogger,
	)
	worker.ctx = context.Background()

	require.NotNil(t, worker.providerMXClassifier, "le constructeur doit installer un classifier MX")

	// Un suffixe connu se classe sans toucher au réseau (preuve que le
	// classifier est branché et fonctionnel via le helper).
	entry := &domain.EmailQueueEntry{ContactEmail: "x@gmail.com"}
	assert.Equal(t, domain.ProviderClassGoogle, worker.veridianClassifyRecipient(entry))
}

// TestEmailQueueWorker_ProcessEntry_VeridianExcludedClass verrouille le câblage
// worker.go de l'exclusion de classe : un destinataire d'une classe exclue est
// routé en ÉCHEC PERMANENT (MarkAsProcessing → message_history FailedAt → Delete),
// AUCUN SendEmail (skip SMTP), tandis qu'un destinataire d'une classe non exclue
// part normalement. Exclusion posée SUR L'INFRA (cascade niveau intermédiaire).
func TestEmailQueueWorker_ProcessEntry_VeridianExcludedClass(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	const workspaceID = "workspace-1"
	const integrationID = "integration-1"

	// microsoft exclu SUR L'INFRA (workspace.Settings vide, payload vide).
	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{
			{
				ID: integrationID,
				EmailProvider: domain.EmailProvider{
					Kind:                            domain.EmailProviderKindSMTP,
					RateLimitPerMinute:              6000,
					VeridianExcludedProviderClasses: []string{"microsoft"},
				},
			},
		},
	}

	newEntry := func(id, email string) *domain.EmailQueueEntry {
		return &domain.EmailQueueEntry{
			ID:            id,
			Status:        domain.EmailQueueStatusPending,
			SourceType:    domain.EmailQueueSourceBroadcast,
			SourceID:      "broadcast-1",
			IntegrationID: integrationID,
			ContactEmail:  email,
			MessageID:     "msg-" + id,
			Payload:       domain.EmailQueuePayload{RateLimitPerMinute: 6000},
			MaxAttempts:   3,
		}
	}

	worker := NewEmailQueueWorker(
		mockQueueRepo, mockWorkspaceRepo, mockEmailService, mockMessageHistoryRepo,
		DefaultWorkerConfig(), mockLogger,
	)
	worker.ctx = context.Background()

	// Destinataire microsoft (suffixe connu hotmail.com) → échec PERMANENT :
	// MarkAsProcessing (incrémente attempts) → Upsert avec FailedAt → Delete.
	// AUCUN SendEmail attendu (ctrl.Finish() refuse tout appel non déclaré).
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, "e1").Return(nil)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, msg *domain.MessageHistory) error {
			require.NotNil(t, msg)
			require.NotNil(t, msg.FailedAt, "une classe exclue doit tracer un échec permanent (FailedAt)")
			return nil
		}).Times(1)
	mockQueueRepo.EXPECT().Delete(gomock.Any(), workspaceID, "e1").Return(nil)
	worker.processEntry(workspace, newEntry("e1", "prospect@hotmail.com"))

	// Destinataire google (non exclu) → envoi normal complet.
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, "e2").Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
	mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, "e2").Return(nil)
	worker.processEntry(workspace, newEntry("e2", "lead@gmail.com"))
}

// TestEmailQueueWorker_ProcessEntry_BroadcastFinalGuard pins the worker.go
// call-site: the final broadcast guard must run before the SMTP provider call.
func TestEmailQueueWorker_ProcessEntry_BroadcastFinalGuard(t *testing.T) {
	TestBroadcastFinalGuard_StoppedContactNeverReachesSMTPSink(t)
}

// === Veridian fix 2026-09-29 -- callback plumbing regression suite ===
// todo/done/2026-09-29-automation-advance-on-send-only.md
//
// EmailSentCallback/EmailFailedCallback gained a contactEmail parameter so the
// automation executor can resolve which parked contact_automation to
// advance/exit without a second lookup keyed only on messageID. These tests
// pin that the worker actually PASSES entry.ContactEmail through on all three
// call sites (sent, permanent failure, retryable failure) -- SetCallbacks was
// previously wired to nothing in production (dead code), so nothing exercised
// this contract before.

func TestEmailQueueWorker_ProcessEntry_OnEmailSentReceivesContactEmail(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	const workspaceID = "workspace-1"
	const integrationID = "integration-1"
	const entryID = "entry-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{{
			ID: integrationID,
			EmailProvider: domain.EmailProvider{
				Kind:               domain.EmailProviderKindSMTP,
				RateLimitPerMinute: 100,
			},
		}},
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "lead@example.com",
		MessageID:     "msg-1",
		Payload: domain.EmailQueuePayload{
			FromAddress:        "sender@example.com",
			Subject:            "Test Subject",
			HTMLContent:        "<p>Hello</p>",
			RateLimitPerMinute: 100,
		},
		MaxAttempts: 3,
	}

	mockMessageHistoryRepo.EXPECT().
		CountComplainedSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)
	mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
	mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), workspaceID, entryID).Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo, mockWorkspaceRepo, mockEmailService, mockMessageHistoryRepo,
		DefaultWorkerConfig(), mockLogger,
	)
	worker.ctx = context.Background()

	var gotWorkspaceID, gotContactEmail, gotMessageID string
	var gotSourceType domain.EmailQueueSourceType
	var gotSourceID string
	called := 0
	worker.SetCallbacks(
		func(workspaceID string, sourceType domain.EmailQueueSourceType, sourceID, contactEmail, messageID string) {
			called++
			gotWorkspaceID, gotSourceType, gotSourceID, gotContactEmail, gotMessageID =
				workspaceID, sourceType, sourceID, contactEmail, messageID
		},
		nil,
	)

	worker.processEntry(workspace, entry)

	assert.Equal(t, 1, called, "onEmailSent must fire exactly once on a confirmed send")
	assert.Equal(t, workspaceID, gotWorkspaceID)
	assert.Equal(t, domain.EmailQueueSourceBroadcast, gotSourceType)
	assert.Equal(t, "broadcast-1", gotSourceID)
	assert.Equal(t, "lead@example.com", gotContactEmail, "onEmailSent must carry the recipient so a caller can resolve the parked contact_automation without a second lookup")
	assert.Equal(t, "msg-1", gotMessageID)
}

func TestEmailQueueWorker_ProcessEntry_OnEmailFailedReceivesContactEmail_Permanent(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	const workspaceID = "workspace-1"
	const integrationID = "integration-1"
	const entryID = "e1"

	// microsoft excluded on this infra -> permanent, non-retryable rejection.
	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{{
			ID: integrationID,
			EmailProvider: domain.EmailProvider{
				Kind:                            domain.EmailProviderKindSMTP,
				RateLimitPerMinute:              6000,
				VeridianExcludedProviderClasses: []string{"microsoft"},
			},
		}},
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "prospect@hotmail.com",
		MessageID:     "msg-e1",
		Payload:       domain.EmailQueuePayload{RateLimitPerMinute: 6000},
		MaxAttempts:   3,
	}

	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
	mockQueueRepo.EXPECT().Delete(gomock.Any(), workspaceID, entryID).Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo, mockWorkspaceRepo, mockEmailService, mockMessageHistoryRepo,
		DefaultWorkerConfig(), mockLogger,
	)
	worker.ctx = context.Background()

	var gotContactEmail string
	var gotIsPermanent bool
	called := 0
	worker.SetCallbacks(nil, func(workspaceID string, sourceType domain.EmailQueueSourceType, sourceID, contactEmail, messageID string, sendErr error, isPermanent bool) {
		called++
		gotContactEmail = contactEmail
		gotIsPermanent = isPermanent
	})

	worker.processEntry(workspace, entry)

	assert.Equal(t, 1, called, "onEmailFailed must fire exactly once on a permanent rejection")
	assert.True(t, gotIsPermanent, "an excluded provider class is a definitive rejection, never retried")
	assert.Equal(t, "prospect@hotmail.com", gotContactEmail)
}

func TestEmailQueueWorker_ProcessEntry_OnEmailFailedReceivesContactEmail_Retryable(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

	const workspaceID = "workspace-1"
	const integrationID = "integration-1"
	const entryID = "entry-1"

	workspace := &domain.Workspace{
		ID: workspaceID,
		Integrations: []domain.Integration{{
			ID: integrationID,
			EmailProvider: domain.EmailProvider{
				Kind:               domain.EmailProviderKindSMTP,
				RateLimitPerMinute: 100,
			},
		}},
	}

	entry := &domain.EmailQueueEntry{
		ID:            entryID,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: integrationID,
		ContactEmail:  "lead@example.com",
		MessageID:     "msg-1",
		Payload: domain.EmailQueuePayload{
			FromAddress:        "sender@example.com",
			Subject:            "Test Subject",
			HTMLContent:        "<p>Hello</p>",
			RateLimitPerMinute: 100,
		},
		Attempts:    0,
		MaxAttempts: 3,
	}

	sendErr := errors.New("SMTP connection failed")

	mockMessageHistoryRepo.EXPECT().
		CountComplainedSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)
	mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), workspaceID, "example.com", gomock.Any()).
		Return(0, nil)
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), workspaceID, entryID).Return(nil)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(sendErr)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), workspaceID, gomock.Any(), gomock.Any()).Return(nil)
	mockQueueRepo.EXPECT().MarkAsFailed(gomock.Any(), workspaceID, entryID, sendErr.Error(), gomock.Any()).Return(nil)

	worker := NewEmailQueueWorker(
		mockQueueRepo, mockWorkspaceRepo, mockEmailService, mockMessageHistoryRepo,
		DefaultWorkerConfig(), mockLogger,
	)
	worker.ctx = context.Background()

	var gotContactEmail string
	var gotIsPermanent bool
	called := 0
	worker.SetCallbacks(nil, func(workspaceID string, sourceType domain.EmailQueueSourceType, sourceID, contactEmail, messageID string, sendErr error, isPermanent bool) {
		called++
		gotContactEmail = contactEmail
		gotIsPermanent = isPermanent
	})

	worker.processEntry(workspace, entry)

	assert.Equal(t, 1, called, "onEmailFailed must fire on a transient SMTP failure too, so the caller can leave the contact parked")
	assert.False(t, gotIsPermanent, "a transient SMTP error retries (bounded backoff), it must not be reported as permanent")
	assert.Equal(t, "lead@example.com", gotContactEmail)
}

// Veridian — rendu au depilage : apres une panne transitoire du rendu, la
// relance envoie le contenu COURANT du modele, jamais le contenu fige a l'enqueue.
type flakyQueuedEmailRenderer struct {
	calls int
}

func (f *flakyQueuedEmailRenderer) RenderQueuedEmail(context.Context, *domain.Workspace, *domain.EmailQueueEntry) (*RenderedQueuedEmail, error) {
	f.calls++
	if f.calls == 1 {
		return nil, &RenderError{Reason: "contact illisible", Err: errors.New("connection reset")}
	}
	return &RenderedQueuedEmail{Subject: "Sujet courant", HTMLContent: "<p>courant</p>", TextContent: "texte courant"}, nil
}

func TestEmailQueueWorker_RenderAtSend_RetryAfterTransientFailureSendsCurrentContent(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	veridianAllowAutomationSend(t, env, "auto-1", "lead@gmail.com")
	veridianExpectHealthyReputation(env, "ws-1", "agence.example")
	renderer := &flakyQueuedEmailRenderer{}
	env.worker.SetQueuedEmailRenderer(renderer)

	entry := renderAtSendEntry()
	workspace := renderAtSendWorkspace()

	// Tentative 1 : rendu en panne, rien ne part, retry programme.
	// Notre base illisible n'use pas d'essai (28/12/2026, fiche 123) : l'entree n'est reclamee qu'a la tentative 2.
	env.mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), "ws-1", "e1", gomock.Any()).Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "e1").Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.worker.processEntry(workspace, entry)
	assert.Equal(t, "ANCIEN sujet", entry.Payload.Subject, "un rendu en echec ne remplace rien")

	// Tentative 2 : rendu OK, le message part avec le contenu courant.
	var sent domain.SendEmailProviderRequest
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).
		DoAndReturn(func(_ context.Context, req domain.SendEmailProviderRequest, _ bool) error {
			sent = req
			return nil
		})
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e1").Return(nil)
	env.worker.processEntry(workspace, entry)

	assert.Equal(t, 2, renderer.calls)
	assert.Equal(t, "Sujet courant", sent.Subject)
	assert.Equal(t, "texte courant", sent.TextContent)
}

// Fusible de réputation proportionné (07/10) : un worker neuf n'a AUCUN
// ralentissement en mémoire (facteur 1 pour tout couple, débit normal).
func TestNewEmailQueueWorker_ReputationFactorsStartAtNormalRate(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	entry := veridianTestEntryFrom("fresh", "lead@corp.test", "bot@send.test", domain.EmailQueuePayload{})
	require.Equal(t, 1, env.worker.veridianSlowdownFactor(&domain.Workspace{ID: "ws-1"}, entry, "ovh"))
	require.Equal(t, 1, env.worker.veridianSlowdownFactor(nil, veridianTestEntry("nofrom", "lead@corp.test", domain.EmailQueuePayload{}), "ovh"), "sans FROM exploitable : jamais ralenti")
}

// Lot 4 (08/10/2026) : la ligne d'historique d'un mail transactionnel est typee et ne
// porte ni adresse emettrice ni classe, donc aucun compteur commercial ne la voit.
func TestEmailQueueWorker_UpsertMessageHistory_TransactionalEntryIsTypedAndUnattributed(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	entry := veridianTestEntry("t1", "client@gmail.com", domain.EmailQueuePayload{
		FromAddress: "no-reply@tx.example", VeridianProviderClass: "google", VeridianTransactional: true,
	})
	entry.IntegrationID = "tx"
	var row *domain.MessageHistory
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, m *domain.MessageHistory) error { row = m; return nil })
	env.worker.upsertMessageHistory(context.Background(), "ws-1", "secret", entry, nil)
	require.NotNil(t, row)
	assert.Equal(t, domain.VeridianMessageTypeTransactional, row.VeridianMessageType)
	assert.Equal(t, "tx", row.VeridianProfileID)
	assert.Empty(t, row.VeridianSenderEmail)
	assert.Empty(t, row.VeridianProviderClass)

	// Commercial : attribue comme avant.
	commercial := veridianTestEntry("c1", "lead@gmail.com", domain.EmailQueuePayload{FromAddress: "hello@nord.example", VeridianProviderClass: "google"})
	commercial.IntegrationID = "nord"
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, m *domain.MessageHistory) error { row = m; return nil })
	env.worker.upsertMessageHistory(context.Background(), "ws-1", "secret", commercial, nil)
	assert.Empty(t, row.VeridianMessageType)
	assert.Equal(t, "hello@nord.example", row.VeridianSenderEmail)
	assert.Equal(t, "google", row.VeridianProviderClass)
}

// --- Fiche 62 : journal des décisions branché sur le worker (SetDecisionLog, envoi, échec, quota) ---

func TestEmailQueueWorker_SetDecisionLog_PlugsAndUnplugsTheJournal(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	assert.Nil(t, env.worker.decisionLog, "par défaut : pas de journal")

	log := &fakeDecisionLog{}
	env.worker.SetDecisionLog(log)
	assert.Same(t, log, env.worker.decisionLog)

	env.worker.veridianRecordTerminal(&domain.Workspace{ID: "ws-1"}, veridianTestEntry("e1", "a@gmail.com", domain.EmailQueuePayload{}),
		domain.VeridianOutcomeSent, "", "", "int-1", nil)
	assert.Len(t, log.rows, 1, "le journal branché reçoit la décision")

	env.worker.SetDecisionLog(nil)
	assert.Nil(t, env.worker.decisionLog)
	env.worker.veridianRecordTerminal(&domain.Workspace{ID: "ws-1"}, veridianTestEntry("e2", "a@gmail.com", domain.EmailQueuePayload{}),
		domain.VeridianOutcomeSent, "", "", "int-1", nil)
	assert.Len(t, log.rows, 1, "débranché : plus aucune écriture, et pas de panique")
}

// poolSendEnv prépare un envoi qui PART (quota réservé, SMTP accepte).
func poolSendEnv(t *testing.T, reserved bool) (*veridianThrottleTestEnv, *deferralQueueRepo, *fakeDecisionLog, *domain.Workspace, *domain.EmailQueueEntry) {
	env, repo, log := recorderEnv(t)
	env.worker.messageHistoryRepo = &quotaTestRepository{
		MessageHistoryRepository: env.mockMessageHistoryRepo,
		outcomes: map[string]quotaTestOutcome{
			domain.VeridianDailyQuotaKindProviderClass: {result: domain.VeridianDailyQuotaReservationResult{Reserved: reserved, Used: 1}},
		},
	}
	ws := veridianTestWorkspaceWithCaps(map[string]int{"microsoft": 2}, 0)
	entry := veridianTestEntryFrom("e1", "lead@outlook.com", "bot@send.test", domain.EmailQueuePayload{VeridianProviderClass: "microsoft"})
	env.mockMessageHistoryRepo.EXPECT().CountComplainedSinceForSenderDomain(gomock.Any(), "ws-1", "send.test", gomock.Any()).Return(0, nil).AnyTimes()
	env.mockMessageHistoryRepo.EXPECT().CountSentSinceForSenderDomain(gomock.Any(), "ws-1", "send.test", gomock.Any()).Return(0, nil).AnyTimes()
	env.mockMessageHistoryRepo.EXPECT().CountSentSinceForClassAndSenderDomain(gomock.Any(), "ws-1", "microsoft", "send.test", gomock.Any()).Return(0, nil).AnyTimes()
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "e1").Return(nil)
	return env, repo, log, ws, entry
}

func TestEmailQueueWorker_ProcessEntry_AcceptedSend_IsJournaledWithTheGatesThatLetItThrough(t *testing.T) {
	env, repo, log, ws, entry := poolSendEnv(t, true)
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e1").Return(nil)

	env.worker.processEntry(ws, entry)

	assert.Empty(t, repo.got, "un envoi n'enregistre aucun report")
	require.Len(t, log.rows, 1)
	row := log.rows[0]
	assert.Equal(t, domain.VeridianOutcomeSent, row.Outcome)
	assert.Equal(t, "int-1", row.ProfileID)
	assert.Equal(t, "e1", row.EntryID)
	assert.Equal(t, "lead@outlook.com", row.ContactEmail)
	assert.Empty(t, row.Reason)
	require.NotNil(t, row.Trace)
	require.NotEmpty(t, row.Trace.Candidates, "la trace garde l'examen des portes")
	assert.Equal(t, "selected", row.Trace.Candidates[0].Outcome)
}

func TestEmailQueueWorker_ProcessEntry_AcceptedSend_LevelOffWritesNothingButStillSends(t *testing.T) {
	env, _, log, ws, entry := poolSendEnv(t, true)
	ws.Settings.VeridianDecisionLogLevel = domain.VeridianDecisionLogOff
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e1").Return(nil)

	env.worker.processEntry(ws, entry)
	assert.Empty(t, log.rows, "niveau off : aucune ligne, l'envoi n'est pas affecté")
}

func TestEmailQueueWorker_ProcessEntry_AcceptedSend_JournalFailureNeverBlocksTheSend(t *testing.T) {
	env, _, log, ws, entry := poolSendEnv(t, true)
	log.err = errors.New("journal indisponible")
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e1").Return(nil) // gomock exige que l'envoi aille au bout

	env.worker.processEntry(ws, entry)
	assert.Empty(t, log.rows)
}

func TestEmailQueueWorker_ProcessEntry_QuotaDenied_DefersWithQuotaReasonRefundAndJournal(t *testing.T) {
	env, repo, log, ws, entry := poolSendEnv(t, false)
	// Pas d'EXPECT sur SendEmail : tout appel SMTP ferait échouer le test.

	env.worker.processEntry(ws, entry)

	require.Len(t, repo.got, 1)
	d := repo.got[0]
	assert.Equal(t, domain.VeridianReasonQuotaDenied, d.Reason)
	assert.True(t, d.RefundAttempt, "l'entrée était déjà en traitement : la tentative est remboursée")
	assert.Equal(t, "int-1", d.Profile)
	assert.True(t, d.Until.After(time.Now()), "report dans le futur")
	assert.WithinDuration(t, time.Now().Add(veridianDailyCapRecheckInterval), d.Until, 5*time.Second)

	require.Len(t, log.rows, 1)
	assert.Equal(t, domain.VeridianOutcomeDeferred, log.rows[0].Outcome)
	assert.Equal(t, domain.VeridianReasonQuotaDenied, log.rows[0].Reason)
	assert.NotNil(t, log.rows[0].Until)
}

func TestEmailQueueWorker_HandleError_JournalsPermanentFailureWithClassifiedReason(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		wantReason string
	}{
		{"classe exclue", errors.New("excluded_provider_class: microsoft"), domain.VeridianReasonExcludedClass},
		{"destinataire pré-filtré", errors.New("pre-filtered recipient: no MX"), "invalid_recipient"},
		{"rendu impossible", errors.New("render_at_send: template cassé"), domain.VeridianReasonRenderFailed},
		{"autre erreur", errors.New("550 mailbox unknown"), domain.VeridianReasonSendError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, _, log := recorderEnv(t)
			ws := &domain.Workspace{ID: "ws-1"}
			entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
			entry.Attempts, entry.MaxAttempts = 2, 3 // handleError incrémente : 3 >= 3 = définitif
			env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
			env.mockQueueRepo.EXPECT().Delete(gomock.Any(), "ws-1", "e1").Return(nil)

			env.worker.handleError(ws, entry, tc.err, nil)

			require.Len(t, log.rows, 1)
			assert.Equal(t, domain.VeridianOutcomeFailed, log.rows[0].Outcome)
			assert.Equal(t, tc.wantReason, log.rows[0].Reason)
			assert.Equal(t, tc.err.Error(), log.rows[0].Detail)
			assert.Equal(t, "int-1", log.rows[0].ProfileID)
		})
	}
}

// Une tentative qui sera REJOUÉE est journalisée en send_error, même si le texte de
// l'erreur ressemble à un échec définitif : le motif « définitif » ne vaut que si la
// ligne de file est effectivement supprimée.
func TestEmailQueueWorker_HandleError_RetryableAttemptIsJournaledAsSendError(t *testing.T) {
	env, _, log := recorderEnv(t)
	ws := &domain.Workspace{ID: "ws-1"}
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.Attempts, entry.MaxAttempts = 0, 3
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsFailed(gomock.Any(), "ws-1", "e1", gomock.Any(), gomock.Any()).Return(nil)

	env.worker.handleError(ws, entry, errors.New("excluded_provider_class: microsoft"), nil)

	require.Len(t, log.rows, 1)
	assert.Equal(t, domain.VeridianOutcomeFailed, log.rows[0].Outcome)
	assert.Equal(t, domain.VeridianReasonSendError, log.rows[0].Reason)
}

// L'objet réellement envoyé est consigné dans l'historique (clé veridian_subject) : les relances le
// reprennent, et l'activité Mail vers le Hub le met dans message.sent (§5.25). Toutes les sources (avant
// le 27/11, automations seulement : une campagne partait sans objet), seulement sur succès.
func TestEmailQueueWorker_UpsertMessageHistory_RecordsSentSubject(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	entry := veridianTestAutomationEntry("j0", "auto-1", "lead@exemple.fr", threadSender)
	entry.Payload.Subject = "La vente en ligne chez Acme"

	var saved *domain.MessageHistory
	env.mockMessageHistoryRepo.EXPECT().
		Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, m *domain.MessageHistory) error {
			saved = m
			return nil
		})
	env.worker.upsertMessageHistory(context.Background(), "ws-1", "secret", entry, nil)
	require.NotNil(t, saved)
	assert.Equal(t, "La vente en ligne chez Acme", saved.MessageData.Metadata[veridianMetadataSubjectKey])

	// Échec d'envoi : rien à consigner.
	saved = nil
	env.mockMessageHistoryRepo.EXPECT().
		Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, m *domain.MessageHistory) error {
			saved = m
			return nil
		})
	env.worker.upsertMessageHistory(context.Background(), "ws-1", "secret", entry, errors.New("smtp 421"))
	require.NotNil(t, saved)
	assert.Nil(t, saved.MessageData.Metadata)

	// Une campagne aussi (27/11) : sans cela, message.sent d'un broadcast partait sans subject.
	campagne := veridianTestAutomationEntry("j0", "auto-1", "lead@exemple.fr", threadSender)
	campagne.SourceType = domain.EmailQueueSourceBroadcast
	campagne.Payload.Subject = "Nouveautés de novembre"
	saved = nil
	env.mockMessageHistoryRepo.EXPECT().
		Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, m *domain.MessageHistory) error {
			saved = m
			return nil
		})
	env.worker.upsertMessageHistory(context.Background(), "ws-1", "secret", campagne, nil)
	require.NotNil(t, saved)
	assert.Equal(t, "Nouveautés de novembre", saved.MessageData.Metadata[veridianMetadataSubjectKey])
}

// Veridian (12/10/2026) : une relance dont le J0 a ete refuse ne part jamais (porte placee au debut de
// processEntry, cf. veridian_first_mail_gate.go). Supprimer l'appel dans processEntry fait echouer ce test.
func TestVeridianFirstMailGate_ProcessEntryNeverSends(t *testing.T) {
	// Chemin complet : processEntry ne doit atteindre ni la selection de profil ni l'envoi.
	env := newFMEnv(t)
	ws := &domain.Workspace{ID: "ws-1"}
	hist := []*domain.MessageHistory{fmJ0(func(m *domain.MessageHistory) { m.BounceType = domain.VeridianBounceTypePolicy })}
	env.history.EXPECT().GetByContact(gomock.Any(), "ws-1", gomock.Any(), "lead@example.com", gomock.Any(), 0).Return(hist, 1, nil).AnyTimes()
	env.autos.EXPECT().GetByID(gomock.Any(), "ws-1", fmAuto).Return(fmAutomation(domain.AutomationStatusLive), nil).AnyTimes()
	env.queue.EXPECT().Delete(gomock.Any(), "ws-1", "q-1").Return(nil)
	// Aucune attente sur MarkAsProcessing ni sur l'envoi : un appel ferait echouer le test.
	env.worker.processEntry(ws, fmEntry("j4", "tpl-relance"))
	assert.Equal(t, []string{"lead@example.com"}, env.exits)
}

// Le worker de production naît avec un classifieur MX (sinon repli suffixe silencieux).
func TestNewEmailQueueWorker_ProdWorkerHasMXClassifierAndNoFallback(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	worker := NewEmailQueueWorker(
		mocks.NewMockEmailQueueRepository(ctrl),
		mocks.NewMockWorkspaceRepository(ctrl),
		mocks.NewMockEmailServiceInterface(ctrl),
		mocks.NewMockMessageHistoryRepository(ctrl),
		nil,
		pkgmocks.NewMockLogger(ctrl),
	)
	require.NotNil(t, worker.providerMXClassifier, "classifieur MX absent du worker de prod")
	assert.Equal(t, int64(0), worker.mxFallbackCount.Load())
}

// Scission de freemail_fr (22/10, fiche 69) : une entrée qui arrive avec le tag historique freemail_fr est
// classée chez son FAI avant les portes, et c'est cette classe qui est consignée sur message_history.
func TestEmailQueueWorker_ProcessEntry_LegacyFreemailTagIsPersistedAsFAI(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	env.worker.messageHistoryRepo = &quotaTestRepository{
		MessageHistoryRepository: env.mockMessageHistoryRepo,
		outcomes: map[string]quotaTestOutcome{
			domain.VeridianDailyQuotaKindProviderClass: {result: domain.VeridianDailyQuotaReservationResult{Reserved: true, Used: 1}},
		},
	}
	ws := veridianTestWorkspaceWithCaps(map[string]int{"orange": 5}, 0)
	entry := veridianTestEntryFrom("e1", "lead@orange.fr", "bot@send.test", domain.EmailQueuePayload{VeridianProviderClass: domain.ProviderClassFreemailFR})
	env.mockMessageHistoryRepo.EXPECT().CountComplainedSinceForSenderDomain(gomock.Any(), "ws-1", "send.test", gomock.Any()).Return(0, nil).AnyTimes()
	env.mockMessageHistoryRepo.EXPECT().CountSentSinceForSenderDomain(gomock.Any(), "ws-1", "send.test", gomock.Any()).Return(0, nil).AnyTimes()
	// Les portes interrogent la classe FAI, jamais freemail_fr : un appel sur freemail_fr serait inattendu.
	env.mockMessageHistoryRepo.EXPECT().CountSentSinceForClassAndSenderDomain(gomock.Any(), "ws-1", "orange", "send.test", gomock.Any()).Return(0, nil).AnyTimes()
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "e1").Return(nil)
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, m *domain.MessageHistory) error {
			assert.Equal(t, domain.ProviderClassOrange, m.VeridianProviderClass)
			return nil
		})
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e1").Return(nil)

	env.worker.processEntry(ws, entry)
	assert.Equal(t, domain.ProviderClassOrange, entry.Payload.VeridianProviderClass)
}

// Lot A (29/10/2026) : une etape de SendPipeline qui regle l'entree (false) arrete processEntry avant tout
// acces au depot de file, au SMTP ou a l'historique : les mocks sans attente echouent sur le moindre appel.
func TestEmailQueueWorker_ProcessEntry_PipelineStopTouchesNothing(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

	worker := NewEmailQueueWorker(
		mocks.NewMockEmailQueueRepository(ctrl),
		mocks.NewMockWorkspaceRepository(ctrl),
		mocks.NewMockEmailServiceInterface(ctrl),
		mocks.NewMockMessageHistoryRepository(ctrl),
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()
	worker.SetSendPipeline(stopPipeline{})

	workspace := &domain.Workspace{ID: "workspace-1", Integrations: []domain.Integration{{ID: "integration-1"}}}
	entry := &domain.EmailQueueEntry{ID: "entry-1", IntegrationID: "integration-1", ContactEmail: "test@example.com"}
	worker.processEntry(workspace, entry)
}

// stopPipeline regle toute entree des l'etape Pre.
type stopPipeline struct{}

func (stopPipeline) Pre(*SendContext) bool { return false }
func (stopPipeline) Select(*SendContext) bool {
	panic("Select ne doit pas etre appele apres un Pre qui regle l'entree")
}
func (stopPipeline) PreRender(*SendContext) bool { panic("PreRender ne doit pas etre appele") }
func (stopPipeline) PreSend(*SendContext) bool   { panic("PreSend ne doit pas etre appele") }
func (stopPipeline) Record(*SendContext, SendResult) {
	panic("Record ne doit pas etre appele")
}

// Le tourniquet de classe est branché au dépilage : deux envois de suite vers la même classe sont séparés par une
// autre classe quand le lot en contient une. Coupé par VERIDIAN_CLASS_ROTATION=off, le lot garde son ordre.
func TestWorkerVeridianRotateEntries_SeparatesSameClassWhenPossible(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	w := env.worker
	mk := func(id, class string) *domain.EmailQueueEntry {
		return &domain.EmailQueueEntry{ID: id, SourceID: "auto", Priority: 5,
			Payload: domain.EmailQueuePayload{VeridianProviderClass: class}}
	}
	lot := []*domain.EmailQueueEntry{mk("a", "security_gateway"), mk("b", "security_gateway"), mk("c", "ionos")}

	t.Setenv("VERIDIAN_CLASS_ROTATION", "")
	out := w.veridianRotateEntries("ws-rot", lot)
	ids := []string{}
	for _, e := range out {
		ids = append(ids, e.ID)
	}
	assert.Equal(t, []string{"a", "c", "b"}, ids)

	t.Setenv("VERIDIAN_CLASS_ROTATION", "off")
	off := w.veridianRotateEntries("ws-rot-off", lot)
	assert.Equal(t, lot, off, "coupe-circuit : ordre d'origine")
}

// Le cas du 28/12 : la boîte du premier mail est refusée. La relance garde ses essais, ne change pas d'expéditeur, la suivante
// n'ouvre même pas de connexion ; un nouveau mot de passe libère tout, tout de suite.
func TestMailboxAuthRefused_LaRelanceAttendSaBoite(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	nord.UpdatedAt = time.Now().Add(-24 * time.Hour)
	ws := veridianTestPoolWorkspace([]string{"nord", "relai"},
		[]domain.Integration{nord, veridianTestPoolIntegration("relai", "hello@relai-agence.example")}, nil)
	env.mockMessageHistoryRepo.EXPECT().
		GetByContact(gomock.Any(), "ws-1", gomock.Any(), "lead@gmail.com", gomock.Any(), 0).
		Return(veridianTestSequenceHistory("auto-1", "lead@gmail.com", "nord", "hello@nord-propre.example", time.Now().Add(-96*time.Hour)), 1, nil).AnyTimes()
	veridianAllowAutomationSend(t, env, "auto-1", "lead@gmail.com")
	// nord a envoyé cette semaine : l'ancre tient (sinon, fiche 65, la relance peut changer d'adresse au bout de 7 jours).
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), "ws-1", "nord-propre.example", gomock.Any()).Return(1, nil).AnyTimes()
	env.mockMessageHistoryRepo.EXPECT().
		ReputationCountsByClassSinceForSenderDomain(gomock.Any(), "ws-1", "nord-propre.example", gomock.Any()).Return(nil, nil).AnyTimes()
	veridianExpectHealthyReputation(env, "ws-1", "nord-propre.example")
	env.worker.messageHistoryRepo = newVeridianPoolQuotaRepo(env)
	file := &fileDifferee{EmailQueueRepository: env.mockQueueRepo}
	env.worker.queueRepo = file

	// gomock strict : MarkAsFailed, Delete ou Upsert (échec inscrit à l'historique) feraient rougir ce test.
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "r1").Return(nil)
	refus := env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(refus535())

	r1 := veridianTestAutomationEntry("r1", "auto-1", "lead@gmail.com", "hello@nord-propre.example")
	r1.Attempts = 2 // le dernier essai : avant, la personne sortait de sa séquence ici
	env.worker.processEntry(ws, r1)
	require.Len(t, file.reports, 1)
	assert.Equal(t, domain.VeridianReasonMailboxAuthRefused, file.reports[0].Reason)
	assert.True(t, file.reports[0].RefundAttempt, "l'essai est rendu")
	assert.Equal(t, "nord", file.reports[0].Profile)

	r2 := veridianTestAutomationEntry("r2", "auto-1", "lead@gmail.com", "hello@nord-propre.example")
	env.worker.processEntry(ws, r2)
	require.Len(t, file.reports, 2, "boîte retenue : aucune connexion, la relance attend")
	assert.Equal(t, domain.VeridianReasonMailboxAuthRefused, file.reports[1].Reason)
	assert.False(t, file.reports[1].RefundAttempt)
	assert.WithinDuration(t, time.Now().Add(veridianMailboxAuthHold), file.reports[1].Until, time.Minute)
	assert.Equal(t, "nord", r2.IntegrationID, "jamais une autre adresse que celle du premier mail")

	ws.Integrations[0].UpdatedAt = time.Now() // nouveau mot de passe enregistré
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "r2").Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "r2").Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil).After(refus)
	env.worker.processEntry(ws, r2)
	assert.Len(t, file.reports, 2)
}

// animalsd, 06/11/2026 : le nom du serveur d'envoi ne répondait plus. 25 personnes ont usé leurs trois essais, puis sont sorties de
// leur séquence. L'essai est rendu, la boîte n'est pas retenue (son réglage est bon), et le mail part dès que le serveur revient.
func TestEmailQueueWorker_ServeurIntrouvable_LEssaiEstRendu(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := planPauseWorkspace()
	veridianExpectHealthyReputation(env, "ws-1", "nord-propre.example")
	env.worker.messageHistoryRepo = newVeridianPoolQuotaRepo(env)
	file := &fileDifferee{EmailQueueRepository: env.mockQueueRepo}
	env.worker.queueRepo = file
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{FromAddress: "hello@nord-propre.example"})
	entry.IntegrationID, entry.Attempts = "nord", 2

	introuvable := fmt.Errorf("failed to send email: %w", emailerror.BeforeAcceptance(errors.New("failed to connect: dial tcp: lookup smtp.contact.example.fr: no such host")))
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "e1").Return(nil).Times(2)
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(introuvable)
	env.worker.processEntry(ws, entry) // gomock strict : ni MarkAsFailed, ni Delete, ni échec à l'historique
	require.Len(t, file.reports, 1)
	assert.True(t, file.reports[0].RefundAttempt)
	assert.Equal(t, domain.VeridianReasonSendError, file.reports[0].Reason)
	assert.Contains(t, file.reports[0].LastError, "no such host")
	assert.Zero(t, env.worker.veridianMailboxHeld(ws, "nord"))

	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e1").Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.worker.processEntry(ws, entry)
	assert.Len(t, file.reports, 1)
}

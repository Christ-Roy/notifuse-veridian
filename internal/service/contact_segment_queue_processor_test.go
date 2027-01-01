package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
)

func TestNewContactSegmentQueueProcessor(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	assert.NotNil(t, processor)
	assert.NotNil(t, processor.queueRepo)
	assert.NotNil(t, processor.segmentRepo)
	assert.NotNil(t, processor.contactRepo)
	assert.NotNil(t, processor.workspaceRepo)
	assert.NotNil(t, processor.queryBuilder)
	assert.NotNil(t, processor.logger)
	assert.Equal(t, 100, processor.batchSize)
}

func TestContactSegmentQueueProcessor_ProcessQueue_GetConnectionError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()

	mockWorkspaceRepo.EXPECT().
		GetConnection(ctx, "workspace1").
		Return(nil, errors.New("connection failed"))

	count, err := processor.ProcessQueue(ctx, "workspace1")
	assert.Error(t, err)
	assert.Equal(t, 0, count)
	assert.Contains(t, err.Error(), "failed to get workspace connection")
}

func TestContactSegmentQueueProcessor_ProcessQueue_BeginTxError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()
	mockQueueRepo.EXPECT().GetQueueSize(ctx, "workspace1").Return(1, nil)

	// Create a mock DB that fails on BeginTx
	db, mock, err := sqlmock.New()
	var count int
	assert.NoError(t, err)
	defer func() { _ = db.Close() }()

	mockSegmentRepo.EXPECT().GetSegments(ctx, "workspace1", false).Return(nil, nil)

	mock.ExpectBegin().WillReturnError(errors.New("begin tx failed"))

	mockWorkspaceRepo.EXPECT().
		GetConnection(ctx, "workspace1").
		Return(db, nil)

	count, err = processor.ProcessQueue(ctx, "workspace1")
	assert.Error(t, err)
	assert.Equal(t, 0, count)
	assert.Contains(t, err.Error(), "failed to begin transaction")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestContactSegmentQueueProcessor_ProcessQueue_NoPendingContacts(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()
	mockQueueRepo.EXPECT().GetQueueSize(ctx, "workspace1").Return(1, nil)
	mockSegmentRepo.EXPECT().GetSegments(ctx, "workspace1", false).Return(nil, nil)

	// Create a mock DB
	db, mock, err := sqlmock.New()
	var count int
	assert.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectBegin()
	rows := sqlmock.NewRows([]string{"email"})
	mock.ExpectQuery("SELECT email").WillReturnRows(rows)
	mock.ExpectRollback()

	mockWorkspaceRepo.EXPECT().
		GetConnection(ctx, "workspace1").
		Return(db, nil)

	count, err = processor.ProcessQueue(ctx, "workspace1")
	assert.NoError(t, err)
	assert.Equal(t, 0, count)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestContactSegmentQueueProcessor_ProcessQueue_GetSegmentsError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()
	mockQueueRepo.EXPECT().GetQueueSize(ctx, "workspace1").Return(1, nil)
	db, mock, err := sqlmock.New()
	assert.NoError(t, err)
	defer func() { _ = db.Close() }()

	mockWorkspaceRepo.EXPECT().GetConnection(ctx, "workspace1").Return(db, nil)
	mockSegmentRepo.EXPECT().GetSegments(ctx, "workspace1", false).Return(nil, errors.New("segments unavailable"))

	// Les segments se lisent avant la transaction : aucune transaction ne doit s'ouvrir.
	count, err := processor.ProcessQueue(ctx, "workspace1")
	assert.Error(t, err)
	assert.Equal(t, 0, count)
	assert.Contains(t, err.Error(), "failed to get segments")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestContactSegmentQueueProcessor_ProcessQueue_NoActiveSegments(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()
	mockQueueRepo.EXPECT().GetQueueSize(ctx, "workspace1").Return(1, nil)

	// Create a mock DB
	db, mock, err := sqlmock.New()
	var count int
	assert.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectBegin()
	rows := sqlmock.NewRows([]string{"email"}).AddRow("test@test.com")
	mock.ExpectQuery("SELECT email").WillReturnRows(rows)
	mock.ExpectExec("DELETE FROM contact_segment_queue").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	mockWorkspaceRepo.EXPECT().
		GetConnection(ctx, "workspace1").
		Return(db, nil)

	mockSegmentRepo.EXPECT().
		GetSegments(ctx, "workspace1", false).
		Return([]*domain.Segment{}, nil)

	count, err = processor.ProcessQueue(ctx, "workspace1")
	assert.NoError(t, err)
	assert.Equal(t, 1, count)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestContactSegmentQueueProcessor_ProcessQueue_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()
	db, mock, err := sqlmock.New()
	assert.NoError(t, err)
	defer func() { _ = db.Close() }()

	sql := "SELECT email FROM contacts WHERE email LIKE $1"
	segment := &domain.Segment{
		ID:            "segment1",
		Name:          "Test Segment",
		Status:        string(domain.SegmentStatusActive),
		Version:       1,
		GeneratedSQL:  &sql,
		GeneratedArgs: domain.JSONArray{"%test%"},
	}
	ok := sqlmock.NewResult(0, 0)

	// Un paquet : lecture des contacts dus, correspondance (une requête), ajout, retrait, sortie de la file, commit.
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT email").WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("test@test.com"))
	mock.ExpectQuery(`SELECT \$\d+::text AS segment_id`).WillReturnRows(sqlmock.NewRows([]string{"segment_id", "email"}).AddRow("segment1", "test@test.com"))
	mock.ExpectExec("INSERT INTO contact_segments").WillReturnResult(ok)
	mock.ExpectExec("DELETE FROM contact_segments").WillReturnResult(ok)
	mock.ExpectExec("DELETE FROM contact_segment_queue").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	mockQueueRepo.EXPECT().GetQueueSize(ctx, "workspace1").Return(1, nil)
	mockWorkspaceRepo.EXPECT().GetConnection(ctx, "workspace1").Return(db, nil)
	mockSegmentRepo.EXPECT().GetSegments(ctx, "workspace1", false).Return([]*domain.Segment{segment}, nil)

	count, err := processor.ProcessQueue(ctx, "workspace1")
	assert.NoError(t, err)
	assert.Equal(t, 1, count)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestContactSegmentQueueProcessor_ProcessQueue_RemoveFromSegment(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()
	db, mock, err := sqlmock.New()
	assert.NoError(t, err)
	defer func() { _ = db.Close() }()

	sql := "SELECT email FROM contacts WHERE email LIKE $1"
	segment := &domain.Segment{
		ID:            "segment1",
		Name:          "Test Segment",
		Status:        string(domain.SegmentStatusActive),
		Version:       1,
		GeneratedSQL:  &sql,
		GeneratedArgs: domain.JSONArray{"%test%"},
	}
	ok := sqlmock.NewResult(0, 0)

	// Aucune ligne de correspondance : l'appartenance est retirée par le même lot.
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT email").WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("test@test.com"))
	mock.ExpectQuery(`SELECT \$\d+::text AS segment_id`).WillReturnRows(sqlmock.NewRows([]string{"segment_id", "email"}))
	mock.ExpectExec("INSERT INTO contact_segments").WillReturnResult(ok)
	mock.ExpectExec("DELETE FROM contact_segments").WillReturnResult(ok)
	mock.ExpectExec("DELETE FROM contact_segment_queue").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	mockQueueRepo.EXPECT().GetQueueSize(ctx, "workspace1").Return(1, nil)
	mockWorkspaceRepo.EXPECT().GetConnection(ctx, "workspace1").Return(db, nil)
	mockSegmentRepo.EXPECT().GetSegments(ctx, "workspace1", false).Return([]*domain.Segment{segment}, nil)

	count, err := processor.ProcessQueue(ctx, "workspace1")
	assert.NoError(t, err)
	assert.Equal(t, 1, count)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestContactSegmentQueueProcessor_ProcessQueue_RemoveBatchError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
	db, mock, err := sqlmock.New()
	assert.NoError(t, err)
	defer func() { _ = db.Close() }()

	sql := "SELECT email FROM contacts WHERE email LIKE $1"
	segment := &domain.Segment{
		ID:            "segment1",
		Name:          "Test Segment",
		Status:        string(domain.SegmentStatusActive),
		Version:       1,
		GeneratedSQL:  &sql,
		GeneratedArgs: domain.JSONArray{"%test%"},
	}
	ok := sqlmock.NewResult(0, 0)

	// Le retrait de la file échoue : le paquet est rejoué dans une nouvelle transaction, puis contact par contact. Rien ne passe.
	paquet := func() {
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT \$\d+::text AS segment_id`).WillReturnRows(sqlmock.NewRows([]string{"segment_id", "email"}).AddRow("segment1", "test@test.com"))
		mock.ExpectExec("INSERT INTO contact_segments").WillReturnResult(ok)
		mock.ExpectExec("DELETE FROM contact_segments").WillReturnResult(ok)
		mock.ExpectExec("DELETE FROM contact_segment_queue").WillReturnError(errors.New("delete failed"))
		mock.ExpectRollback()
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT email").WillReturnRows(sqlmock.NewRows([]string{"email"}).AddRow("test@test.com"))
	mock.ExpectQuery(`SELECT \$\d+::text AS segment_id`).WillReturnRows(sqlmock.NewRows([]string{"segment_id", "email"}).AddRow("segment1", "test@test.com"))
	mock.ExpectExec("INSERT INTO contact_segments").WillReturnResult(ok)
	mock.ExpectExec("DELETE FROM contact_segments").WillReturnResult(ok)
	mock.ExpectExec("DELETE FROM contact_segment_queue").WillReturnError(errors.New("delete failed"))
	mock.ExpectRollback()
	paquet()
	paquet()

	mockQueueRepo.EXPECT().GetQueueSize(ctx, "workspace1").Return(1, nil)
	mockWorkspaceRepo.EXPECT().GetConnection(ctx, "workspace1").Return(db, nil)
	mockSegmentRepo.EXPECT().GetSegments(ctx, "workspace1", false).Return([]*domain.Segment{segment}, nil)

	count, err := processor.ProcessQueue(ctx, "workspace1")
	assert.NoError(t, err, "un contact qui échoue reste en file, il ne fait pas échouer la passe")
	assert.Equal(t, 0, count)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestContactSegmentQueueProcessor_ProcessContact_NoSegments(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()
	db, _, _ := sqlmock.New()
	defer func() { _ = db.Close() }()

	_, err := processor.correspondances(ctx, nil, []string{"test@test.com"}, []*domain.Segment{})
	assert.NoError(t, err)
}

func TestContactSegmentQueueProcessor_ProcessContact_NoGeneratedSQL(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()
	db, _, _ := sqlmock.New()
	defer func() { _ = db.Close() }()

	segment := &domain.Segment{
		ID:           "segment1",
		Name:         "Test Segment",
		Status:       string(domain.SegmentStatusActive),
		Version:      1,
		GeneratedSQL: nil, // No SQL
	}

	_, err := processor.correspondances(ctx, nil, []string{"test@test.com"}, []*domain.Segment{segment})
	assert.NoError(t, err)
}

func TestContactSegmentQueueProcessor_RebindPlaceholders(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	tests := []struct {
		name     string
		input    string
		offset   int
		expected string
	}{
		{
			name:     "rebind from 1",
			input:    "SELECT * FROM contacts WHERE field = $1 AND other = $2",
			offset:   1,
			expected: "SELECT * FROM contacts WHERE field = $1 AND other = $2",
		},
		{
			name:     "rebind from 5",
			input:    "SELECT * FROM contacts WHERE field = $1 AND other = $2",
			offset:   5,
			expected: "SELECT * FROM contacts WHERE field = $5 AND other = $6",
		},
		{
			name:     "no placeholders",
			input:    "SELECT * FROM contacts",
			offset:   10,
			expected: "SELECT * FROM contacts",
		},
		{
			name:     "multiple digit placeholder",
			input:    "WHERE field = $10",
			offset:   1,
			expected: "WHERE field = $1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := processor.rebindPlaceholders(tt.input, tt.offset)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestContactSegmentQueueProcessor_GetQueueSize(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()

	t.Run("success", func(t *testing.T) {
		mockQueueRepo.EXPECT().
			GetQueueSize(ctx, "workspace1").
			Return(42, nil)

		size, err := processor.GetQueueSize(ctx, "workspace1")
		assert.NoError(t, err)
		assert.Equal(t, 42, size)
	})

	t.Run("error", func(t *testing.T) {
		mockQueueRepo.EXPECT().
			GetQueueSize(ctx, "workspace1").
			Return(0, errors.New("db error"))

		size, err := processor.GetQueueSize(ctx, "workspace1")
		assert.Error(t, err)
		assert.Equal(t, 0, size)
	})
}

func TestContactSegmentQueueProcessor_GetPendingEmailsInTx_Error(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()

	db, mock, err := sqlmock.New()
	assert.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT email").WillReturnError(errors.New("query error"))
	mock.ExpectRollback()

	tx, err := db.Begin()
	assert.NoError(t, err)

	emails, err := processor.getPendingEmailsInTx(ctx, tx, 100)
	assert.Error(t, err)
	assert.Nil(t, emails)
	assert.Contains(t, err.Error(), "failed to query pending emails")

	_ = tx.Rollback()
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestContactSegmentQueueProcessor_RemoveBatchFromQueueInTx_EmptyList(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockQueueRepo := mocks.NewMockContactSegmentQueueRepository(ctrl)
	mockSegmentRepo := mocks.NewMockSegmentRepository(ctrl)
	mockContactRepo := mocks.NewMockContactRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	processor := NewContactSegmentQueueProcessor(
		mockQueueRepo,
		mockSegmentRepo,
		mockContactRepo,
		mockWorkspaceRepo,
		mockLogger,
	)

	ctx := context.Background()

	db, mock, err := sqlmock.New()
	assert.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectBegin()
	mock.ExpectRollback()

	tx, err := db.Begin()
	assert.NoError(t, err)

	err = processor.removeBatchFromQueueInTx(ctx, tx, []string{})
	assert.NoError(t, err)

	_ = tx.Rollback()
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Bornes (fiche 119, relecture) : une requête par groupe, et le même nombre de requêtes pour 1 contact et pour 100. 60 segments à 12
// valeurs, soit 781 paramètres : sous le plafond de PostgreSQL.
func TestContactSegmentQueueProcessor_Correspondances_NombreDeRequetesConstant(t *testing.T) {
	segments := make([]*domain.Segment, 60)
	for i := range segments {
		var marques []string
		args := domain.JSONArray{}
		for j := 1; j <= 12; j++ {
			marques = append(marques, fmt.Sprintf("$%d", j))
			args = append(args, fmt.Sprintf("valeur-%d-%d", i, j))
		}
		requete := "SELECT email FROM contacts WHERE email IN (" + strings.Join(marques, ",") + ")"
		segments[i] = &domain.Segment{ID: fmt.Sprintf("seg-%02d", i), Status: string(domain.SegmentStatusActive),
			GeneratedSQL: &requete, GeneratedArgs: args}
	}

	for _, nombre := range []int{1, 100} {
		db, mock, err := sqlmock.New()
		assert.NoError(t, err)
		mock.ExpectBegin()
		tx, err := db.Begin()
		assert.NoError(t, err)
		mock.ExpectQuery(`SELECT \$\d+::text AS segment_id`).WillReturnRows(sqlmock.NewRows([]string{"segment_id", "email"}))

		emails := make([]string, nombre)
		for i := range emails {
			emails[i] = fmt.Sprintf("c%03d@exemple.fr", i)
		}
		p := NewContactSegmentQueueProcessor(nil, nil, nil, nil, nil)
		_, err = p.correspondances(context.Background(), tx, emails, segments)
		assert.NoError(t, err, "%d contacts", nombre)
		// Exactement une requête : une seconde, non prévue, aurait échoué.
		assert.NoError(t, mock.ExpectationsWereMet(), "%d contacts", nombre)
		_ = db.Close()
	}
}

// Découpage : au-delà du plafond de paramètres, les segments passent en plusieurs requêtes, chacune sous le plafond.
func TestContactSegmentQueueProcessor_GroupesDeSegments_SousLePlafond(t *testing.T) {
	var segments []*domain.Segment
	for i := 0; i < 6000; i++ {
		args := make(domain.JSONArray, 12)
		segments = append(segments, &domain.Segment{ID: fmt.Sprintf("s%d", i), GeneratedArgs: args})
	}
	groupes := groupesDeSegments(segments)
	assert.Greater(t, len(groupes), 1, "6 000 segments à 12 valeurs ne tiennent pas dans une requête")
	total := 0
	for _, g := range groupes {
		parametres := 1
		for _, sg := range g {
			parametres += len(sg.GeneratedArgs) + 1
		}
		assert.LessOrEqual(t, parametres, tailleMaxParametres)
		total += len(g)
	}
	assert.Equal(t, len(segments), total, "aucun segment perdu")
}

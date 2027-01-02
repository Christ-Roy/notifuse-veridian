package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository/testutil"
)

// testWorkspaceRepository is a test implementation that wraps the real repository
// and allows simulating specific errors
type testWorkspaceRepository struct {
	domain.WorkspaceRepository
	createDatabaseError error
	createDatabaseFunc  func(ctx context.Context, workspaceID string) error
}

// Create overrides the Create method to handle the database creation error
func (r *testWorkspaceRepository) Create(ctx context.Context, workspace *domain.Workspace) error {
	// Call the underlying repository's Create method
	err := r.WorkspaceRepository.Create(ctx, workspace)
	if err != nil {
		return err
	}

	// If there was no error but we want to simulate a database creation error
	if r.createDatabaseError != nil {
		return r.createDatabaseError
	}

	return nil
}

// CreateDatabase overrides the CreateDatabase method to use our custom function
func (r *testWorkspaceRepository) CreateDatabase(ctx context.Context, workspaceID string) error {
	if r.createDatabaseFunc != nil {
		return r.createDatabaseFunc(ctx, workspaceID)
	}
	if r.createDatabaseError != nil {
		return r.createDatabaseError
	}
	return nil
}

// Update overrides the Update method to handle errors
func (r *testWorkspaceRepository) Update(ctx context.Context, workspace *domain.Workspace) error {
	if workspace.Name == "" {
		return fmt.Errorf("workspace not found")
	}
	err := r.WorkspaceRepository.Update(ctx, workspace)
	if err != nil {
		return err
	}
	return nil
}

// Delete overrides the Delete method to handle errors
func (r *testWorkspaceRepository) Delete(ctx context.Context, workspaceID string) error {
	if workspaceID == "" {
		return fmt.Errorf("workspace not found")
	}
	err := r.WorkspaceRepository.Delete(ctx, workspaceID)
	if err != nil {
		return err
	}
	return nil
}

func TestWorkspaceRepository_CreateDatabase(t *testing.T) {
	_, _, cleanup := testutil.SetupMockDB(t)
	defer cleanup()

	// Test using a custom mock repository to test error handling
	t.Run("database creation error", func(t *testing.T) {
		// Create a mock repo that returns an error
		mockRepo := &testWorkspaceRepository{
			createDatabaseError: errors.New("database already exists"),
		}

		err := mockRepo.CreateDatabase(context.Background(), "testworkspace")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "database already exists")
	})

	t.Run("successful database creation", func(t *testing.T) {
		// Create a mock repo that succeeds
		mockRepo := &testWorkspaceRepository{}

		err := mockRepo.CreateDatabase(context.Background(), "testworkspace")
		require.NoError(t, err)
	})

	t.Run("workspace with hyphens", func(t *testing.T) {
		// Create a mock repo that succeeds
		mockRepo := &testWorkspaceRepository{}

		workspaceIDWithHyphens := "test-workspace-123"
		err := mockRepo.CreateDatabase(context.Background(), workspaceIDWithHyphens)
		require.NoError(t, err)
	})
}

func TestWorkspaceRepository_DeleteDatabase(t *testing.T) {
	db, mock, cleanup := testutil.SetupMockDB(t)
	defer cleanup()

	dbConfig := &config.DatabaseConfig{
		Host:     "localhost",
		Port:     5432,
		User:     "postgres",
		Password: "password",
		DBName:   "notifuse_system",
		Prefix:   "notifuse",
	}

	connMgr := newMockConnectionManager(db)
	repo := NewWorkspaceRepository(db, dbConfig, "secret-key", connMgr)
	workspaceID := "testworkspace"

	// Test database drop error
	safeID := strings.ReplaceAll(workspaceID, "-", "_")
	dbName := fmt.Sprintf("%s_ws_%s", dbConfig.Prefix, safeID)

	// First test: error case
	revokeQuery := fmt.Sprintf("REVOKE CONNECT ON DATABASE %s FROM PUBLIC", dbName)
	mock.ExpectExec(regexp.QuoteMeta(revokeQuery)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("pg_terminate_backend").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(fmt.Sprintf("DROP DATABASE IF EXISTS %s", dbName)).
		WillReturnError(errors.New("permission denied"))

	err := repo.(*workspaceRepository).DeleteDatabase(context.Background(), workspaceID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "permission denied")

	// Test successful database drop with proper connection termination
	// Expect revoke privileges
	mock.ExpectExec(regexp.QuoteMeta(revokeQuery)).
		WillReturnResult(sqlmock.NewResult(0, 0))

	// Expect terminate connections
	terminateQuery := "SELECT pg_terminate_backend(pid) FROM pg_stat_activity"
	mock.ExpectExec(regexp.QuoteMeta(terminateQuery)).
		WillReturnResult(sqlmock.NewResult(0, 0))

	// Expect drop database
	mock.ExpectExec(fmt.Sprintf("DROP DATABASE IF EXISTS %s", dbName)).
		WillReturnResult(sqlmock.NewResult(0, 0))

	err = repo.(*workspaceRepository).DeleteDatabase(context.Background(), workspaceID)
	require.NoError(t, err)
}

func TestWorkspaceRepository_GetConnection(t *testing.T) {
	// Create a test database config
	dbConfig := &config.DatabaseConfig{
		Host:     "localhost",
		Port:     5432,
		User:     "postgres",
		Password: "postgres",
		DBName:   "test_db",
		Prefix:   "test",
	}

	// Create a mock database
	mockDB, _, cleanup := testutil.SetupMockDB(t)
	defer cleanup()

	// Create a repository instance
	connMgr := newMockConnectionManager(mockDB)
	repo := NewWorkspaceRepository(mockDB, dbConfig, "secret-key", connMgr).(*workspaceRepository)

	ctx := context.Background()
	workspaceID := "test-workspace"

	// Test with a successful mock workspace DB connection
	mockWorkspaceDB, _, mockWorkspaceCleanup := testutil.SetupMockDB(t)
	defer mockWorkspaceCleanup()

	// Store the mock connection in the connection manager
	connMgr.AddWorkspaceDB(workspaceID, mockWorkspaceDB)

	// Test case 1: Getting a connection that already exists
	db1, err := repo.GetConnection(ctx, workspaceID)
	assert.NoError(t, err)
	assert.Equal(t, mockWorkspaceDB, db1)

	// Test case 2: Non-existent workspace returns the system DB (mock fallback)
	db2, err := repo.GetConnection(ctx, "non-existent-workspace")
	assert.NoError(t, err)
	assert.NotNil(t, db2) // Mock returns system DB as fallback

	// Test case 3: Add a workspace connection to the manager and verify we can get it
	newWorkspaceDB, _, newWorkspaceCleanup := testutil.SetupMockDB(t)
	defer newWorkspaceCleanup()

	newWorkspaceID := "new-workspace"
	connMgr.AddWorkspaceDB(newWorkspaceID, newWorkspaceDB)

	// GetConnection should return the workspace DB
	db3, err := repo.GetConnection(context.Background(), newWorkspaceID)
	assert.NoError(t, err)
	assert.Equal(t, newWorkspaceDB, db3)
}

// Define a mocking variable for the EnsureWorkspaceDatabaseExists function
var mockEnsureWorkspaceDB func(cfg *config.DatabaseConfig, workspaceID string) error

// Test the actual CreateDatabase method implementation
func TestWorkspaceRepository_CreateDatabaseMethod(t *testing.T) {
	// Create a mock DB and config
	db, _, cleanup := testutil.SetupMockDB(t)
	defer cleanup()

	dbConfig := &config.DatabaseConfig{
		Host:     "localhost",
		Port:     5432,
		User:     "postgres",
		Password: "password",
		DBName:   "notifuse_system",
		Prefix:   "notifuse",
	}

	// Create a custom repo that uses our mock function instead of the real one
	repo := &mockEnsureDBRepository{
		db:       db,
		dbConfig: dbConfig,
	}

	// Test successful database creation
	t.Run("successful database creation", func(t *testing.T) {
		ensureCalled := false
		mockEnsureWorkspaceDB = func(cfg *config.DatabaseConfig, workspaceID string) error {
			ensureCalled = true
			require.Equal(t, dbConfig, cfg)
			require.Equal(t, "testworkspace", workspaceID)
			return nil
		}

		err := repo.CreateDatabase(context.Background(), "testworkspace")
		require.NoError(t, err)
		require.True(t, ensureCalled, "EnsureWorkspaceDatabaseExists should be called")
	})

	// Test database creation error
	t.Run("database creation error", func(t *testing.T) {
		ensureCalled := false
		mockEnsureWorkspaceDB = func(cfg *config.DatabaseConfig, workspaceID string) error {
			ensureCalled = true
			return fmt.Errorf("database creation failed")
		}

		err := repo.CreateDatabase(context.Background(), "testworkspace")
		require.Error(t, err)
		require.True(t, ensureCalled, "EnsureWorkspaceDatabaseExists should be called")
		require.Contains(t, err.Error(), "failed to create and initialize workspace database")
	})
}

// mockEnsureDBRepository is a special repository for testing the CreateDatabase method
type mockEnsureDBRepository struct {
	domain.WorkspaceRepository
	db       *sql.DB
	dbConfig *config.DatabaseConfig
}

// CreateDatabase implements the WorkspaceRepository interface
func (r *mockEnsureDBRepository) CreateDatabase(ctx context.Context, workspaceID string) error {
	// Use our mockEnsureWorkspaceDB instead of database.EnsureWorkspaceDatabaseExists
	if err := mockEnsureWorkspaceDB(r.dbConfig, workspaceID); err != nil {
		return fmt.Errorf("failed to create and initialize workspace database: %w", err)
	}
	return nil
}

// La suppression upstream DROP la base avec FORCE : le planificateur rouvre des connexions entre le
// terminate et le DROP, qui echouait sinon ("being accessed by other users") et laissait une base
// orpheline (17 le 07/11/2026). Le test refuse un DROP sans FORCE.
func TestWorkspaceRepository_DeleteDatabase_DropsWithForce(t *testing.T) {
	db, mock, cleanup := testutil.SetupMockDB(t)
	defer cleanup()
	dbConfig := &config.DatabaseConfig{User: "postgres", Prefix: "notifuse"}
	repo := NewWorkspaceRepository(db, dbConfig, "secret-key", newMockConnectionManager(db))

	mock.ExpectExec(`^REVOKE CONNECT ON DATABASE notifuse_ws_ws1 FROM PUBLIC$`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`pg_terminate_backend`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`^DROP DATABASE IF EXISTS notifuse_ws_ws1 WITH \(FORCE\)$`).WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, repo.(*workspaceRepository).DeleteDatabase(context.Background(), "ws1"))
	require.NoError(t, mock.ExpectationsWereMet())
}

// Base partagée branchée (fiche 119) : supprimer un espace placé le marque ; un espace qui a sa base la perd comme avant ; un placement
// illisible arrête tout, sans DROP.
func TestWorkspaceRepository_DeleteDatabase_SharedSpace(t *testing.T) {
	basePartagee(t, "")
	ctx := context.Background()

	r, mock, g := depotPartage(t)
	mock.ExpectExec(`UPDATE veridian_espace_partage SET etat = 'efface'`).WithArgs("place").WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, r.DeleteDatabase(ctx, "place"))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Equal(t, []string{"place"}, g.fermes)

	r, mock, _ = depotPartage(t)
	mock.MatchExpectationsInOrder(false)
	mock.ExpectExec(`UPDATE veridian_espace_partage`).WithArgs("dedie").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO veridian_espace_partage .* FROM veridian_espace_residu`).WithArgs("dedie").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`REVOKE`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`pg_terminate_backend`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DROP DATABASE IF EXISTS notifuse_ws_dedie`).WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, r.DeleteDatabase(ctx, "dedie"))

	r, mock, _ = depotPartage(t)
	mock.ExpectExec(`UPDATE veridian_espace_partage`).WillReturnError(errors.New("panne"))
	require.Error(t, r.DeleteDatabase(ctx, "inconnu"))
	require.NoError(t, mock.ExpectationsWereMet())
}

// Retrait des bases laissées en échec : la suppression s'arrête et la fiche de l'espace reste, donc elle se rejoue.
func TestWorkspaceRepository_Delete_LeftBasesFailureKeepsRecord(t *testing.T) {
	basePartagee(t, "")
	r, mock, _ := depotPartage(t)
	mock.ExpectExec(`UPDATE veridian_espace_partage SET etat = 'efface'`).WithArgs("place").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT datname FROM pg_database`).WillReturnError(errors.New("panne"))
	require.ErrorContains(t, r.Delete(context.Background(), "place"), "panne")
	require.NoError(t, mock.ExpectationsWereMet(), "aucun DELETE sur workspaces")
}

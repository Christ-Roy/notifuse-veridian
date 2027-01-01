package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
)

// AutomationRepository implements domain.AutomationRepository
type AutomationRepository struct {
	workspaceRepo    domain.WorkspaceRepository
	db               *sql.DB // Used for testing with sqlmock
	triggerGenerator *service.AutomationTriggerGenerator

	// Veridian fork — durcissement 2026-10-04 (audit sécurité, "budget de
	// connexions"). GetScheduledContactAutomationsGlobal ouvrait une
	// connexion par tenant à CHAQUE tick, dans le MÊME budget partagé
	// maxConnections que les requêtes API (pkg/database/connection_manager.go) :
	// un parc de tenants nombreux pouvait épuiser ce budget à lui seul et
	// évincer des pools actifs servant des requêtes API légitimes (LRU
	// eviction côté ConnectionManager). maxWorkspacesPerGlobalTick borne
	// combien de workspaces DIFFÉRENTS un seul appel touche (donc combien de
	// NOUVELLES connexions il peut faire naître d'un coup) ; 0 = pas de
	// limite (comportement upstream inchangé, non-régression par défaut).
	// globalScheduleCursor fait tourner un ROUND-ROBIN entre les appels
	// successifs (un par tick du scheduler) : tous les workspaces finissent
	// couverts au fil du temps, jamais tous d'un coup.
	globalScheduleMu           sync.Mutex
	globalScheduleCursor       int
	maxWorkspacesPerGlobalTick int
}

// NewAutomationRepository creates a new AutomationRepository using workspace repository.
// maxWorkspacesPerGlobalTick bounds GetScheduledContactAutomationsGlobal's
// connection footprint per call (0 = unlimited, upstream behavior) — see the
// struct doc comment above. Use DefaultMaxWorkspacesPerGlobalTick to derive
// a sane value from the shared connection budget config.
func NewAutomationRepository(workspaceRepo domain.WorkspaceRepository, triggerGenerator *service.AutomationTriggerGenerator, maxWorkspacesPerGlobalTick int) domain.AutomationRepository {
	return &AutomationRepository{
		workspaceRepo:              workspaceRepo,
		triggerGenerator:           triggerGenerator,
		maxWorkspacesPerGlobalTick: maxWorkspacesPerGlobalTick,
	}
}

// DefaultMaxWorkspacesPerGlobalTick derives a conservative per-tick cap for
// the automation scheduler's global pass from the SAME connection budget
// config the ConnectionManager enforces (pkg/database/connection_manager.go):
// roughly how many DISTINCT workspace pools can coexist
// (maxConnections / maxConnectionsPerDB), with the background scheduler
// reserved at most a QUARTER of that pool-count budget — the rest stays
// free for interactive/API traffic. Returns 0 (no limit) when the inputs
// can't yield a sane budget, matching the previous unbounded behavior
// rather than guessing.
func DefaultMaxWorkspacesPerGlobalTick(maxConnections, maxConnectionsPerDB int) int {
	if maxConnectionsPerDB <= 0 {
		return 0
	}
	totalPoolSlots := maxConnections / maxConnectionsPerDB
	if totalPoolSlots <= 0 {
		return 1
	}
	reserved := totalPoolSlots / 4
	if reserved < 1 {
		reserved = 1
	}
	return reserved
}

// SetMaxWorkspacesPerGlobalTick overrides the per-tick cap after construction
// (tests, or a runtime config reload). 0 disables the limit.
func (r *AutomationRepository) SetMaxWorkspacesPerGlobalTick(n int) {
	r.globalScheduleMu.Lock()
	defer r.globalScheduleMu.Unlock()
	r.maxWorkspacesPerGlobalTick = n
}

// NewAutomationRepositoryWithDB creates a new AutomationRepository with a direct DB connection (for testing)
func NewAutomationRepositoryWithDB(db *sql.DB, triggerGenerator *service.AutomationTriggerGenerator) domain.AutomationRepository {
	return &AutomationRepository{
		db:               db,
		triggerGenerator: triggerGenerator,
	}
}

// getDB returns the database connection for a workspace
func (r *AutomationRepository) getDB(ctx context.Context, workspaceID string) (*sql.DB, error) {
	if r.db != nil {
		return r.db, nil
	}
	return r.workspaceRepo.GetConnection(ctx, workspaceID)
}

// psql is a Squirrel StatementBuilder configured for PostgreSQL
var automationPsql = sq.StatementBuilder.PlaceholderFormat(sq.Dollar)

// WithTransaction executes a function within a transaction
// Note: For workspace-scoped operations, use workspaceRepo.GetConnection() first
func (r *AutomationRepository) WithTransaction(ctx context.Context, fn func(*sql.Tx) error) error {
	// This is a placeholder - actual transactions should be managed per-workspace
	return fmt.Errorf("use workspace-specific transactions via GetConnection")
}

// Automation CRUD operations

// Create adds a new automation
func (r *AutomationRepository) Create(ctx context.Context, workspaceID string, automation *domain.Automation) error {
	return r.CreateTx(ctx, nil, workspaceID, automation)
}

// CreateTx adds a new automation within a transaction
func (r *AutomationRepository) CreateTx(ctx context.Context, tx *sql.Tx, workspaceID string, automation *domain.Automation) error {
	triggerJSON, err := json.Marshal(automation.Trigger)
	if err != nil {
		return fmt.Errorf("failed to marshal trigger config: %w", err)
	}

	nodesJSON, err := json.Marshal(automation.Nodes)
	if err != nil {
		return fmt.Errorf("failed to marshal nodes: %w", err)
	}

	// Initialize Stats if nil to prevent JSONB null (scalar) being stored
	// JSONB null causes "cannot set path in scalar" error when automation_enroll_contact
	// tries to use jsonb_set on the stats field
	if automation.Stats == nil {
		automation.Stats = &domain.AutomationStats{}
	}

	statsJSON, err := json.Marshal(automation.Stats)
	if err != nil {
		return fmt.Errorf("failed to marshal stats: %w", err)
	}

	now := time.Now().UTC()
	automation.CreatedAt = now
	automation.UpdatedAt = now

	query, args, err := automationPsql.
		Insert("automations").
		Columns(
			"id", "workspace_id", "name", "status", "list_id", "trigger_config",
			"trigger_sql", "root_node_id", "nodes", "stats", "created_at", "updated_at",
		).
		Values(
			automation.ID, workspaceID, automation.Name, automation.Status,
			automation.ListID, triggerJSON, automation.TriggerSQL,
			automation.RootNodeID, nodesJSON, statsJSON, automation.CreatedAt, automation.UpdatedAt,
		).
		ToSql()
	if err != nil {
		return fmt.Errorf("failed to build query: %w", err)
	}

	var execer interface {
		ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	}
	if tx != nil {
		execer = tx
	} else {
		db, err := r.getDB(ctx, workspaceID)
		if err != nil {
			return fmt.Errorf("failed to get database connection: %w", err)
		}
		execer = db
	}

	_, err = execer.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to create automation: %w", err)
	}

	return nil
}

// GetByID retrieves an automation by ID
func (r *AutomationRepository) GetByID(ctx context.Context, workspaceID, id string) (*domain.Automation, error) {
	return r.GetByIDTx(ctx, nil, workspaceID, id)
}

// GetByIDTx retrieves an automation by ID within a transaction
// Soft-deleted automations are excluded by default
func (r *AutomationRepository) GetByIDTx(ctx context.Context, tx *sql.Tx, workspaceID, id string) (*domain.Automation, error) {
	query, args, err := automationPsql.
		Select(
			"id", "workspace_id", "name", "status", "list_id", "trigger_config",
			"trigger_sql", "root_node_id", "nodes", "stats", "created_at", "updated_at", "deleted_at",
		).
		From("automations").
		Where(sq.Eq{"id": id, "workspace_id": workspaceID, "deleted_at": nil}).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("failed to build query: %w", err)
	}

	var queryer interface {
		QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row
	}
	if tx != nil {
		queryer = tx
	} else {
		db, err := r.getDB(ctx, workspaceID)
		if err != nil {
			return nil, fmt.Errorf("failed to get database connection: %w", err)
		}
		queryer = db
	}

	var automation domain.Automation
	var triggerJSON, nodesJSON, statsJSON []byte
	var deletedAt sql.NullTime

	err = queryer.QueryRowContext(ctx, query, args...).Scan(
		&automation.ID, &automation.WorkspaceID, &automation.Name, &automation.Status,
		&automation.ListID, &triggerJSON, &automation.TriggerSQL, &automation.RootNodeID,
		&nodesJSON, &statsJSON, &automation.CreatedAt, &automation.UpdatedAt, &deletedAt,
	)
	if err == sql.ErrNoRows {
		return nil, &domain.ErrAutomationNotFound{ID: id}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get automation: %w", err)
	}

	if err := json.Unmarshal(triggerJSON, &automation.Trigger); err != nil {
		return nil, fmt.Errorf("failed to unmarshal trigger config: %w", err)
	}
	if len(nodesJSON) > 0 {
		if err := json.Unmarshal(nodesJSON, &automation.Nodes); err != nil {
			return nil, fmt.Errorf("failed to unmarshal nodes: %w", err)
		}
	}
	if len(statsJSON) > 0 {
		if err := json.Unmarshal(statsJSON, &automation.Stats); err != nil {
			return nil, fmt.Errorf("failed to unmarshal stats: %w", err)
		}
	}

	if deletedAt.Valid {
		automation.DeletedAt = &deletedAt.Time
	}

	return &automation, nil
}

// List retrieves automations with filtering
// Soft-deleted automations are excluded unless filter.IncludeDeleted is true
func (r *AutomationRepository) List(ctx context.Context, workspaceID string, filter domain.AutomationFilter) ([]*domain.Automation, int, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get database connection: %w", err)
	}

	// Build base where clause
	whereClause := sq.Eq{"workspace_id": workspaceID}

	if len(filter.Status) > 0 {
		statuses := make([]string, len(filter.Status))
		for i, s := range filter.Status {
			statuses[i] = string(s)
		}
		whereClause["status"] = statuses
	}
	if filter.ListID != "" {
		whereClause["list_id"] = filter.ListID
	}

	// Exclude soft-deleted automations unless IncludeDeleted is set
	if !filter.IncludeDeleted {
		whereClause["deleted_at"] = nil
	}

	// Count query
	countQuery, countArgs, err := automationPsql.
		Select("COUNT(*)").
		From("automations").
		Where(whereClause).
		ToSql()
	if err != nil {
		return nil, 0, fmt.Errorf("failed to build count query: %w", err)
	}

	var count int
	if err := db.QueryRowContext(ctx, countQuery, countArgs...).Scan(&count); err != nil {
		return nil, 0, fmt.Errorf("failed to count automations: %w", err)
	}

	// Data query
	dataQuery := automationPsql.
		Select(
			"id", "workspace_id", "name", "status", "list_id", "trigger_config",
			"trigger_sql", "root_node_id", "nodes", "stats", "created_at", "updated_at", "deleted_at",
		).
		From("automations").
		Where(whereClause).
		OrderBy("created_at DESC")

	if filter.Limit > 0 {
		dataQuery = dataQuery.Limit(uint64(filter.Limit))
	}
	if filter.Offset > 0 {
		dataQuery = dataQuery.Offset(uint64(filter.Offset))
	}

	query, args, err := dataQuery.ToSql()
	if err != nil {
		return nil, 0, fmt.Errorf("failed to build query: %w", err)
	}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list automations: %w", err)
	}
	defer rows.Close()

	var automations []*domain.Automation
	for rows.Next() {
		var automation domain.Automation
		var triggerJSON, nodesJSON, statsJSON []byte
		var deletedAt sql.NullTime

		err := rows.Scan(
			&automation.ID, &automation.WorkspaceID, &automation.Name, &automation.Status,
			&automation.ListID, &triggerJSON, &automation.TriggerSQL, &automation.RootNodeID,
			&nodesJSON, &statsJSON, &automation.CreatedAt, &automation.UpdatedAt, &deletedAt,
		)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to scan automation row: %w", err)
		}

		if err := json.Unmarshal(triggerJSON, &automation.Trigger); err != nil {
			return nil, 0, fmt.Errorf("failed to unmarshal trigger config: %w", err)
		}
		if len(nodesJSON) > 0 {
			if err := json.Unmarshal(nodesJSON, &automation.Nodes); err != nil {
				return nil, 0, fmt.Errorf("failed to unmarshal nodes: %w", err)
			}
		}
		if len(statsJSON) > 0 {
			if err := json.Unmarshal(statsJSON, &automation.Stats); err != nil {
				return nil, 0, fmt.Errorf("failed to unmarshal stats: %w", err)
			}
		}

		if deletedAt.Valid {
			automation.DeletedAt = &deletedAt.Time
		}

		automations = append(automations, &automation)
	}

	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("error iterating automation rows: %w", err)
	}

	return automations, count, nil
}

// Update updates an automation
func (r *AutomationRepository) Update(ctx context.Context, workspaceID string, automation *domain.Automation) error {
	return r.UpdateTx(ctx, nil, workspaceID, automation)
}

// UpdateTx updates an automation within a transaction
func (r *AutomationRepository) UpdateTx(ctx context.Context, tx *sql.Tx, workspaceID string, automation *domain.Automation) error {
	triggerJSON, err := json.Marshal(automation.Trigger)
	if err != nil {
		return fmt.Errorf("failed to marshal trigger config: %w", err)
	}

	nodesJSON, err := json.Marshal(automation.Nodes)
	if err != nil {
		return fmt.Errorf("failed to marshal nodes: %w", err)
	}

	// NOTE: Stats are NOT updated here - they should only be modified via atomic methods
	// like IncrementAutomationStat or UpdateAutomationStats to prevent accidental resets

	automation.UpdatedAt = time.Now().UTC()

	query, args, err := automationPsql.
		Update("automations").
		Set("name", automation.Name).
		Set("status", automation.Status).
		Set("list_id", automation.ListID).
		Set("trigger_config", triggerJSON).
		Set("trigger_sql", automation.TriggerSQL).
		Set("root_node_id", automation.RootNodeID).
		Set("nodes", nodesJSON).
		Set("updated_at", automation.UpdatedAt).
		Where(sq.Eq{"id": automation.ID, "workspace_id": workspaceID}).
		ToSql()
	if err != nil {
		return fmt.Errorf("failed to build query: %w", err)
	}

	var execer interface {
		ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	}
	if tx != nil {
		execer = tx
	} else {
		db, err := r.getDB(ctx, workspaceID)
		if err != nil {
			return fmt.Errorf("failed to get database connection: %w", err)
		}
		execer = db
	}

	result, err := execer.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to update automation: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return fmt.Errorf("automation not found: %s", automation.ID)
	}

	return nil
}

// Delete soft-deletes an automation by setting deleted_at timestamp
// It also drops the trigger if automation is live and exits all active contacts
func (r *AutomationRepository) Delete(ctx context.Context, workspaceID, id string) error {
	return r.DeleteTx(ctx, nil, workspaceID, id)
}

// DeleteTx soft-deletes an automation within a transaction
// It also drops the trigger if automation is live and exits all active contacts
func (r *AutomationRepository) DeleteTx(ctx context.Context, tx *sql.Tx, workspaceID, id string) error {
	var execer interface {
		ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	}
	if tx != nil {
		execer = tx
	} else {
		db, err := r.getDB(ctx, workspaceID)
		if err != nil {
			return fmt.Errorf("failed to get database connection: %w", err)
		}
		execer = db
	}

	now := time.Now().UTC()

	// 1. Drop the automation trigger. DROP IF EXISTS already handles absence;
	// any remaining error must abort the lifecycle transaction.
	if tx != nil {
		if err := r.DropAutomationTriggerTx(ctx, tx, workspaceID, id); err != nil {
			return fmt.Errorf("failed to drop automation trigger: %w", err)
		}
	} else {
		if err := r.DropAutomationTrigger(ctx, workspaceID, id); err != nil {
			return fmt.Errorf("failed to drop automation trigger: %w", err)
		}
	}

	// 2. Mark all active contact_automations as exited with reason
	exitQuery := `
		UPDATE contact_automations
		SET status = 'exited', scheduled_at = NULL, exit_reason = 'automation_deleted'
		WHERE automation_id = $1 AND status = 'active'
	`
	_, err := execer.ExecContext(ctx, exitQuery, id)
	if err != nil {
		return fmt.Errorf("failed to exit active contacts: %w", err)
	}

	// 3. Soft delete: set deleted_at instead of actually deleting
	query, args, err := automationPsql.
		Update("automations").
		Set("deleted_at", now).
		Set("updated_at", now).
		Where(sq.Eq{"id": id, "workspace_id": workspaceID, "deleted_at": nil}).
		ToSql()
	if err != nil {
		return fmt.Errorf("failed to build query: %w", err)
	}

	result, err := execer.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to soft-delete automation: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return fmt.Errorf("automation not found or already deleted: %s", id)
	}

	return nil
}

// Trigger management

// CreateAutomationTrigger creates a database trigger for an automation
func (r *AutomationRepository) CreateAutomationTrigger(ctx context.Context, workspaceID string, automation *domain.Automation) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}
	if done, err := r.veridianPoserPartage(ctx, db, workspaceID, automation); done { // === Veridian patch (fiche 119) ===
		return err
	}
	return r.createAutomationTrigger(ctx, db, automation)
}

// CreateAutomationTriggerTx creates the trigger in the caller transaction so
// lifecycle state and queued messages cannot diverge on partial failure.
func (r *AutomationRepository) CreateAutomationTriggerTx(ctx context.Context, tx *sql.Tx, workspaceID string, automation *domain.Automation) error {
	if tx == nil {
		return fmt.Errorf("transaction is required")
	}
	if done, err := r.veridianPoserPartage(ctx, tx, workspaceID, automation); done { // === Veridian patch (fiche 119) ===
		return err
	}
	return r.createAutomationTrigger(ctx, tx, automation)
}

func (r *AutomationRepository) createAutomationTrigger(ctx context.Context, execer interface {
	ExecContext(context.Context, string, ...interface{}) (sql.Result, error)
}, automation *domain.Automation) error {

	// Use generator to create trigger SQL
	triggerSQL, err := r.triggerGenerator.Generate(automation)
	if err != nil {
		return fmt.Errorf("failed to generate trigger SQL: %w", err)
	}

	// Execute in order: drop existing trigger, drop existing function, create function, create trigger
	statements := []struct {
		sql    string
		errMsg string
	}{
		{triggerSQL.DropTrigger, "failed to drop existing trigger"},
		{triggerSQL.DropFunction, "failed to drop existing function"},
		{triggerSQL.FunctionBody, "failed to create trigger function"},
		{triggerSQL.TriggerDDL, "failed to create trigger"},
	}

	for _, stmt := range statements {
		if _, err := execer.ExecContext(ctx, stmt.sql); err != nil {
			return fmt.Errorf("%s: %w", stmt.errMsg, err)
		}
	}

	return nil
}

// DropAutomationTrigger removes the database trigger for an automation
func (r *AutomationRepository) DropAutomationTrigger(ctx context.Context, workspaceID, automationID string) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}
	if done, err := r.veridianRetirerPartage(ctx, db, workspaceID, automationID); done { // === Veridian patch (fiche 119) ===
		return err
	}
	return r.dropAutomationTrigger(ctx, db, automationID)
}

// DropAutomationTriggerTx drops the trigger in the caller transaction.
func (r *AutomationRepository) DropAutomationTriggerTx(ctx context.Context, tx *sql.Tx, workspaceID, automationID string) error {
	if tx == nil {
		return fmt.Errorf("transaction is required")
	}
	if done, err := r.veridianRetirerPartage(ctx, tx, workspaceID, automationID); done { // === Veridian patch (fiche 119) ===
		return err
	}
	return r.dropAutomationTrigger(ctx, tx, automationID)
}

func (r *AutomationRepository) dropAutomationTrigger(ctx context.Context, execer interface {
	ExecContext(context.Context, string, ...interface{}) (sql.Result, error)
}, automationID string) error {
	if err := domain.VeridianCheckIDs(automationID); err != nil { // === Veridian patch : l'identifiant entre dans du DDL ===
		return err
	}

	// Remove hyphens from UUID for valid PostgreSQL identifier
	safeID := strings.ReplaceAll(automationID, "-", "")
	triggerName := fmt.Sprintf("automation_trigger_%s", safeID)
	functionName := fmt.Sprintf("automation_trigger_%s", safeID)

	// Drop the trigger
	dropTriggerSQL := fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON contact_timeline", triggerName)
	_, err := execer.ExecContext(ctx, dropTriggerSQL)
	if err != nil {
		return fmt.Errorf("failed to drop trigger: %w", err)
	}

	// Drop the function
	dropFunctionSQL := fmt.Sprintf("DROP FUNCTION IF EXISTS %s()", functionName)
	_, err = execer.ExecContext(ctx, dropFunctionSQL)
	if err != nil {
		return fmt.Errorf("failed to drop trigger function: %w", err)
	}

	return nil
}

// Contact automation operations

// GetContactAutomation retrieves a contact automation by ID
func (r *AutomationRepository) GetContactAutomation(ctx context.Context, workspaceID, id string) (*domain.ContactAutomation, error) {
	return r.GetContactAutomationTx(ctx, nil, workspaceID, id)
}

// GetContactAutomationTx retrieves a contact automation by ID within a transaction
func (r *AutomationRepository) GetContactAutomationTx(ctx context.Context, tx *sql.Tx, workspaceID, id string) (*domain.ContactAutomation, error) {
	query, args, err := automationPsql.
		Select(
			"id", "automation_id", "contact_email", "current_node_id", "status",
			"exit_reason", "entered_at", "scheduled_at", "context", "retry_count", "last_error",
			"last_retry_at", "max_retries",
		).
		From("contact_automations").
		Where(sq.Eq{"id": id}).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("failed to build query: %w", err)
	}

	var queryer interface {
		QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row
	}
	if tx != nil {
		queryer = tx
	} else {
		db, err := r.getDB(ctx, workspaceID)
		if err != nil {
			return nil, fmt.Errorf("failed to get database connection: %w", err)
		}
		queryer = db
	}

	var ca domain.ContactAutomation
	var contextJSON []byte

	err = queryer.QueryRowContext(ctx, query, args...).Scan(
		&ca.ID, &ca.AutomationID, &ca.ContactEmail, &ca.CurrentNodeID, &ca.Status,
		&ca.ExitReason, &ca.EnteredAt, &ca.ScheduledAt, &contextJSON, &ca.RetryCount, &ca.LastError,
		&ca.LastRetryAt, &ca.MaxRetries,
	)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("contact automation not found: %s", id)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get contact automation: %w", err)
	}

	if len(contextJSON) > 0 {
		if err := json.Unmarshal(contextJSON, &ca.Context); err != nil {
			return nil, fmt.Errorf("failed to unmarshal context: %w", err)
		}
	}

	return &ca, nil
}

// GetContactAutomationByEmail retrieves a contact automation by automation ID and email
func (r *AutomationRepository) GetContactAutomationByEmail(ctx context.Context, workspaceID, automationID, email string) (*domain.ContactAutomation, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	query, args, err := automationPsql.
		Select(
			"id", "automation_id", "contact_email", "current_node_id", "status",
			"exit_reason", "entered_at", "scheduled_at", "context", "retry_count", "last_error",
			"last_retry_at", "max_retries",
		).
		From("contact_automations").
		Where(sq.Eq{"automation_id": automationID, "contact_email": email}).
		OrderBy("entered_at DESC").
		Limit(1).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("failed to build query: %w", err)
	}

	var ca domain.ContactAutomation
	var contextJSON []byte

	err = db.QueryRowContext(ctx, query, args...).Scan(
		&ca.ID, &ca.AutomationID, &ca.ContactEmail, &ca.CurrentNodeID, &ca.Status,
		&ca.ExitReason, &ca.EnteredAt, &ca.ScheduledAt, &contextJSON, &ca.RetryCount, &ca.LastError,
		&ca.LastRetryAt, &ca.MaxRetries,
	)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("contact automation not found for email: %s", email)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get contact automation by email: %w", err)
	}

	if len(contextJSON) > 0 {
		if err := json.Unmarshal(contextJSON, &ca.Context); err != nil {
			return nil, fmt.Errorf("failed to unmarshal context: %w", err)
		}
	}

	return &ca, nil
}

// EnrollContact enrolls a contact into an automation at its root node by calling
// the canonical SQL function automation_enroll_contact — the exact same path the
// AFTER INSERT trigger on contact_timeline uses (see automation_trigger_generator.go
// and migrations v25). This guarantees that programmatic enrollment goes through the
// identical side effects as event-driven enrollment: contact_automations row at the
// root node (status 'active'), enrolled stat increment, node execution log, and the
// automation.start timeline event. No reimplementation of the executor.
//
// Veridian addition (sprint AI-first API): exposes enrollment over HTTP via
// /api/automations.enroll. The "once" frequency dedup lives inside the SQL function
// (automation_trigger_log), so re-enrolling a contact already triggered for a "once"
// automation is a no-op at the DB level.
func (r *AutomationRepository) EnrollContact(ctx context.Context, workspaceID, automationID, rootNodeID, email string, frequency domain.TriggerFrequency) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	freq := string(frequency)
	if freq == "" {
		freq = "every_time"
	}

	if _, err := db.ExecContext(ctx,
		"SELECT automation_enroll_contact($1, $2, $3, $4)",
		automationID, email, rootNodeID, freq,
	); err != nil {
		return fmt.Errorf("failed to enroll contact %s into automation %s: %w", email, automationID, err)
	}

	return nil
}

// ListContactAutomations retrieves contact automations with filtering
func (r *AutomationRepository) ListContactAutomations(ctx context.Context, workspaceID string, filter domain.ContactAutomationFilter) ([]*domain.ContactAutomation, int, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get database connection: %w", err)
	}

	// Build where clause
	whereClause := sq.And{}

	if filter.AutomationID != "" {
		whereClause = append(whereClause, sq.Eq{"automation_id": filter.AutomationID})
	}
	if filter.ContactEmail != "" {
		whereClause = append(whereClause, sq.Eq{"contact_email": filter.ContactEmail})
	}
	if len(filter.Status) > 0 {
		statuses := make([]string, len(filter.Status))
		for i, s := range filter.Status {
			statuses[i] = string(s)
		}
		whereClause = append(whereClause, sq.Eq{"status": statuses})
	}
	if filter.ScheduledBy != nil {
		whereClause = append(whereClause, sq.LtOrEq{"scheduled_at": *filter.ScheduledBy})
	}

	// Count query
	countQuery, countArgs, err := automationPsql.
		Select("COUNT(*)").
		From("contact_automations").
		Where(whereClause).
		ToSql()
	if err != nil {
		return nil, 0, fmt.Errorf("failed to build count query: %w", err)
	}

	var count int
	if err := db.QueryRowContext(ctx, countQuery, countArgs...).Scan(&count); err != nil {
		return nil, 0, fmt.Errorf("failed to count contact automations: %w", err)
	}

	// Data query
	dataQuery := automationPsql.
		Select(
			"id", "automation_id", "contact_email", "current_node_id", "status",
			"exit_reason", "entered_at", "scheduled_at", "context", "retry_count", "last_error",
			"last_retry_at", "max_retries",
		).
		From("contact_automations").
		Where(whereClause).
		OrderBy("entered_at DESC")

	if filter.Limit > 0 {
		dataQuery = dataQuery.Limit(uint64(filter.Limit))
	}
	if filter.Offset > 0 {
		dataQuery = dataQuery.Offset(uint64(filter.Offset))
	}

	query, args, err := dataQuery.ToSql()
	if err != nil {
		return nil, 0, fmt.Errorf("failed to build query: %w", err)
	}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list contact automations: %w", err)
	}
	defer rows.Close()

	var cas []*domain.ContactAutomation
	for rows.Next() {
		var ca domain.ContactAutomation
		var contextJSON []byte

		err := rows.Scan(
			&ca.ID, &ca.AutomationID, &ca.ContactEmail, &ca.CurrentNodeID, &ca.Status,
			&ca.ExitReason, &ca.EnteredAt, &ca.ScheduledAt, &contextJSON, &ca.RetryCount, &ca.LastError,
			&ca.LastRetryAt, &ca.MaxRetries,
		)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to scan contact automation row: %w", err)
		}

		if len(contextJSON) > 0 {
			if err := json.Unmarshal(contextJSON, &ca.Context); err != nil {
				return nil, 0, fmt.Errorf("failed to unmarshal context: %w", err)
			}
		}

		cas = append(cas, &ca)
	}

	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("error iterating contact automation rows: %w", err)
	}

	return cas, count, nil
}

// UpdateContactAutomation updates a contact automation
func (r *AutomationRepository) UpdateContactAutomation(ctx context.Context, workspaceID string, ca *domain.ContactAutomation) error {
	return r.UpdateContactAutomationTx(ctx, nil, workspaceID, ca)
}

// UpdateContactAutomationTx updates a contact automation within a transaction
func (r *AutomationRepository) UpdateContactAutomationTx(ctx context.Context, tx *sql.Tx, workspaceID string, ca *domain.ContactAutomation) error {
	contextJSON, err := json.Marshal(ca.Context)
	if err != nil {
		return fmt.Errorf("failed to marshal context: %w", err)
	}

	query, args, err := automationPsql.
		Update("contact_automations").
		Set("current_node_id", ca.CurrentNodeID).
		Set("status", ca.Status).
		Set("exit_reason", ca.ExitReason).
		Set("scheduled_at", ca.ScheduledAt).
		Set("context", contextJSON).
		Set("retry_count", ca.RetryCount).
		Set("last_error", ca.LastError).
		Set("last_retry_at", ca.LastRetryAt).
		Set("max_retries", ca.MaxRetries).
		Where(sq.Eq{"id": ca.ID}).
		ToSql()
	if err != nil {
		return fmt.Errorf("failed to build query: %w", err)
	}

	var execer interface {
		ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	}
	if tx != nil {
		execer = tx
	} else {
		db, err := r.getDB(ctx, workspaceID)
		if err != nil {
			return fmt.Errorf("failed to get database connection: %w", err)
		}
		execer = db
	}

	result, err := execer.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to update contact automation: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return fmt.Errorf("contact automation not found: %s", ca.ID)
	}

	return nil
}

// GetScheduledContactAutomations retrieves contact automations scheduled for processing
// Uses FOR UPDATE SKIP LOCKED to prevent concurrent processing of the same records
// Only returns contacts from LIVE automations (paused automations' contacts stay frozen)
func (r *AutomationRepository) GetScheduledContactAutomations(ctx context.Context, workspaceID string, beforeTime time.Time, limit int) ([]*domain.ContactAutomation, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	// Build query with FOR UPDATE SKIP LOCKED to prevent concurrent processing
	// Join with automations to filter by automation status (only process contacts from live automations)
	// This implements the "pause" behavior: paused automations' contacts stay frozen at their current node
	query := `
		SELECT ca.id, ca.automation_id, ca.contact_email, ca.current_node_id, ca.status,
		       ca.exit_reason, ca.entered_at, ca.scheduled_at, ca.context, ca.retry_count, ca.last_error,
		       ca.last_retry_at, ca.max_retries
		FROM contact_automations ca
		JOIN automations a ON ca.automation_id = a.id
		WHERE ca.status = 'active'
		  AND ca.scheduled_at <= $1
		  AND a.status = 'live'
		  AND a.deleted_at IS NULL
		ORDER BY ca.scheduled_at ASC
		LIMIT $2
		FOR UPDATE OF ca SKIP LOCKED
	`
	args := []interface{}{beforeTime, limit}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to get scheduled contact automations: %w", err)
	}
	defer rows.Close()

	var cas []*domain.ContactAutomation
	for rows.Next() {
		var ca domain.ContactAutomation
		var contextJSON []byte

		err := rows.Scan(
			&ca.ID, &ca.AutomationID, &ca.ContactEmail, &ca.CurrentNodeID, &ca.Status,
			&ca.ExitReason, &ca.EnteredAt, &ca.ScheduledAt, &contextJSON, &ca.RetryCount, &ca.LastError,
			&ca.LastRetryAt, &ca.MaxRetries,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan contact automation row: %w", err)
		}

		if len(contextJSON) > 0 {
			if err := json.Unmarshal(contextJSON, &ca.Context); err != nil {
				return nil, fmt.Errorf("failed to unmarshal context: %w", err)
			}
		}

		cas = append(cas, &ca)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating contact automation rows: %w", err)
	}

	return cas, nil
}

// GetScheduledContactAutomationsGlobal retrieves contacts from a BOUNDED
// window of workspaces per call, round-robin across SUCCESSIVE calls (one
// per scheduler tick — see Veridian fork comment on
// AutomationRepository.maxWorkspacesPerGlobalTick for why this window
// exists: protecting the shared connection budget). Within a single call,
// the selected workspaces are still served round-robin (equal amounts each)
// exactly as before — only WHICH workspaces get touched in this one call is
// new. When the limit is 0/unset or covers every workspace, behavior is
// identical to the pre-fix code (every workspace, every call).
func (r *AutomationRepository) GetScheduledContactAutomationsGlobal(ctx context.Context, beforeTime time.Time, limit int) ([]*domain.ContactAutomationWithWorkspace, error) {
	if r.workspaceRepo == nil {
		return nil, fmt.Errorf("workspace repository is required for global scheduling")
	}

	// Get all workspaces
	workspaces, err := r.workspaceRepo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspaces: %w", err)
	}

	if len(workspaces) == 0 {
		return nil, nil
	}

	batch := r.selectGlobalScheduleBatch(workspaces)

	// Round-robin: fetch equal amounts from each workspace IN THE BATCH
	perWorkspace := (limit / len(batch)) + 1
	if perWorkspace < 1 {
		perWorkspace = 1
	}

	var allContacts []*domain.ContactAutomationWithWorkspace

	// First pass: get perWorkspace from each
	for _, ws := range batch {
		contacts, err := r.GetScheduledContactAutomations(ctx, ws.ID, beforeTime, perWorkspace)
		if err != nil {
			// Log error but continue with other workspaces
			// In production, we'd want proper logging here
			continue
		}

		for _, ca := range contacts {
			allContacts = append(allContacts, &domain.ContactAutomationWithWorkspace{
				WorkspaceID:       ws.ID,
				ContactAutomation: *ca,
			})
		}

		// Stop if we have enough
		if len(allContacts) >= limit {
			break
		}
	}

	// Trim to limit
	if len(allContacts) > limit {
		allContacts = allContacts[:limit]
	}

	return allContacts, nil
}

// selectGlobalScheduleBatch returns the round-robin window of workspaces
// this call is allowed to touch, and advances the cursor for the NEXT call.
// Thread-safe: the scheduler ticks sequentially in practice, but this
// guards against any concurrent caller too.
func (r *AutomationRepository) selectGlobalScheduleBatch(workspaces []*domain.Workspace) []*domain.Workspace {
	r.globalScheduleMu.Lock()
	windowSize := r.maxWorkspacesPerGlobalTick
	if windowSize <= 0 || windowSize >= len(workspaces) {
		r.globalScheduleMu.Unlock()
		return workspaces
	}
	offset := r.globalScheduleCursor % len(workspaces)
	r.globalScheduleCursor = (r.globalScheduleCursor + windowSize) % len(workspaces)
	r.globalScheduleMu.Unlock()

	return roundRobinWindow(workspaces, offset, windowSize)
}

// roundRobinWindow returns n consecutive items from ws starting at offset,
// wrapping around the slice. Pure helper, no locking — callers serialize
// access to the cursor themselves.
func roundRobinWindow(ws []*domain.Workspace, offset, n int) []*domain.Workspace {
	total := len(ws)
	if n <= 0 || n > total {
		n = total
	}
	out := make([]*domain.Workspace, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, ws[(offset+i)%total])
	}
	return out
}

// Node execution logging

// CreateNodeExecution creates a new node execution entry
func (r *AutomationRepository) CreateNodeExecution(ctx context.Context, workspaceID string, entry *domain.NodeExecution) error {
	return r.CreateNodeExecutionTx(ctx, nil, workspaceID, entry)
}

// CreateNodeExecutionTx creates a new node execution entry within a transaction
func (r *AutomationRepository) CreateNodeExecutionTx(ctx context.Context, tx *sql.Tx, workspaceID string, entry *domain.NodeExecution) error {
	outputJSON, err := json.Marshal(entry.Output)
	if err != nil {
		return fmt.Errorf("failed to marshal output: %w", err)
	}

	query, args, err := automationPsql.
		Insert("automation_node_executions").
		Columns(
			"id", "contact_automation_id", "automation_id", "node_id", "node_type", "action",
			"entered_at", "completed_at", "duration_ms", "output", "error",
		).
		Values(
			entry.ID, entry.ContactAutomationID, entry.AutomationID, entry.NodeID, entry.NodeType, entry.Action,
			entry.EnteredAt, entry.CompletedAt, entry.DurationMs, outputJSON, entry.Error,
		).
		ToSql()
	if err != nil {
		return fmt.Errorf("failed to build query: %w", err)
	}

	var execer interface {
		ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	}
	if tx != nil {
		execer = tx
	} else {
		db, err := r.getDB(ctx, workspaceID)
		if err != nil {
			return fmt.Errorf("failed to get database connection: %w", err)
		}
		execer = db
	}

	_, err = execer.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to create node execution: %w", err)
	}

	return nil
}

// GetNodeExecutions retrieves the node executions for a contact automation
func (r *AutomationRepository) GetNodeExecutions(ctx context.Context, workspaceID, contactAutomationID string) ([]*domain.NodeExecution, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}

	query, args, err := automationPsql.
		Select(
			"id", "contact_automation_id", "node_id", "node_type", "action",
			"entered_at", "completed_at", "duration_ms", "output", "error",
		).
		From("automation_node_executions").
		Where(sq.Eq{"contact_automation_id": contactAutomationID}).
		OrderBy("entered_at ASC").
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("failed to build query: %w", err)
	}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to get node executions: %w", err)
	}
	defer rows.Close()

	var entries []*domain.NodeExecution
	for rows.Next() {
		var entry domain.NodeExecution
		var outputJSON []byte

		err := rows.Scan(
			&entry.ID, &entry.ContactAutomationID, &entry.NodeID, &entry.NodeType, &entry.Action,
			&entry.EnteredAt, &entry.CompletedAt, &entry.DurationMs, &outputJSON, &entry.Error,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan node execution row: %w", err)
		}

		if len(outputJSON) > 0 {
			if err := json.Unmarshal(outputJSON, &entry.Output); err != nil {
				return nil, fmt.Errorf("failed to unmarshal output: %w", err)
			}
		}

		entries = append(entries, &entry)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating node execution rows: %w", err)
	}

	return entries, nil
}

// UpdateNodeExecution updates a node execution entry
func (r *AutomationRepository) UpdateNodeExecution(ctx context.Context, workspaceID string, entry *domain.NodeExecution) error {
	return r.UpdateNodeExecutionTx(ctx, nil, workspaceID, entry)
}

// UpdateNodeExecutionTx updates a node execution entry within a transaction
func (r *AutomationRepository) UpdateNodeExecutionTx(ctx context.Context, tx *sql.Tx, workspaceID string, entry *domain.NodeExecution) error {
	outputJSON, err := json.Marshal(entry.Output)
	if err != nil {
		return fmt.Errorf("failed to marshal output: %w", err)
	}

	query, args, err := automationPsql.
		Update("automation_node_executions").
		Set("action", entry.Action).
		Set("completed_at", entry.CompletedAt).
		Set("duration_ms", entry.DurationMs).
		Set("output", outputJSON).
		Set("error", entry.Error).
		Where(sq.Eq{"id": entry.ID}).
		ToSql()
	if err != nil {
		return fmt.Errorf("failed to build query: %w", err)
	}

	var execer interface {
		ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	}
	if tx != nil {
		execer = tx
	} else {
		db, err := r.getDB(ctx, workspaceID)
		if err != nil {
			return fmt.Errorf("failed to get database connection: %w", err)
		}
		execer = db
	}

	result, err := execer.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to update node execution: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return fmt.Errorf("node execution not found: %s", entry.ID)
	}

	return nil
}

// Stats

// UpdateAutomationStats updates the stats for an automation
func (r *AutomationRepository) UpdateAutomationStats(ctx context.Context, workspaceID, automationID string, stats *domain.AutomationStats) error {
	return r.UpdateAutomationStatsTx(ctx, nil, workspaceID, automationID, stats)
}

// UpdateAutomationStatsTx updates the stats for an automation within a transaction
func (r *AutomationRepository) UpdateAutomationStatsTx(ctx context.Context, tx *sql.Tx, workspaceID, automationID string, stats *domain.AutomationStats) error {
	statsJSON, err := json.Marshal(stats)
	if err != nil {
		return fmt.Errorf("failed to marshal stats: %w", err)
	}

	query, args, err := automationPsql.
		Update("automations").
		Set("stats", statsJSON).
		Set("updated_at", time.Now().UTC()).
		Where(sq.Eq{"id": automationID, "workspace_id": workspaceID}).
		ToSql()
	if err != nil {
		return fmt.Errorf("failed to build query: %w", err)
	}

	var execer interface {
		ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	}
	if tx != nil {
		execer = tx
	} else {
		db, err := r.getDB(ctx, workspaceID)
		if err != nil {
			return fmt.Errorf("failed to get database connection: %w", err)
		}
		execer = db
	}

	result, err := execer.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to update automation stats: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return fmt.Errorf("automation not found: %s", automationID)
	}

	return nil
}

// IncrementAutomationStat increments a single stat counter for an automation
// Valid stat names: enrolled, completed, exited, failed
func (r *AutomationRepository) IncrementAutomationStat(ctx context.Context, workspaceID, automationID, statName string) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	// Validate stat name
	validStats := map[string]bool{
		"enrolled":  true,
		"completed": true,
		"exited":    true,
		"failed":    true,
	}
	if !validStats[statName] {
		return fmt.Errorf("invalid stat name: %s", statName)
	}

	// Use JSONB update to increment the specific stat
	query := fmt.Sprintf(`
		UPDATE automations
		SET stats = COALESCE(stats, '{}'::jsonb) ||
			jsonb_build_object('%s', COALESCE((stats->>'%s')::int, 0) + 1),
			updated_at = $1
		WHERE id = $2 AND workspace_id = $3
	`, statName, statName)

	result, err := db.ExecContext(ctx, query, time.Now().UTC(), automationID, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to increment automation stat: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return fmt.Errorf("automation not found: %s", automationID)
	}

	return nil
}

// DecrementAutomationStat -- mission 2026-10-04 (audit backend). Meme forme
// que IncrementAutomationStat, plancher GREATEST(...,0) cote SQL : un
// decrement ne doit jamais faire passer un compteur sous zero (ex. race entre
// deux resets concurrents du meme contact).
func (r *AutomationRepository) DecrementAutomationStat(ctx context.Context, workspaceID, automationID, statName string) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}

	// Validate stat name
	validStats := map[string]bool{
		"enrolled":  true,
		"completed": true,
		"exited":    true,
		"failed":    true,
	}
	if !validStats[statName] {
		return fmt.Errorf("invalid stat name: %s", statName)
	}

	// Use JSONB update to increment the specific stat
	query := fmt.Sprintf(`
		UPDATE automations
		SET stats = COALESCE(stats, '{}'::jsonb) ||
			jsonb_build_object('%s', GREATEST(COALESCE((stats->>'%s')::int, 0) - 1, 0)),
			updated_at = $1
		WHERE id = $2 AND workspace_id = $3
	`, statName, statName)

	result, err := db.ExecContext(ctx, query, time.Now().UTC(), automationID, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to decrement automation stat: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return fmt.Errorf("automation not found: %s", automationID)
	}

	return nil
}

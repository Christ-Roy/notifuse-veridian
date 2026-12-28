package repository

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Notifuse/notifuse/internal/domain"
)

type veridianInboxSyncRepository struct {
	workspaceRepo domain.WorkspaceRepository
	db            *sql.DB // tests
}

// NewVeridianInboxSyncRepository lit la dernière relève de chaque boîte (table veridian_mail_sync_state, écrite par le module mailbox).
func NewVeridianInboxSyncRepository(workspaceRepo domain.WorkspaceRepository) domain.VeridianInboxSyncReader {
	return &veridianInboxSyncRepository{workspaceRepo: workspaceRepo}
}

func (r *veridianInboxSyncRepository) InboxSyncs(ctx context.Context, workspaceID string) (map[string]domain.VeridianInboxSync, error) {
	db := r.db
	if db == nil {
		var err error
		if db, err = r.workspaceRepo.GetConnection(ctx, workspaceID); err != nil {
			return nil, fmt.Errorf("failed to get workspace connection: %w", err)
		}
	}
	// Une boîte peut avoir plusieurs lignes (dossier changé) : la plus récemment relevée fait foi. « __ » : repères internes.
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT ON (integration_id) integration_id, last_run_at, last_ok_at, last_error
		FROM veridian_mail_sync_state WHERE integration_id NOT LIKE '\_\_%' ORDER BY integration_id, last_run_at DESC NULLS LAST`)
	if err != nil {
		return nil, fmt.Errorf("read inbox sync state: %w", err)
	}
	defer rows.Close()
	out := map[string]domain.VeridianInboxSync{}
	for rows.Next() {
		var id string
		var ran, ok sql.NullTime
		var s domain.VeridianInboxSync
		if err := rows.Scan(&id, &ran, &ok, &s.LastError); err != nil {
			return nil, fmt.Errorf("scan inbox sync state: %w", err)
		}
		if ran.Valid {
			s.LastRunAt = &ran.Time
		}
		if ok.Valid {
			s.LastOKAt = &ok.Time
		}
		out[id] = s
	}
	return out, rows.Err()
}

// NewVeridianInboxSyncRepositoryWithDB : connexion directe (tests).
func NewVeridianInboxSyncRepositoryWithDB(db *sql.DB) domain.VeridianInboxSyncReader {
	return &veridianInboxSyncRepository{db: db}
}

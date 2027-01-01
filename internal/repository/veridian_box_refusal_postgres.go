package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

type veridianBoxRefusalRepository struct {
	workspaceRepo domain.WorkspaceRepository
	db            *sql.DB // tests
}

// NewVeridianBoxRefusalRepository lit la date du premier refus de chaque boîte (table veridian_box_refusal, écrite par boxpassword).
func NewVeridianBoxRefusalRepository(workspaceRepo domain.WorkspaceRepository) domain.VeridianBoxRefusalReader {
	return &veridianBoxRefusalRepository{workspaceRepo: workspaceRepo}
}

// NewVeridianBoxRefusalRepositoryWithDB : connexion directe (tests).
func NewVeridianBoxRefusalRepositoryWithDB(db *sql.DB) domain.VeridianBoxRefusalReader {
	return &veridianBoxRefusalRepository{db: db}
}

func (r *veridianBoxRefusalRepository) BoxRefusedSince(ctx context.Context, workspaceID string) (map[string]time.Time, error) {
	db := r.db
	if db == nil {
		var err error
		if db, err = r.workspaceRepo.GetConnection(ctx, workspaceID); err != nil {
			return nil, fmt.Errorf("failed to get workspace connection: %w", err)
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT integration_id, first_refused_at FROM veridian_box_refusal WHERE first_refused_at IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("read box refusal: %w", err)
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var id string
		var since time.Time
		if err := rows.Scan(&id, &since); err != nil {
			return nil, fmt.Errorf("scan box refusal: %w", err)
		}
		out[id] = since
	}
	return out, rows.Err()
}

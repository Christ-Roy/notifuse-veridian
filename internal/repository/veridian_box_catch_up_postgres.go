package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

type veridianBoxCatchUpRepository struct {
	workspaceRepo domain.WorkspaceRepository
	db            *sql.DB // tests
}

// NewVeridianBoxCatchUpRepository lit et efface l'attente de rattrapage des boîtes (table veridian_box_catch_up, fiche 134).
func NewVeridianBoxCatchUpRepository(workspaceRepo domain.WorkspaceRepository) domain.VeridianBoxCatchUpStore {
	return &veridianBoxCatchUpRepository{workspaceRepo: workspaceRepo}
}

// NewVeridianBoxCatchUpRepositoryWithDB : connexion directe (tests).
func NewVeridianBoxCatchUpRepositoryWithDB(db *sql.DB) domain.VeridianBoxCatchUpStore {
	return &veridianBoxCatchUpRepository{db: db}
}

func (r *veridianBoxCatchUpRepository) conn(ctx context.Context, workspaceID string) (*sql.DB, error) {
	if r.db != nil {
		return r.db, nil
	}
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	return db, nil
}

func (r *veridianBoxCatchUpRepository) BoxesAwaitingCatchUp(ctx context.Context, workspaceID string) (map[string]time.Time, error) {
	db, err := r.conn(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT integration_id, depuis FROM veridian_box_catch_up`)
	if err != nil {
		return nil, fmt.Errorf("read box catch-up: %w", err)
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var id string
		var since time.Time
		if err := rows.Scan(&id, &since); err != nil {
			return nil, fmt.Errorf("scan box catch-up: %w", err)
		}
		out[id] = since
	}
	return out, rows.Err()
}

func (r *veridianBoxCatchUpRepository) ClearCatchUp(ctx context.Context, workspaceID, integrationID string) error {
	db, err := r.conn(ctx, workspaceID)
	if err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM veridian_box_catch_up WHERE integration_id = $1`, integrationID); err != nil {
		return fmt.Errorf("clear box catch-up: %w", err)
	}
	return nil
}

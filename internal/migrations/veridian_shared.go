package migrations

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

// Migrations amont et base partagée (fiche 119) : les espaces qui y vivent n'ont pas de base à eux, leur schéma commun est migré une
// fois, sous un identifiant qu'aucun espace ne peut porter.
const veridianSharedID = "@partagee"

// VeridianOpenShared ouvre la base partagée en propriétaire. Posé par pkg/database (ce paquet ne peut pas l'importer) ; nil : pas de
// base partagée.
var VeridianOpenShared func(cfg *config.DatabaseConfig) (*sql.DB, error)

func veridianOpenShared(cfg *config.DatabaseConfig) (*sql.DB, error) {
	if VeridianOpenShared == nil {
		return nil, fmt.Errorf("base partagée non branchée")
	}
	return VeridianOpenShared(cfg)
}

// veridianWithShared retire de la liste les espaces de la base partagée et y ajoute celle-ci, si elle porte déjà ses tables.
// ATTENTION : une migration amont qui ÉCRIT des lignes n'en voit aucune dans la base partagée (propriétaire sans contexte, FORCE ROW
// LEVEL SECURITY). À l'arrivée d'une telle migration, la rejouer par espace : voir ApplyShared (internal/migrations/veridian).
func veridianWithShared(ctx context.Context, db *sql.DB, list []domain.Workspace) ([]domain.Workspace, error) {
	if VeridianOpenShared == nil {
		return list, nil
	}
	var known bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('veridian_espace_partage') IS NOT NULL`).Scan(&known); err != nil {
		return nil, fmt.Errorf("base partagée : %w", err)
	}
	if !known {
		return list, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT workspace_id FROM veridian_espace_partage`)
	if err != nil {
		return nil, fmt.Errorf("base partagée : %w", err)
	}
	defer func() { _ = rows.Close() }()
	shared := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		shared[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(shared) == 0 {
		return list, nil // base vide : elle naîtra, ou renaîtra, avec le schéma du jour
	}
	out := make([]domain.Workspace, 0, len(list)+1)
	for _, w := range list {
		if !shared[w.ID] {
			out = append(out, w)
		}
	}
	return append(out, domain.Workspace{ID: veridianSharedID}), nil
}

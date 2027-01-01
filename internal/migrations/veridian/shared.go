package veridian

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
)

// donnees : une instruction qui lit ou écrit des lignes. Le propriétaire de la base partagée n'en voit aucune sans contexte
// d'espace (FORCE ROW LEVEL SECURITY) : elle passerait sans rien faire, et sans erreur.
var donnees = regexp.MustCompile(`(?i)^(INSERT|UPDATE|DELETE|MERGE|WITH|SELECT|DO)\b`)

// commentaires en tête d'une instruction.
var enTete = regexp.MustCompile(`^(\s+|--[^\n]*(\n|$)|/\*(?s:.*?)\*/)+`)

func toucheDesLignes(stmt string) bool {
	return donnees.MatchString(enTete.ReplaceAllString(stmt, ""))
}

// ApplyShared joue sur la base partagée les migrations d'espace qui lui manquent (fiche 119) : le schéma une fois, les lignes et
// les fonctions Go une fois par espace, sous son contexte. db est le propriétaire. Renvoie les numéros joués ; l'appelant
// transforme ensuite les tables neuves (sharedschema).
func (r *Registry) ApplyShared(ctx context.Context, db *sql.DB, workspaceIDs []string) ([]int, error) {
	if _, err := db.ExecContext(ctx, trackingTable); err != nil {
		return nil, fmt.Errorf("create veridian_migrations: %w", err)
	}
	var played []int
	for _, s := range r.List() {
		ok, err := applyShared(ctx, db, s, workspaceIDs)
		if err != nil {
			return played, fmt.Errorf("base partagée, V%d %s: %w", s.Number, s.Name, err)
		}
		if ok {
			played = append(played, s.Number)
		}
	}
	return played, nil
}

func applyShared(ctx context.Context, db *sql.DB, s Spec, ids []string) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, advisoryLock); err != nil {
		return false, fmt.Errorf("verrou: %w", err)
	}
	var done bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM veridian_migrations WHERE number = $1)`, s.Number).Scan(&done); err != nil || done {
		return false, err
	}
	espace := func(id string) error {
		_, err := tx.ExecContext(ctx, `SELECT set_config('app.workspace_id', $1, true)`, id)
		return err
	}
	for _, q := range s.Workspace {
		if !toucheDesLignes(q) {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, err
			}
			continue
		}
		for _, id := range ids {
			if err := espace(id); err != nil {
				return false, err
			}
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return false, fmt.Errorf("espace %s: %w", id, err)
			}
		}
		if err := espace(""); err != nil {
			return false, err
		}
	}
	if s.WorkspaceFunc != nil {
		for _, id := range ids {
			if err := espace(id); err != nil {
				return false, err
			}
			if err := s.WorkspaceFunc(ctx, id, tx); err != nil {
				return false, fmt.Errorf("espace %s: %w", id, err)
			}
		}
		if err := espace(""); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO veridian_migrations (number, lot, name) VALUES ($1, $2, $3) ON CONFLICT (number) DO NOTHING`, s.Number, s.Lot, s.Name); err != nil {
		return false, fmt.Errorf("marque d'application: %w", err)
	}
	return true, tx.Commit()
}


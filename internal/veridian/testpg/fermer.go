package testpg

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/lib/pq"
)

// FermerPublic joue, pour un banc de test seulement, ce que scripts/base-partagee/creer.sql joue en administrateur sur la
// base courante : PUBLIC perd ces droits, le propriétaire les garde. La liste des fonctions vient de l'appelant
// (sharedschema.FonctionsFermees) : elle n'est jamais recopiée ici. Le code de production ne ferme jamais ces droits lui-même ;
// c'est l'infra qui joue creer.sql, et l'application vérifie seulement (sharedschema.RoleFerme).
func FermerPublic(ctx context.Context, admin *sql.DB, owner string, fonctions []string) error {
	var base string
	if err := admin.QueryRowContext(ctx, `SELECT current_database()`).Scan(&base); err != nil {
		return err
	}
	var noms []string
	r, err := admin.QueryContext(ctx, `SELECT oid::regprocedure::text FROM pg_proc WHERE pronamespace = 'pg_catalog'::regnamespace AND proname = ANY($1)`, pq.Array(fonctions))
	if err != nil {
		return err
	}
	for r.Next() {
		var f string
		if err := r.Scan(&f); err != nil {
			_ = r.Close()
			return err
		}
		noms = append(noms, f)
	}
	if err := r.Err(); err != nil {
		_ = r.Close()
		return err
	}
	_ = r.Close()
	stmts := []string{
		`REVOKE ALL ON DATABASE ` + pq.QuoteIdentifier(base) + ` FROM PUBLIC`,
		`GRANT CONNECT ON DATABASE ` + pq.QuoteIdentifier(base) + ` TO PUBLIC`,
		`REVOKE CREATE ON SCHEMA public FROM PUBLIC`,
		`REVOKE USAGE ON LANGUAGE plpgsql FROM PUBLIC`,
		`GRANT USAGE ON LANGUAGE plpgsql TO ` + pq.QuoteIdentifier(owner),
	}
	for _, f := range noms {
		stmts = append(stmts, `REVOKE EXECUTE ON FUNCTION `+f+` FROM PUBLIC`, `GRANT EXECUTE ON FUNCTION `+f+` TO `+pq.QuoteIdentifier(owner))
	}
	for _, q := range stmts {
		if _, err := admin.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("fermeture de PUBLIC (banc) : %w", err)
		}
	}
	return nil
}

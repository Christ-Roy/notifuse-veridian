package sharedschema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lib/pq"
)

// GrantAppRole accorde au rôle applicatif SELECT, INSERT, UPDATE, DELETE sur chaque table du schéma
// public (registre commun exclu) et l'usage des séquences. Jamais la propriété, ni TRUNCATE,
// REFERENCES ou TRIGGER. Refuse un rôle superutilisateur, BYPASSRLS, ou propriétaire d'objets du
// schéma public. À rejouer après chaque migration qui crée une table.
func GrantAppRole(ctx context.Context, db *sql.DB, role string) error {
	var super, bypass, owns bool
	err := db.QueryRowContext(ctx, `SELECT r.rolsuper, r.rolbypassrls,
		EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'public' AND c.relowner = r.oid)
		OR EXISTS (SELECT 1 FROM pg_namespace ns WHERE ns.nspname = 'public' AND ns.nspowner = r.oid)
		OR EXISTS (SELECT 1 FROM pg_database d WHERE d.datname = current_database() AND d.datdba = r.oid)
		FROM pg_roles r WHERE r.rolname = $1`, role).Scan(&super, &bypass, &owns)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("rôle %s absent", role)
	}
	if err != nil {
		return err
	}
	switch {
	case super:
		return fmt.Errorf("rôle %s : superutilisateur refusé", role)
	case bypass:
		return fmt.Errorf("rôle %s : BYPASSRLS refusé", role)
	case owns:
		return fmt.Errorf("rôle %s : propriétaire d'objets du schéma public, refusé", role)
	}
	who := pq.QuoteIdentifier(role)
	tables, err := textList(ctx, db, `SELECT c.relname::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')`)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmts := []string{`GRANT USAGE ON SCHEMA public TO ` + who, `GRANT USAGE ON ALL SEQUENCES IN SCHEMA public TO ` + who}
	for _, t := range tables {
		if t == LedgerTable {
			// Exception nommée : le registre commun n'est pas ouvert au rôle applicatif.
			stmts = append(stmts, `REVOKE ALL ON `+qualified(t)+` FROM `+who)
			continue
		}
		if t == GelTable {
			// Le gel : lecture seule pour le rôle applicatif (sa politique limite la ligne à son espace).
			stmts = append(stmts, `REVOKE ALL ON `+qualified(t)+` FROM `+who, `GRANT SELECT ON `+qualified(t)+` TO `+who)
			continue
		}
		stmts = append(stmts,
			`REVOKE TRUNCATE, REFERENCES, TRIGGER ON `+qualified(t)+` FROM `+who,
			`GRANT SELECT, INSERT, UPDATE, DELETE ON `+qualified(t)+` TO `+who)
	}
	for _, s := range stmts {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("droits de %s : %w", role, err)
		}
	}
	return tx.Commit()
}

func textList(ctx context.Context, db querier, query string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

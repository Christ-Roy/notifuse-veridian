package sharedschema

import (
	"context"
	"database/sql"
	"strings"

	"github.com/lib/pq"
)

// defaultIsShared : le défaut de workspace_id lit le contexte de session.
func defaultIsShared(ctx context.Context, q querier, oid int64) (bool, error) {
	var expr string
	err := q.QueryRowContext(ctx, `SELECT COALESCE(pg_get_expr(d.adbin, d.adrelid), '')
		FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE a.attrelid = $1 AND a.attname = $2 AND NOT a.attisdropped`, oid, WorkspaceColumn).Scan(&expr)
	if err != nil {
		return false, err
	}
	return strings.Contains(expr, SettingName), nil
}

// rlsConform : RLS et FORCE actives, une seule politique, USING et WITH CHECK lisant le contexte.
func rlsConform(ctx context.Context, q querier, oid int64) (bool, error) {
	var rls, force bool
	if err := q.QueryRowContext(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = $1`, oid).Scan(&rls, &force); err != nil {
		return false, err
	}
	rows, err := q.QueryContext(ctx, `SELECT polname::text, COALESCE(pg_get_expr(polqual, polrelid), ''),
		COALESCE(pg_get_expr(polwithcheck, polrelid), '') FROM pg_policy WHERE polrelid = $1`, oid)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var n int
	var name, qual, check string
	for rows.Next() {
		n++
		if err := rows.Scan(&name, &qual, &check); err != nil {
			return false, err
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return rls && force && n == 1 && name == PolicyName &&
		strings.Contains(qual, SettingName) && strings.Contains(check, SettingName), nil
}

// drift : vrai si une seule pièce du schéma partagé manque ou diffère. Lecture seule : un schéma
// conforme ne prend aucun verrou d'écriture et Transform ne lance aucun DDL.
func drift(ctx context.Context, db *sql.DB) (bool, error) {
	rels, err := listRelations(ctx, db)
	if err != nil {
		return false, err
	}
	for _, r := range rels {
		col, err := workspaceColumn(ctx, db, r.oid)
		if err != nil {
			return false, err
		}
		if !col.exists || col.typ != "text" || !col.notNull {
			return true, nil
		}
		shared, err := defaultIsShared(ctx, db, r.oid)
		if err != nil {
			return false, err
		}
		conform, err := rlsConform(ctx, db, r.oid)
		if err != nil {
			return false, err
		}
		if !shared || !conform {
			return true, nil
		}
		var leading bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_index i WHERE i.indrelid = $1
			AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = i.indrelid AND a.attname = 'workspace_id'
			AND a.attnum = i.indkey[0]))`, r.oid).Scan(&leading); err != nil {
			return false, err
		}
		if !leading {
			return true, nil
		}
	}
	sans, err := SansGel(ctx, db)
	if err != nil {
		return false, err
	}
	if len(sans) > 0 {
		return true, nil
	}
	fks, err := foreignKeys(ctx, db)
	if err != nil {
		return false, err
	}
	for _, f := range fks {
		if !contains(f.cols, WorkspaceColumn) || !contains(f.pcols, WorkspaceColumn) {
			return true, nil
		}
	}
	uniques, err := uniqueRows(ctx, db)
	if err != nil {
		return false, err
	}
	for _, u := range uniques {
		if !contains(u, WorkspaceColumn) {
			return true, nil
		}
	}
	idx, err := indexRows(ctx, db)
	if err != nil {
		return false, err
	}
	for _, x := range idx {
		if !x.leads && x.am == "btree" {
			return true, nil
		}
	}
	return false, nil
}

// uniqueRows : colonnes de chaque PRIMARY KEY et UNIQUE de premier niveau.
func uniqueRows(ctx context.Context, q querier) ([][]string, error) {
	rows, err := q.QueryContext(ctx, uniqueSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]string
	for rows.Next() {
		var name, table, kind string
		var cols pq.StringArray
		var a, b, c, d bool
		if err := rows.Scan(&name, &table, &kind, &cols, &a, &b, &c, &d); err != nil {
			return nil, err
		}
		out = append(out, cols)
	}
	return out, rows.Err()
}

type indexRow struct {
	name, am string
	leads    bool
}

func indexRows(ctx context.Context, q querier) ([]indexRow, error) {
	rows, err := q.QueryContext(ctx, indexSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []indexRow
	for rows.Next() {
		var x indexRow
		var def string
		if err := rows.Scan(&x.name, &x.am, &def, &x.leads); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

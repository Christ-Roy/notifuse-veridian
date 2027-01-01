package sharedschema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/lib/pq"
)

// querier : une base ou une transaction.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type relation struct {
	oid       int64
	name      string
	kind      string
	partition bool
}

func qualified(name string) string {
	return pq.QuoteIdentifier("public") + "." + pq.QuoteIdentifier(name)
}

func quoteList(cols []string) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = pq.QuoteIdentifier(c)
	}
	return strings.Join(q, ", ")
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// listRelations : tables ordinaires et partitionnées du schéma public, hors registre commun.
// Les parents passent avant leurs partitions.
func listRelations(ctx context.Context, q querier) ([]relation, error) {
	rows, err := q.QueryContext(ctx, `SELECT c.oid::bigint, c.relname::text, c.relkind::text, c.relispartition
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND c.relname NOT IN ('`+LedgerTable+`', '`+GelTable+`')
		ORDER BY c.relispartition, c.relname`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []relation
	for rows.Next() {
		var r relation
		if err := rows.Scan(&r.oid, &r.name, &r.kind, &r.partition); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Transform rend la base partagée à partir d'un schéma d'espace normal, dans une seule transaction.
// Refuse : une table non vide (il n'y a pas de rattachement par défaut), une fonction qui contient
// ON CONFLICT visant des colonnes sans workspace_id, une colonne workspace_id d'un type incompatible.
// Les noms de contraintes et d'index sont conservés (ON CONFLICT ON CONSTRAINT en dépend).
func Transform(ctx context.Context, db *sql.DB) (*Report, error) {
	// Lecture seule d'abord : un schéma conforme ne prend ni verrou d'écriture ni DDL.
	if err := refuseOnConflictDB(ctx, db); err != nil {
		return nil, err
	}
	drifted, err := drift(ctx, db)
	if err != nil {
		return nil, err
	}
	if !drifted {
		return &Report{}, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('veridian_sharedschema'))`); err != nil {
		return nil, fmt.Errorf("verrou : %w", err)
	}
	rep := &Report{}
	rels, err := listRelations(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, r := range rels {
		if err := ensureColumn(ctx, tx, r, rep); err != nil {
			return nil, fmt.Errorf("%s : %w", r.name, err)
		}
	}
	fks, err := foreignKeys(ctx, tx)
	if err != nil {
		return nil, err
	}
	var stale []foreignKey
	for _, f := range fks {
		if !contains(f.cols, WorkspaceColumn) || !contains(f.pcols, WorkspaceColumn) {
			stale = append(stale, f)
		}
	}
	for _, f := range stale {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE `+qualified(f.child)+` DROP CONSTRAINT `+pq.QuoteIdentifier(f.name)); err != nil {
			return nil, fmt.Errorf("retrait de %s : %w", f.name, err)
		}
	}
	if err := rebuildUniques(ctx, tx, rep); err != nil {
		return nil, err
	}
	if err := rebuildIndexes(ctx, tx, rep); err != nil {
		return nil, err
	}
	if err := ensureLeadingIndex(ctx, tx, rels, rep); err != nil {
		return nil, err
	}
	for _, f := range stale {
		stmt, err := f.addSQL()
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return nil, fmt.Errorf("recréation de %s : %w", f.name, err)
		}
		rep.ForeignKeys = append(rep.ForeignKeys, f.child+"."+f.name)
	}
	if err := enforceRLS(ctx, tx, rels, rep); err != nil {
		return nil, err
	}
	if err := ensureGel(ctx, tx, rels); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return rep, nil
}

type wsCol struct {
	exists  bool
	typ     string
	notNull bool
}

func workspaceColumn(ctx context.Context, q querier, oid int64) (wsCol, error) {
	var c wsCol
	err := q.QueryRowContext(ctx, `SELECT format_type(a.atttypid, a.atttypmod), a.attnotnull
		FROM pg_attribute a WHERE a.attrelid = $1 AND a.attname = $2 AND NOT a.attisdropped`, oid, WorkspaceColumn).Scan(&c.typ, &c.notNull)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	c.exists = true
	return c, nil
}

// ensureColumn : colonne workspace_id TEXT NOT NULL, défaut lu dans le contexte de la transaction.
func ensureColumn(ctx context.Context, q querier, r relation, rep *Report) error {
	col, err := workspaceColumn(ctx, q, r.oid)
	if err != nil {
		return err
	}
	table := qualified(r.name)
	if !col.exists {
		if r.partition {
			return errors.New("partition sans " + WorkspaceColumn + " alors que son parent la porte")
		}
		if _, err := q.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN `+WorkspaceColumn+` TEXT`); err != nil {
			return err
		}
		var n int64
		if err := q.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%d ligne(s) déjà présentes : la transformation ne s'applique qu'à un schéma neuf", n)
		}
		col = wsCol{exists: true, typ: "text"}
	}
	switch {
	case col.typ == "text":
	case strings.HasPrefix(col.typ, "character varying"):
		if _, err := q.ExecContext(ctx, `ALTER TABLE `+table+` ALTER COLUMN `+WorkspaceColumn+` TYPE TEXT`); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%s de type %s : incompatible avec TEXT, arbitrage requis", WorkspaceColumn, col.typ)
	}
	if !col.notNull {
		if _, err := q.ExecContext(ctx, `ALTER TABLE `+table+` ALTER COLUMN `+WorkspaceColumn+` SET NOT NULL`); err != nil {
			return err
		}
	}
	shared, err := defaultIsShared(ctx, q, r.oid)
	if err != nil {
		return err
	}
	if !shared {
		if _, err := q.ExecContext(ctx, `ALTER TABLE `+table+` ALTER COLUMN `+WorkspaceColumn+
			` SET DEFAULT NULLIF(current_setting('`+SettingName+`', true), '')`); err != nil {
			return err
		}
	}
	rep.Relations = append(rep.Relations, r.name)
	return nil
}

// refuseOnConflict : une fonction qui cible ON CONFLICT visant des colonnes sans workspace_id ne passe pas.
// Les fonctions sont corrigées à la source par l'infra (ON CONFLICT ON CONSTRAINT) ; aucune n'est
// réécrite ici.
var onConflictRe = regexp.MustCompile(`(?is)on\s+conflict\s*\(([^)]*)\)`)

func refuseOnConflictDB(ctx context.Context, db *sql.DB) error { return refuseOnConflict(ctx, db) }

func refuseOnConflict(ctx context.Context, q querier) error {
	rows, err := q.QueryContext(ctx, `SELECT p.proname::text, p.prosrc FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'public' AND p.prokind = 'f' ORDER BY p.proname`)
	if err != nil {
		return err
	}
	type fn struct{ name, src string }
	var fns []fn
	for rows.Next() {
		var f fn
		if err := rows.Scan(&f.name, &f.src); err != nil {
			rows.Close()
			return err
		}
		fns = append(fns, f)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	var bad []string
	for _, f := range fns {
		for _, m := range onConflictRe.FindAllStringSubmatch(f.src, -1) {
			if !strings.Contains(m[1], WorkspaceColumn) {
				bad = append(bad, f.name+" ("+strings.TrimSpace(m[0])+")")
			}
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("fonctions avec ON CONFLICT sans %s, à corriger à la source : %s", WorkspaceColumn, strings.Join(bad, ", "))
	}
	return nil
}

type foreignKey struct {
	name, child, parent  string
	cols, pcols, delCols []string
	onUpdate, onDelete   string
	match                string
	deferrable, deferred bool
}

const fkSQL = `SELECT con.conname::text, cl.relname::text, cf.relname::text,
	ARRAY(SELECT a.attname::text FROM unnest(con.conkey) WITH ORDINALITY AS k(n, o)
		JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.n ORDER BY k.o),
	ARRAY(SELECT a.attname::text FROM unnest(con.confkey) WITH ORDINALITY AS k(n, o)
		JOIN pg_attribute a ON a.attrelid = con.confrelid AND a.attnum = k.n ORDER BY k.o),
	con.confupdtype::text, con.confdeltype::text, con.confmatchtype::text,
	ARRAY(SELECT a.attname::text FROM unnest(con.confdelsetcols) WITH ORDINALITY AS k(n, o)
		JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.n ORDER BY k.o),
	con.condeferrable, con.condeferred
FROM pg_constraint con
JOIN pg_class cl ON cl.oid = con.conrelid
JOIN pg_class cf ON cf.oid = con.confrelid
JOIN pg_namespace n ON n.oid = cl.relnamespace
WHERE con.contype = 'f' AND con.conparentid = 0 AND n.nspname = 'public' AND cl.relname <> 'veridian_migrations'
ORDER BY cl.relname, con.conname`

func foreignKeys(ctx context.Context, q querier) ([]foreignKey, error) {
	rows, err := q.QueryContext(ctx, fkSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []foreignKey
	for rows.Next() {
		var f foreignKey
		var cols, pcols, delCols pq.StringArray
		if err := rows.Scan(&f.name, &f.child, &f.parent, &cols, &pcols, &f.onUpdate, &f.onDelete, &f.match,
			&delCols, &f.deferrable, &f.deferred); err != nil {
			return nil, err
		}
		f.cols, f.pcols, f.delCols = cols, pcols, delCols
		out = append(out, f)
	}
	return out, rows.Err()
}

var fkActions = map[string]string{"a": "NO ACTION", "r": "RESTRICT", "c": "CASCADE", "n": "SET NULL", "d": "SET DEFAULT"}

// addSQL : la clé étrangère composite (workspace_id, …), mêmes nom, cibles et actions.
func (f foreignKey) addSQL() (string, error) {
	if f.match == "f" {
		return "", fmt.Errorf("clé %s en MATCH FULL : non traitée", f.name)
	}
	onU, okU := fkActions[f.onUpdate]
	onD, okD := fkActions[f.onDelete]
	if !okU || !okD {
		return "", fmt.Errorf("clé %s : action inconnue", f.name)
	}
	cols := append([]string{WorkspaceColumn}, f.cols...)
	pcols := append([]string{WorkspaceColumn}, f.pcols...)
	var b strings.Builder
	fmt.Fprintf(&b, "ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s)",
		qualified(f.child), pq.QuoteIdentifier(f.name), quoteList(cols), qualified(f.parent), quoteList(pcols))
	fmt.Fprintf(&b, " ON UPDATE %s ON DELETE %s", onU, onD)
	if f.onDelete == "n" || f.onDelete == "d" {
		set := f.delCols
		if len(set) == 0 {
			set = f.cols
		}
		fmt.Fprintf(&b, " (%s)", quoteList(set))
	}
	if f.deferrable {
		b.WriteString(" DEFERRABLE")
	}
	if f.deferred {
		b.WriteString(" INITIALLY DEFERRED")
	}
	return b.String(), nil
}

const uniqueSQL = `SELECT con.conname::text, cl.relname::text, con.contype::text,
	ARRAY(SELECT a.attname::text FROM unnest(con.conkey) WITH ORDINALITY AS k(n, o)
		JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.n ORDER BY k.o),
	ix.indnatts = ix.indnkeyatts, ix.indnullsnotdistinct, con.condeferrable, con.condeferred
FROM pg_constraint con
JOIN pg_class cl ON cl.oid = con.conrelid
JOIN pg_namespace n ON n.oid = cl.relnamespace
JOIN pg_index ix ON ix.indexrelid = con.conindid
WHERE con.contype IN ('p', 'u') AND con.conparentid = 0 AND n.nspname = 'public' AND cl.relname <> 'veridian_migrations'
ORDER BY cl.relname, con.conname`

// rebuildUniques : PRIMARY KEY et UNIQUE préfixées par workspace_id, même nom.
func rebuildUniques(ctx context.Context, q querier, rep *Report) error {
	rows, err := q.QueryContext(ctx, uniqueSQL)
	if err != nil {
		return err
	}
	type uk struct {
		name, table, kind        string
		cols                     []string
		strict, nullsNotDistinct bool
		deferrable, deferred     bool
	}
	var keys []uk
	for rows.Next() {
		var k uk
		var cols pq.StringArray
		if err := rows.Scan(&k.name, &k.table, &k.kind, &cols, &k.strict, &k.nullsNotDistinct, &k.deferrable, &k.deferred); err != nil {
			rows.Close()
			return err
		}
		k.cols = cols
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, k := range keys {
		if contains(k.cols, WorkspaceColumn) {
			continue
		}
		if !k.strict {
			return fmt.Errorf("%s : contrainte avec INCLUDE, non traitée", k.name)
		}
		if _, err := q.ExecContext(ctx, `ALTER TABLE `+qualified(k.table)+` DROP CONSTRAINT `+pq.QuoteIdentifier(k.name)); err != nil {
			return err
		}
		cols := append([]string{WorkspaceColumn}, k.cols...)
		var def string
		switch k.kind {
		case "p":
			def = "PRIMARY KEY (" + quoteList(cols) + ")"
		case "u":
			def = "UNIQUE "
			if k.nullsNotDistinct {
				def += "NULLS NOT DISTINCT "
			}
			def += "(" + quoteList(cols) + ")"
		default:
			return fmt.Errorf("%s : type de contrainte %s inattendu", k.name, k.kind)
		}
		if k.deferrable {
			def += " DEFERRABLE"
		}
		if k.deferred {
			def += " INITIALLY DEFERRED"
		}
		if _, err := q.ExecContext(ctx, `ALTER TABLE `+qualified(k.table)+` ADD CONSTRAINT `+pq.QuoteIdentifier(k.name)+` `+def); err != nil {
			return err
		}
		rep.Constraints = append(rep.Constraints, k.table+"."+k.name)
	}
	return nil
}

const indexSQL = `SELECT ic.relname::text, am.amname::text, pg_get_indexdef(ic.oid),
	EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = i.indrelid AND a.attname = 'workspace_id'
		AND a.attnum = i.indkey[0])
FROM pg_index i
JOIN pg_class ic ON ic.oid = i.indexrelid
JOIN pg_class cl ON cl.oid = i.indrelid
JOIN pg_namespace n ON n.oid = cl.relnamespace
JOIN pg_am am ON am.oid = ic.relam
WHERE n.nspname = 'public' AND NOT i.indisprimary AND cl.relname <> 'veridian_migrations'
AND NOT EXISTS (SELECT 1 FROM pg_constraint c WHERE c.conindid = i.indexrelid AND c.contype IN ('p', 'u', 'x'))
AND NOT EXISTS (SELECT 1 FROM pg_inherits h WHERE h.inhrelid = i.indexrelid)
ORDER BY cl.relname, ic.relname`

// withWorkspaceKey insère workspace_id en tête de la liste des clés d'une définition CREATE INDEX.
func withWorkspaceKey(def string) (string, error) {
	i := strings.Index(def, " USING ")
	if i < 0 {
		return "", fmt.Errorf("définition d'index non lue : %s", def)
	}
	j := strings.Index(def[i:], "(")
	if j < 0 {
		return "", fmt.Errorf("définition d'index sans clés : %s", def)
	}
	k := i + j + 1
	return def[:k] + pq.QuoteIdentifier(WorkspaceColumn) + ", " + def[k:], nil
}

// rebuildIndexes : index ordinaires btree non préfixés, recréés avec le même nom. Un index d'une
// autre méthode n'est pas préfixable : signalé.
func rebuildIndexes(ctx context.Context, q querier, rep *Report) error {
	rows, err := q.QueryContext(ctx, indexSQL)
	if err != nil {
		return err
	}
	type ix struct {
		name, am, def string
		leads         bool
	}
	var list []ix
	for rows.Next() {
		var x ix
		if err := rows.Scan(&x.name, &x.am, &x.def, &x.leads); err != nil {
			rows.Close()
			return err
		}
		list = append(list, x)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, x := range list {
		if x.leads {
			continue
		}
		if x.am != "btree" {
			rep.Findings = append(rep.Findings, Finding{Kind: "index", Object: x.name, Detail: "méthode " + x.am + " : non préfixée"})
			continue
		}
		stmt, err := withWorkspaceKey(x.def)
		if err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx, `DROP INDEX `+qualified(x.name)); err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("%s : %w", x.name, err)
		}
		rep.Indexes = append(rep.Indexes, x.name)
	}
	return nil
}

// ensureLeadingIndex : chaque relation a au moins un index btree qui commence par workspace_id.
func ensureLeadingIndex(ctx context.Context, q querier, rels []relation, rep *Report) error {
	for _, r := range rels {
		var ok bool
		if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_index i WHERE i.indrelid = $1
			AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = i.indrelid AND a.attname = 'workspace_id'
			AND a.attnum = i.indkey[0]))`, r.oid).Scan(&ok); err != nil {
			return err
		}
		if ok {
			continue
		}
		name := r.name + "_workspace_id_idx"
		if len(name) > 63 {
			name = name[:63]
		}
		if _, err := q.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS `+pq.QuoteIdentifier(name)+` ON `+
			qualified(r.name)+` (`+pq.QuoteIdentifier(WorkspaceColumn)+`)`); err != nil {
			return err
		}
		rep.Indexes = append(rep.Indexes, name)
	}
	return nil
}

func policyNames(ctx context.Context, q querier, oid int64) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT polname::text FROM pg_policy WHERE polrelid = $1`, oid)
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

// enforceRLS : ENABLE + FORCE, une seule politique (USING et WITH CHECK identiques). Chaque
// partition porte la sienne : la RLS ne se transmet pas du parent aux partitions.
func enforceRLS(ctx context.Context, q querier, rels []relation, rep *Report) error {
	expr := WorkspaceColumn + " = NULLIF(current_setting('" + SettingName + "', true), '')"
	for _, r := range rels {
		table := qualified(r.name)
		conform, err := rlsConform(ctx, q, r.oid)
		if err != nil {
			return err
		}
		if conform {
			continue
		}
		old, err := policyNames(ctx, q, r.oid)
		if err != nil {
			return err
		}
		stmts := []string{`ALTER TABLE ` + table + ` ENABLE ROW LEVEL SECURITY`, `ALTER TABLE ` + table + ` FORCE ROW LEVEL SECURITY`}
		for _, p := range old {
			stmts = append(stmts, `DROP POLICY `+pq.QuoteIdentifier(p)+` ON `+table)
			rep.Findings = append(rep.Findings, Finding{Kind: "policy", Object: r.name, Detail: "politique retirée : " + p})
		}
		stmts = append(stmts, `CREATE POLICY `+PolicyName+` ON `+table+` USING (`+expr+`) WITH CHECK (`+expr+`)`)
		for _, s := range stmts {
			if _, err := q.ExecContext(ctx, s); err != nil {
				return fmt.Errorf("%s : %w", r.name, err)
			}
		}
		rep.Policies = append(rep.Policies, r.name)
	}
	return nil
}

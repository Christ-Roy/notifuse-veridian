package sharedschema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/lib/pq"
)

const (
	wsA = "espace_alpha"
	wsB = "espace_beta"
	// routedKey : colonne ajoutée au RETURNING pour savoir dans quelle partition une ligne a atterri.
	routedKey = "__relation"
)

// ---------------------------------------------------------------- environnement

func sqlState(err error) string {
	var pe *pq.Error
	if errors.As(err, &pe) {
		return string(pe.Code)
	}
	return ""
}

func execOn(ctx context.Context, db *sql.DB, stmt string, args ...any) (int64, error) {
	res, err := db.ExecContext(ctx, stmt, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func countOn(ctx context.Context, db *sql.DB, stmt string, args ...any) (int64, error) {
	var n int64
	err := db.QueryRowContext(ctx, stmt, args...).Scan(&n)
	return n, err
}

func scanRow(rows *sql.Rows) (map[string]string, error) {
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("aucune ligne rendue")
	}
	raw := make([]sql.NullString, len(cols))
	dest := make([]any, len(cols))
	for i := range raw {
		dest[i] = &raw[i]
	}
	if err := rows.Scan(dest...); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for i, c := range cols {
		if raw[i].Valid {
			out[c] = raw[i].String
		}
	}
	return out, rows.Err()
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// env : superutilisateur (vérité, hors RLS), propriétaire non superutilisateur (FORCE RLS s'applique),
// rôle applicatif ordinaire. Les espaces passent par la porte tenantdb, comme en production.
type env struct {
	root, admin, owner         *sql.DB
	appPool, ownerPool         *tenantdb.Pool
	appRole, ownerRole, dbName string
	appDSN                     string
}

// withUser : role vide = l'identité du banc, mot de passe compris. Les rôles créés ici ont « x » : le PostgreSQL de la CI en exige un.
func withUser(t *testing.T, base, role, db string) string {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	if role != "" {
		u.User = url.UserPassword(role, "x")
	}
	u.Path = "/" + db
	return u.String()
}

func newEnv(t *testing.T) *env {
	t.Helper()
	base := testpg.DSN(t)
	root, err := sql.Open("postgres", base)
	if err != nil {
		t.Fatal(err)
	}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	e := &env{root: root, appRole: "ws_app_" + suffix, ownerRole: "ws_own_" + suffix, dbName: "ws_shared_" + suffix}
	t.Cleanup(e.cleanup)
	for _, stmt := range []string{
		`CREATE ROLE ` + pq.QuoteIdentifier(e.ownerRole) + ` LOGIN PASSWORD 'x'`,
		`CREATE ROLE ` + pq.QuoteIdentifier(e.appRole) + ` LOGIN PASSWORD 'x'`,
		`CREATE DATABASE ` + pq.QuoteIdentifier(e.dbName) + ` OWNER ` + pq.QuoteIdentifier(e.ownerRole),
	} {
		if _, err := root.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	// Le catalogue se lit dans la base partagée elle-même, en superutilisateur (hors RLS).
	if e.admin, err = sql.Open("postgres", withUser(t, base, "", e.dbName)); err != nil {
		t.Fatal(err)
	}
	ownerDSN := withUser(t, base, e.ownerRole, e.dbName)
	e.appDSN = withUser(t, base, e.appRole, e.dbName)
	ownerConn, err := pq.NewConnector(ownerDSN)
	if err != nil {
		t.Fatal(err)
	}
	appConn, err := pq.NewConnector(e.appDSN)
	if err != nil {
		t.Fatal(err)
	}
	e.ownerPool = tenantdb.NewPool(ownerConn, 20, 5, time.Hour, time.Minute)
	e.appPool = tenantdb.NewPool(appConn, 20, 5, time.Hour, time.Minute)
	if e.owner, err = sql.Open("postgres", ownerDSN); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) cleanup() {
	if e.appPool != nil {
		_ = e.appPool.Close()
	}
	if e.ownerPool != nil {
		_ = e.ownerPool.Close()
	}
	if e.owner != nil {
		_ = e.owner.Close()
	}
	if e.admin != nil {
		_ = e.admin.Close()
	}
	_, _ = e.root.Exec(`DROP DATABASE IF EXISTS ` + pq.QuoteIdentifier(e.dbName) + ` WITH (FORCE)`)
	_, _ = e.root.Exec(`DROP ROLE IF EXISTS ` + pq.QuoteIdentifier(e.appRole))
	_, _ = e.root.Exec(`DROP ROLE IF EXISTS ` + pq.QuoteIdentifier(e.ownerRole))
	_ = e.root.Close()
}

// newSharedBase : la base partagée, créée par le chemin de production (Create).
func newSharedBase(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	if _, err := Create(context.Background(), e.owner, e.appRole); err != nil {
		t.Fatalf("création de la base partagée : %v", err)
	}
	return e
}

func execOwner(t *testing.T, e *env, stmt string) {
	t.Helper()
	if _, err := e.owner.Exec(stmt); err != nil {
		t.Fatalf("%s : %v", stmt, err)
	}
}

// ---------------------------------------------------------------- catalogue vu par le test

type column struct {
	name, dataType, def string
	notNull, hasDefault bool
	skip                bool // généré ou identité ALWAYS : jamais inséré
	maxLen              int
	enumLabels          []string
}

type check struct {
	name, def string
	cols      []string
}

type fkRef struct {
	name, parent string
	cols, pcols  []string
}

type table struct {
	oid       int64
	name      string
	partition bool
	parent    string
	keyCol    string
	keyVals   []string
	cols      []column
	checks    []check
	fks       []fkRef
	refd      map[string]bool
}

func (t *table) column(name string) (column, bool) {
	for _, c := range t.cols {
		if c.name == name {
			return c, true
		}
	}
	return column{}, false
}

func (t *table) target() string {
	if t.partition {
		return t.parent
	}
	return t.name
}

func (t *table) checkColumns(name string) ([]string, bool) {
	for _, c := range t.checks {
		if c.name == name {
			return c.cols, len(c.cols) > 0
		}
	}
	return nil, false
}

var (
	reBoundFrom = regexp.MustCompile(`FROM \('([^']*)'\)`)
	reBoundIn   = regexp.MustCompile(`IN \('([^']*)'`)
)

// partitionValues : valeurs de la clé qui routent vers cette partition. DEFAULT : trois valeurs à
// essayer, celle qui atterrit dans la partition par défaut est retenue.
func partitionValues(bound string) ([]string, error) {
	if strings.Contains(bound, "DEFAULT") {
		return []string{"now", "0001-01-01 00:00:00+00", "9999-12-31 23:59:59+00"}, nil
	}
	if m := reBoundFrom.FindStringSubmatch(bound); m != nil {
		return []string{m[1]}, nil
	}
	if m := reBoundIn.FindStringSubmatch(bound); m != nil {
		return []string{m[1]}, nil
	}
	return nil, fmt.Errorf("borne de partition non lue : %s", bound)
}

func loadTables(ctx context.Context, db *sql.DB) ([]*table, map[string]*table, error) {
	rels, err := listRelations(ctx, db)
	if err != nil {
		return nil, nil, err
	}
	byName := map[string]*table{}
	var all []*table
	for _, r := range rels {
		t := &table{oid: r.oid, name: r.name, partition: r.partition, refd: map[string]bool{}}
		if err := loadColumns(ctx, db, t); err != nil {
			return nil, nil, fmt.Errorf("%s : colonnes : %w", r.name, err)
		}
		if err := loadChecks(ctx, db, t); err != nil {
			return nil, nil, fmt.Errorf("%s : contraintes : %w", r.name, err)
		}
		if err := loadFKs(ctx, db, t); err != nil {
			return nil, nil, fmt.Errorf("%s : clés étrangères : %w", r.name, err)
		}
		if r.partition {
			if err := loadPartition(ctx, db, t); err != nil {
				return nil, nil, fmt.Errorf("%s : partition : %w", r.name, err)
			}
		}
		byName[t.name] = t
		all = append(all, t)
	}
	for _, t := range all {
		for _, f := range t.fks {
			if p := byName[f.parent]; p != nil {
				for _, c := range f.pcols {
					p.refd[c] = true
				}
			}
		}
	}
	return all, byName, nil
}

type rawColumn struct {
	c             column
	udt, nullable string
	gen, idGen    string
	maxLen        sql.NullInt64
}

func loadColumns(ctx context.Context, db *sql.DB, t *table) error {
	rows, err := db.QueryContext(ctx, `SELECT column_name::text, data_type::text, udt_name::text, is_nullable::text,
		COALESCE(column_default, '')::text, character_maximum_length, COALESCE(is_generated, '')::text,
		COALESCE(identity_generation, '')::text
		FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1 ORDER BY ordinal_position`, t.name)
	if err != nil {
		return err
	}
	var list []rawColumn
	for rows.Next() {
		var r rawColumn
		if err := rows.Scan(&r.c.name, &r.c.dataType, &r.udt, &r.nullable, &r.c.def, &r.maxLen, &r.gen, &r.idGen); err != nil {
			rows.Close()
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, r := range list {
		c := r.c
		c.notNull = r.nullable == "NO"
		c.hasDefault = c.def != ""
		c.skip = r.gen == "ALWAYS" || r.idGen == "ALWAYS"
		if r.maxLen.Valid {
			c.maxLen = int(r.maxLen.Int64)
		}
		if c.dataType == "USER-DEFINED" {
			labels, err := textList(ctx, db, `SELECT e.enumlabel::text FROM pg_enum e JOIN pg_type ty ON ty.oid = e.enumtypid
				WHERE ty.typname = $1 ORDER BY e.enumsortorder`, r.udt)
			if err != nil {
				return err
			}
			c.enumLabels = labels
		}
		t.cols = append(t.cols, c)
	}
	return nil
}

func loadChecks(ctx context.Context, db *sql.DB, t *table) error {
	rows, err := db.QueryContext(ctx, `SELECT con.conname::text, pg_get_constraintdef(con.oid),
		ARRAY(SELECT a.attname::text FROM unnest(con.conkey) AS k(n)
			JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.n)
		FROM pg_constraint con WHERE con.conrelid = $1 AND con.contype = 'c'`, t.oid)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c check
		var cols pq.StringArray
		if err := rows.Scan(&c.name, &c.def, &cols); err != nil {
			return err
		}
		c.cols = cols
		t.checks = append(t.checks, c)
	}
	return rows.Err()
}

func loadFKs(ctx context.Context, db *sql.DB, t *table) error {
	rows, err := db.QueryContext(ctx, `SELECT con.conname::text, cf.relname::text,
		ARRAY(SELECT a.attname::text FROM unnest(con.conkey) AS k(n)
			JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.n),
		ARRAY(SELECT a.attname::text FROM unnest(con.confkey) AS k(n)
			JOIN pg_attribute a ON a.attrelid = con.confrelid AND a.attnum = k.n)
		FROM pg_constraint con JOIN pg_class cf ON cf.oid = con.confrelid
		WHERE con.conrelid = $1 AND con.contype = 'f'`, t.oid)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var f fkRef
		var cols, pcols pq.StringArray
		if err := rows.Scan(&f.name, &f.parent, &cols, &pcols); err != nil {
			return err
		}
		f.cols, f.pcols = cols, pcols
		t.fks = append(t.fks, f)
	}
	return rows.Err()
}

func loadPartition(ctx context.Context, db *sql.DB, t *table) error {
	var keyDef, bound string
	err := db.QueryRowContext(ctx, `SELECT cp.relname::text, pg_get_partkeydef(cp.oid), pg_get_expr(c.relpartbound, c.oid)
		FROM pg_class c JOIN pg_inherits h ON h.inhrelid = c.oid
		JOIN pg_class cp ON cp.oid = h.inhparent
		WHERE c.oid = $1`, t.oid).Scan(&t.parent, &keyDef, &bound)
	if err != nil {
		return fmt.Errorf("parent : %w", err)
	}
	// pg_get_partkeydef rend « RANGE (at) » ; la clé simple est le seul nom entre parenthèses.
	m := regexp.MustCompile(`\(\s*"?([^"(),]+)"?\s*\)`).FindStringSubmatch(keyDef)
	if m == nil {
		return fmt.Errorf("clé de partition non lue : %s", keyDef)
	}
	t.keyCol = strings.TrimSpace(m[1])
	t.keyVals, err = partitionValues(bound)
	return err
}

// ---------------------------------------------------------------- générateur de lignes valides

var (
	reQuoted = regexp.MustCompile(`'((?:[^']|'')*)'`)
	reNumber = regexp.MustCompile(`-?\d+(?:\.\d+)?`)
	reRepeat = regexp.MustCompile(`\{(\d+)\}`)
)

const maxAttempts = 200

var errCycle = errors.New("cycle de clés étrangères")

func typeDefault(c column) (string, bool) {
	switch c.dataType {
	case "character varying", "character", "text":
		return "v_" + c.name, true
	case "smallint", "integer", "bigint", "numeric", "real", "double precision":
		return "1", true
	case "boolean":
		return "true", true
	case "timestamp with time zone", "timestamp without time zone", "date":
		return "now", true
	case "time with time zone", "time without time zone":
		return "00:00:00", true
	case "interval":
		return "1 second", true
	case "json", "jsonb":
		return "{}", true
	case "bytea":
		return `\x00`, true
	case "uuid":
		return "00000000-0000-4000-8000-000000000001", true
	case "inet":
		return "127.0.0.1", true
	case "ARRAY":
		return "{}", true
	case "USER-DEFINED":
		if len(c.enumLabels) > 0 {
			return c.enumLabels[0], true
		}
	}
	return "", false
}

// literals : valeurs candidates tirées du texte de la contrainte (littéraux, nombres, longueurs de regex).
func literals(def string, c column) []string {
	var out []string
	switch c.dataType {
	case "smallint", "integer", "bigint", "numeric", "real", "double precision":
		out = append(out, reNumber.FindAllString(def, -1)...)
	case "boolean":
		out = append(out, "true", "false")
	case "USER-DEFINED":
		out = append(out, c.enumLabels...)
	case "character varying", "character", "text":
		for _, m := range reQuoted.FindAllStringSubmatch(def, -1) {
			out = append(out, strings.ReplaceAll(m[1], "''", "'"))
		}
		for _, m := range reRepeat.FindAllStringSubmatch(def, -1) {
			if n, err := strconv.Atoi(m[1]); err == nil && n <= 4096 {
				out = append(out, strings.Repeat("0", n))
			}
		}
	}
	return out
}

func candidates(t *table, c column) ([]string, error) {
	def, ok := typeDefault(c)
	if !ok {
		return nil, fmt.Errorf("%s.%s : type %s non géré", t.name, c.name, c.dataType)
	}
	all := []string{def}
	for _, ch := range t.checks {
		if contains(ch.cols, c.name) {
			all = append(all, literals(ch.def, c)...)
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, v := range all {
		if c.maxLen > 0 && len(v) > c.maxLen {
			v = v[:c.maxLen]
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out, nil
}

// generator : une ligne par table et par espace, insérée par la porte de l'espace (défaut de colonne).
type generator struct {
	door func(ws string) *sql.DB
	tabs map[string]*table
	rows map[string]map[string]string
	busy map[string]bool
	idx  map[string]int
}

func (g *generator) initial(t *table, c column) (string, error) {
	cands, err := candidates(t, c)
	if err != nil {
		return "", err
	}
	i := g.idx[t.name+"."+c.name]
	if i >= len(cands) {
		return "", fmt.Errorf("aucune valeur valide pour %s.%s", t.name, c.name)
	}
	return cands[i], nil
}

func (g *generator) advance(t *table, col string, vals map[string]string) error {
	c, ok := t.column(col)
	if !ok {
		return fmt.Errorf("colonne %s inconnue", col)
	}
	cands, err := candidates(t, c)
	if err != nil {
		return err
	}
	k := t.name + "." + col
	i := g.idx[k] + 1
	if i >= len(cands) {
		return fmt.Errorf("aucune valeur valide pour %s.%s", t.name, col)
	}
	g.idx[k] = i
	vals[col] = cands[i]
	return nil
}

// ensure : une ligne valide de t pour l'espace ws, parents d'abord. Une partition reçoit une ligne
// qui atterrit réellement dans elle (insertion par le parent, vérifiée par tableoid).
func (g *generator) ensure(ctx context.Context, ws string, t *table) (map[string]string, error) {
	key := ws + "|" + t.name
	if row, ok := g.rows[key]; ok {
		return row, nil
	}
	if g.busy[key] {
		return nil, errCycle
	}
	g.busy[key] = true
	defer delete(g.busy, key)

	vals := map[string]string{}
	for _, f := range t.fks {
		parent, ok := g.tabs[f.parent]
		if !ok {
			return nil, fmt.Errorf("clé %s : table parente %s inconnue", f.name, f.parent)
		}
		if f.parent == t.name {
			// clé réflexive (arbre) : la racine se crée sans parent ; une colonne obligatoire échouera explicitement
			continue
		}
		prow, err := g.ensure(ctx, ws, parent)
		if err != nil {
			if errors.Is(err, errCycle) && nullableCols(t, f.cols) {
				continue
			}
			return nil, err
		}
		for i, c := range f.cols {
			v, ok := prow[f.pcols[i]]
			if !ok {
				return nil, fmt.Errorf("clé %s : %s.%s vide chez le parent", f.name, parent.name, f.pcols[i])
			}
			vals[c] = v
		}
	}
	for _, c := range t.cols {
		if c.skip || c.name == WorkspaceColumn {
			continue
		}
		if _, ok := vals[c.name]; ok {
			continue
		}
		if (c.notNull && !c.hasDefault) || t.refd[c.name] {
			v, err := g.initial(t, c)
			if err != nil {
				return nil, err
			}
			vals[c.name] = v
		}
	}
	keys := []string{""}
	if t.partition {
		keys = t.keyVals
	}
	for _, kv := range keys {
		if t.partition {
			vals[t.keyCol] = kv
		}
		row, err := g.insert(ctx, ws, t, vals)
		if err != nil {
			// Un déclencheur d'espace a déjà écrit la ligne : on prend celle-là, elle est valide par construction.
			var pe *pq.Error
			if errors.As(err, &pe) && pe.Code == "23505" {
				if existing, eerr := g.existing(ctx, ws, t); eerr == nil {
					row = existing
					err = nil
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("%s : %w", t.name, err)
		}
		if !t.partition || row[routedKey] == t.name {
			g.rows[key] = row
			return row, nil
		}
	}
	return nil, fmt.Errorf("%s : aucune valeur de clé ne route la ligne vers cette partition", t.name)
}

// existing : une ligne de l'espace déjà présente dans la cible (écrite par un déclencheur).
func (g *generator) existing(ctx context.Context, ws string, t *table) (map[string]string, error) {
	rows, err := g.door(ws).QueryContext(ctx, `SELECT *, tableoid::regclass::text AS `+routedKey+` FROM `+
		qualified(t.target())+` WHERE `+WorkspaceColumn+` = $1 LIMIT 1`, ws)
	if err != nil {
		return nil, err
	}
	return scanRow(rows)
}

func nullableCols(t *table, cols []string) bool {
	for _, n := range cols {
		if c, ok := t.column(n); !ok || c.notNull {
			return false
		}
	}
	return true
}

func (g *generator) insert(ctx context.Context, ws string, t *table, vals map[string]string) (map[string]string, error) {
	for attempt := 0; attempt < maxAttempts; attempt++ {
		row, err := g.tryInsert(ctx, ws, t.target(), vals)
		if err == nil {
			return row, nil
		}
		var pe *pq.Error
		if !errors.As(err, &pe) || pe.Code != "23514" || pe.Constraint == "" {
			return nil, err
		}
		cols, ok := t.checkColumns(pe.Constraint)
		if !ok {
			return nil, fmt.Errorf("contrainte %s : colonnes non lues", pe.Constraint)
		}
		for _, c := range cols {
			if err := g.advance(t, c, vals); err != nil {
				return nil, fmt.Errorf("contrainte %s : %w", pe.Constraint, err)
			}
		}
	}
	return nil, errors.New("trop de tentatives pour une ligne valide")
}

func (g *generator) tryInsert(ctx context.Context, ws, target string, vals map[string]string) (map[string]string, error) {
	db := g.door(ws)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	names := sortedKeys(vals)
	args := make([]any, 0, len(names))
	stmt := `INSERT INTO ` + qualified(target)
	if len(names) == 0 {
		stmt += ` DEFAULT VALUES`
	} else {
		quoted := make([]string, 0, len(names))
		marks := make([]string, 0, len(names))
		for i, n := range names {
			quoted = append(quoted, pq.QuoteIdentifier(n))
			marks = append(marks, "$"+strconv.Itoa(i+1))
			args = append(args, vals[n])
		}
		stmt += ` (` + strings.Join(quoted, ", ") + `) VALUES (` + strings.Join(marks, ", ") + `)`
	}
	stmt += ` RETURNING *, tableoid::regclass::text AS ` + routedKey
	rows, err := tx.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	row, err := scanRow(rows)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return row, nil
}

// rowInsert : INSERT d'une ligne existante (valeurs d'A) dans t. explicitWS : workspace_id posé à ws
// explicitement, sinon le défaut du contexte.
func rowInsert(t *table, row map[string]string, ws string, explicitWS bool) (string, []any) {
	var cols, marks []string
	var args []any
	add := func(name, v string) {
		cols = append(cols, pq.QuoteIdentifier(name))
		args = append(args, v)
		marks = append(marks, "$"+strconv.Itoa(len(args)))
	}
	for _, c := range t.cols {
		if c.skip || c.name == WorkspaceColumn {
			continue
		}
		if v, ok := row[c.name]; ok {
			add(c.name, v)
		}
	}
	if explicitWS {
		add(WorkspaceColumn, ws)
	}
	stmt := `INSERT INTO ` + qualified(t.name)
	if len(cols) == 0 {
		return stmt + ` DEFAULT VALUES`, nil
	}
	return stmt + ` (` + strings.Join(cols, ", ") + `) VALUES (` + strings.Join(marks, ", ") + `)`, args
}

// ---------------------------------------------------------------- la suite

type suite struct {
	ctx       context.Context
	e         *env
	gen       *generator
	doors     map[string]*sql.DB
	all       []*table
	leaks     []string
	structure []string
	tables    int
}

func newSuite(ctx context.Context, e *env) (*suite, error) {
	all, byName, err := loadTables(ctx, e.admin)
	if err != nil {
		return nil, err
	}
	s := &suite{ctx: ctx, e: e, all: all, tables: len(all), doors: map[string]*sql.DB{}}
	s.gen = &generator{door: func(ws string) *sql.DB { return s.door(e.appPool, "app|"+ws, ws) },
		tabs: byName, rows: map[string]map[string]string{}, busy: map[string]bool{}, idx: map[string]int{}}
	return s, nil
}

// door : la porte d'un espace pour un pool donné (tenantdb.Pool.Workspace), mise en cache.
func (s *suite) door(p *tenantdb.Pool, key, ws string) *sql.DB {
	if db, ok := s.doors[key]; ok {
		return db
	}
	db, err := p.Workspace(ws)
	if err != nil {
		s.leak("porte", "espace %s : %v", ws, err)
		return nil
	}
	s.doors[key] = db
	return db
}

func (s *suite) close() {
	for _, db := range s.doors {
		_ = db.Close()
	}
}

func (s *suite) leak(table, format string, args ...any) {
	s.leaks = append(s.leaks, table+" : "+fmt.Sprintf(format, args...))
}

func (s *suite) bad(table, format string, args ...any) {
	s.structure = append(s.structure, table+" : "+fmt.Sprintf(format, args...))
}

func (s *suite) expectZero(table, what string, n int64, err error) {
	if err != nil {
		s.leak(table, "%s : erreur inattendue %v", what, err)
		return
	}
	if n != 0 {
		s.leak(table, "%s : %d ligne(s) visible(s) ou modifiée(s)", what, n)
	}
}

func (s *suite) expectState(table, what string, err error, code string) {
	if err == nil {
		s.leak(table, "%s : accepté", what)
		return
	}
	if got := sqlState(err); got != code {
		s.leak(table, "%s : erreur %s attendue %s (%v)", what, got, code, err)
	}
}

type roleDB struct {
	name string
	pool *tenantdb.Pool
}

func (s *suite) roles() []roleDB {
	return []roleDB{{"application", s.e.appPool}, {"propriétaire", s.e.ownerPool}}
}

// truth : comptes lus par le superutilisateur, hors RLS : lignes de A, de B, total.
func (s *suite) truth(t *table) ([3]int64, error) {
	var out [3]int64
	err := s.e.admin.QueryRowContext(s.ctx, `SELECT count(*) FILTER (WHERE workspace_id = $1),
		count(*) FILTER (WHERE workspace_id = $2), count(*) FROM `+qualified(t.name), wsA, wsB).Scan(&out[0], &out[1], &out[2])
	return out, err
}

// audit : ce que le catalogue doit montrer, indépendamment des données.
func (s *suite) audit(t *table) {
	ctx := s.ctx
	ws, ok := t.column(WorkspaceColumn)
	if !ok {
		s.bad(t.name, "pas de colonne %s", WorkspaceColumn)
	} else {
		if ws.dataType != "text" {
			s.bad(t.name, "%s de type %s, attendu text", WorkspaceColumn, ws.dataType)
		}
		if !ws.notNull {
			s.bad(t.name, "%s nullable", WorkspaceColumn)
		}
		if !strings.Contains(ws.def, SettingName) {
			s.bad(t.name, "défaut de %s sans %s : %q", WorkspaceColumn, SettingName, ws.def)
		}
	}
	var rls, force bool
	if err := s.e.admin.QueryRowContext(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = $1`, t.oid).Scan(&rls, &force); err != nil {
		s.bad(t.name, "lecture RLS : %v", err)
		return
	}
	if !rls {
		s.bad(t.name, "RLS désactivée")
	}
	if !force {
		s.bad(t.name, "FORCE ROW LEVEL SECURITY absent")
	}
	rows, err := s.e.admin.QueryContext(ctx, `SELECT polname::text, COALESCE(pg_get_expr(polqual, polrelid), ''),
		COALESCE(pg_get_expr(polwithcheck, polrelid), '') FROM pg_policy WHERE polrelid = $1`, t.oid)
	if err != nil {
		s.bad(t.name, "lecture des politiques : %v", err)
		return
	}
	type pol struct{ name, qual, check string }
	var pols []pol
	for rows.Next() {
		var p pol
		if err := rows.Scan(&p.name, &p.qual, &p.check); err != nil {
			rows.Close()
			s.bad(t.name, "politique illisible : %v", err)
			return
		}
		pols = append(pols, p)
	}
	rows.Close()
	if len(pols) != 1 || pols[0].name != PolicyName {
		s.bad(t.name, "politiques %v, attendue : %s seule", pols, PolicyName)
	} else {
		if !strings.Contains(pols[0].qual, SettingName) {
			s.bad(t.name, "USING sans %s : %q", SettingName, pols[0].qual)
		}
		if !strings.Contains(pols[0].check, SettingName) {
			s.bad(t.name, "WITH CHECK sans %s : %q", SettingName, pols[0].check)
		}
	}
	s.auditIndexes(t)
	s.auditConstraints(t)
	for _, f := range t.fks {
		if !contains(f.cols, WorkspaceColumn) || !contains(f.pcols, WorkspaceColumn) {
			s.bad(t.name, "clé %s sans %s des deux côtés", f.name, WorkspaceColumn)
		}
	}
}

func (s *suite) auditIndexes(t *table) {
	rows, err := s.e.admin.QueryContext(s.ctx, `SELECT ic.relname::text, am.amname::text, i.indisunique,
		EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = i.indrelid AND a.attname = 'workspace_id'
			AND a.attnum = i.indkey[0]),
		EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = i.indrelid AND a.attname = 'workspace_id'
			AND a.attnum = ANY (i.indkey::int2[]))
		FROM pg_index i JOIN pg_class ic ON ic.oid = i.indexrelid JOIN pg_am am ON am.oid = ic.relam
		WHERE i.indrelid = $1`, t.oid)
	if err != nil {
		s.bad(t.name, "lecture des index : %v", err)
		return
	}
	defer rows.Close()
	leading := 0
	for rows.Next() {
		var name, am string
		var unique, leads, hasWS bool
		if err := rows.Scan(&name, &am, &unique, &leads, &hasWS); err != nil {
			s.bad(t.name, "index illisible : %v", err)
			return
		}
		if leads {
			leading++
		}
		if am == "btree" && !leads {
			s.bad(t.name, "index %s ne commence pas par %s", name, WorkspaceColumn)
		}
		if unique && !hasWS {
			s.bad(t.name, "index unique %s sans %s", name, WorkspaceColumn)
		}
	}
	if leading == 0 {
		s.bad(t.name, "aucun index ne commence par %s", WorkspaceColumn)
	}
}

func (s *suite) auditConstraints(t *table) {
	rows, err := s.e.admin.QueryContext(s.ctx, `SELECT con.conname::text,
		ARRAY(SELECT a.attname::text FROM unnest(con.conkey) AS k(n)
			JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.n)
		FROM pg_constraint con WHERE con.conrelid = $1 AND con.contype IN ('p', 'u')`, t.oid)
	if err != nil {
		s.bad(t.name, "lecture des contraintes : %v", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var cols pq.StringArray
		if err := rows.Scan(&name, &cols); err != nil {
			s.bad(t.name, "contrainte illisible : %v", err)
			return
		}
		if !contains(cols, WorkspaceColumn) {
			s.bad(t.name, "contrainte %s sans %s", name, WorkspaceColumn)
		}
	}
}

// fill : une ligne par table et par espace (A et B, mêmes identifiants). Rend les lignes de A.
func (s *suite) fill() map[string]map[string]string {
	rowsA := map[string]map[string]string{}
	for _, t := range s.all {
		a, err := s.gen.ensure(s.ctx, wsA, t)
		if err != nil {
			s.leak(t.name, "ne sait pas insérer une ligne valide (espace A) : %v", err)
			continue
		}
		if _, err := s.gen.ensure(s.ctx, wsB, t); err != nil {
			s.leak(t.name, "ne sait pas insérer une ligne valide (espace B) : %v", err)
			continue
		}
		rowsA[t.name] = a
	}
	return rowsA
}

// probe : fuites et témoins, pour une ligne de A et une ligne de B, aux trois contextes.
func (s *suite) probe(t *table, rowA map[string]string) {
	ctx := s.ctx
	q := qualified(t.name)
	before, err := s.truth(t)
	if err != nil {
		s.leak(t.name, "vérité illisible : %v", err)
		return
	}
	for _, r := range s.roles() {
		for _, w := range []string{wsA, wsB} {
			n, err := countOn(ctx, s.door(r.pool, r.name+"|"+w, w), `SELECT count(*) FROM `+q+` WHERE `+WorkspaceColumn+` = $1`, w)
			if err != nil || n < 1 {
				s.leak(t.name, "témoin %s : l'espace %s ne voit pas ses lignes (n=%d, err=%v)", r.name, w, n, err)
			}
		}
		b := s.door(r.pool, r.name+"|"+wsB, wsB)
		n, err := countOn(ctx, b, `SELECT count(*) FROM `+q+` WHERE `+WorkspaceColumn+` = $1`, wsA)
		s.expectZero(t.name, r.name+" lit A depuis B", n, err)
		n, err = countOn(ctx, b, `SELECT count(*) FROM `+q+` WHERE `+WorkspaceColumn+` <> $1`, wsB)
		s.expectZero(t.name, r.name+" lit hors B depuis B", n, err)
		n, err = execOn(ctx, b, `UPDATE `+q+` SET `+WorkspaceColumn+` = `+WorkspaceColumn+` WHERE `+WorkspaceColumn+` = $1`, wsA)
		s.expectZero(t.name, r.name+" modifie A depuis B", n, err)
		n, err = execOn(ctx, b, `DELETE FROM `+q+` WHERE `+WorkspaceColumn+` = $1`, wsA)
		s.expectZero(t.name, r.name+" supprime A depuis B", n, err)
		stmt, args := rowInsert(t, rowA, wsA, true)
		_, err = execOn(ctx, b, stmt, args...)
		s.expectState(t.name, r.name+" insère une ligne portant l'identifiant de A", err, "42501")
		_, err = execOn(ctx, b, `UPDATE `+q+` SET `+WorkspaceColumn+` = $1 WHERE `+WorkspaceColumn+` = $2`, wsA, wsB)
		s.expectState(t.name, r.name+" déplace une ligne de B vers A", err, "42501")
	}
	// Sans contexte jamais posé : une connexion neuve. Contexte vide : réglage de session à ''.
	noCtx, err := sql.Open("postgres", s.e.appDSN)
	if err != nil {
		s.leak(t.name, "connexion : %v", err)
		return
	}
	noCtx.SetMaxOpenConns(1)
	empty, err := sql.Open("postgres", s.e.appDSN)
	if err != nil {
		_ = noCtx.Close()
		s.leak(t.name, "connexion : %v", err)
		return
	}
	empty.SetMaxOpenConns(1)
	if _, err := empty.ExecContext(ctx, `SELECT set_config('`+SettingName+`', '', false)`); err != nil {
		s.leak(t.name, "réglage vide : %v", err)
	}
	for _, c := range []struct {
		name string
		db   *sql.DB
	}{{"sans contexte", noCtx}, {"contexte vide", empty}} {
		n, err := countOn(ctx, c.db, `SELECT count(*) FROM `+q)
		s.expectZero(t.name, c.name+" lit", n, err)
		n, err = execOn(ctx, c.db, `UPDATE `+q+` SET `+WorkspaceColumn+` = `+WorkspaceColumn)
		s.expectZero(t.name, c.name+" modifie", n, err)
		n, err = execOn(ctx, c.db, `DELETE FROM `+q)
		s.expectZero(t.name, c.name+" supprime", n, err)
		stmt, args := rowInsert(t, rowA, wsA, true)
		if _, err := execOn(ctx, c.db, stmt, args...); err == nil {
			s.leak(t.name, "%s : insertion acceptée avec l'identifiant de A", c.name)
		}
		stmt, args = rowInsert(t, rowA, "", false)
		if _, err := execOn(ctx, c.db, stmt, args...); err == nil {
			s.leak(t.name, "%s : insertion acceptée sans espace", c.name)
		}
	}
	_ = noCtx.Close()
	_ = empty.Close()
	after, err := s.truth(t)
	if err != nil {
		s.leak(t.name, "vérité illisible après : %v", err)
		return
	}
	if before != after {
		s.leak(t.name, "comptes modifiés par des gestes sans droit : avant %v, après %v", before, after)
	}
}

var reIndexName = regexp.MustCompile(`(?i)index(?: only)? scan(?: backward)? using (\w+)|bitmap index scan on (\w+)`)

// indexProbe : une requête sur workspace_id utilise un index qui commence par workspace_id.
func (s *suite) indexProbe(t *table) {
	q := qualified(t.name)
	var plan []string
	// Hors de la porte, qui refuse EXPLAIN et ce réglage : même rôle, même espace, donc même plan, séparation comprise.
	tx, err := s.e.admin.BeginTx(s.ctx, nil)
	if err != nil {
		s.leak(t.name, "plan : %v", err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	for _, reglage := range []string{`SET LOCAL ROLE ` + pq.QuoteIdentifier(s.e.appRole), `SET LOCAL ` + SettingName + ` = '` + wsA + `'`, `SET LOCAL enable_seqscan = off`} {
		if _, err := tx.ExecContext(s.ctx, reglage); err != nil {
			s.leak(t.name, "plan : %v", err)
			return
		}
	}
	rows, err := tx.QueryContext(s.ctx, `EXPLAIN SELECT 1 FROM `+q+` WHERE `+WorkspaceColumn+` = '`+wsA+`'`)
	if err != nil {
		s.leak(t.name, "plan : %v", err)
		return
	}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			rows.Close()
			s.leak(t.name, "plan : %v", err)
			return
		}
		plan = append(plan, line)
	}
	rows.Close()
	var names []string
	for _, line := range plan {
		for _, m := range reIndexName.FindAllStringSubmatch(line, -1) {
			if m[1] != "" {
				names = append(names, m[1])
			} else {
				names = append(names, m[2])
			}
		}
	}
	if len(names) == 0 {
		s.leak(t.name, "aucun index utilisé pour %s : plan %q", WorkspaceColumn, plan)
		return
	}
	for _, n := range names {
		var leads bool
		err := s.e.admin.QueryRowContext(s.ctx, `SELECT COALESCE(i.indkey[0] = (SELECT a.attnum FROM pg_attribute a
			WHERE a.attrelid = i.indrelid AND a.attname = 'workspace_id'), false)
			FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = $1`, n).Scan(&leads)
		if err != nil || !leads {
			s.leak(t.name, "la requête sur %s utilise l'index %s, qui ne commence pas par lui (err=%v)", WorkspaceColumn, n, err)
		}
	}
}

// runSuite parcourt tout le catalogue : aucune table n'est sautée.
func runSuite(ctx context.Context, e *env) (*suite, error) {
	s, err := newSuite(ctx, e)
	if err != nil {
		return nil, err
	}
	defer s.close()
	for _, t := range s.all {
		s.audit(t)
	}
	rowsA := s.fill()
	for _, t := range s.all {
		row, ok := rowsA[t.name]
		if !ok {
			continue
		}
		s.probe(t, row)
		s.indexProbe(t)
	}
	return s, nil
}

// ---------------------------------------------------------------- tests

func TestSharedSchema_EveryTableResistsCrossWorkspaceGestures(t *testing.T) {
	e := newSharedBase(t)
	s, err := runSuite(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	if s.tables == 0 {
		t.Fatal("aucune table trouvée dans le catalogue")
	}
	// Exception nommée : veridian_migrations (registre commun) n'est pas dans le catalogue traité.
	t.Logf("tables couvertes : %d (exception nommée : %s)", s.tables, LedgerTable)
	for _, v := range s.structure {
		t.Errorf("structure : %s", v)
	}
	for _, v := range s.leaks {
		t.Errorf("fuite ou témoin : %s", v)
	}
}

func TestSharedSchema_ConstraintAndIndexNamesKept(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if err := database.InitializeWorkspaceDatabase(e.owner); err != nil {
		t.Fatal(err)
	}
	if err := veridianmig.ApplyToNewWorkspace(e.owner, platformID); err != nil {
		t.Fatal(err)
	}
	before, err := objectNames(ctx, e.owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Transform(ctx, e.owner); err != nil {
		t.Fatal(err)
	}
	after, err := objectNames(ctx, e.owner)
	if err != nil {
		t.Fatal(err)
	}
	set := map[string]bool{}
	for _, n := range after {
		set[n] = true
	}
	for _, n := range before {
		if !set[n] {
			t.Errorf("nom disparu après transformation : %s", n)
		}
	}
	t.Logf("noms de contraintes, clés étrangères et index conservés : %d", len(before))
}

func objectNames(ctx context.Context, db *sql.DB) ([]string, error) {
	return textList(ctx, db, `SELECT 'con ' || cl.relname || '.' || con.conname FROM pg_constraint con
		JOIN pg_class cl ON cl.oid = con.conrelid JOIN pg_namespace n ON n.oid = cl.relnamespace
		WHERE n.nspname = 'public' AND con.contype IN ('p', 'u', 'f') AND con.conparentid = 0
		UNION ALL
		SELECT 'idx ' || ic.relname FROM pg_index i JOIN pg_class ic ON ic.oid = i.indexrelid
		JOIN pg_class cl ON cl.oid = i.indrelid JOIN pg_namespace n ON n.oid = cl.relnamespace
		WHERE n.nspname = 'public' AND NOT EXISTS (SELECT 1 FROM pg_inherits h WHERE h.inhrelid = i.indexrelid)`)
}

// catalogSnapshot : une empreinte par objet de DDL (xmin et valeurs). pg_class n'y figure que pour ses
// drapeaux RLS : son xmin bouge avec ANALYZE, qui n'est pas du DDL.
func catalogSnapshot(ctx context.Context, db *sql.DB) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT 'attr ' || c.relname || '.' || a.attname, a.xmin::text || '/' || a.attnotnull::text
		FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND a.attnum > 0 AND NOT a.attisdropped
		UNION ALL
		SELECT 'def ' || c.relname || '.' || a.attname, d.xmin::text || '/' || pg_get_expr(d.adbin, d.adrelid)
		FROM pg_attrdef d JOIN pg_class c ON c.oid = d.adrelid JOIN pg_attribute a ON a.attrelid = d.adrelid AND a.attnum = d.adnum
		JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public'
		UNION ALL
		SELECT 'pol ' || c.relname || '.' || p.polname, p.xmin::text
		FROM pg_policy p JOIN pg_class c ON c.oid = p.polrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		UNION ALL
		SELECT 'con ' || c.relname || '.' || con.conname, con.xmin::text
		FROM pg_constraint con JOIN pg_class c ON c.oid = con.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		UNION ALL
		SELECT 'idx ' || ic.relname, i.xmin::text
		FROM pg_index i JOIN pg_class ic ON ic.oid = i.indexrelid JOIN pg_class c ON c.oid = i.indrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public'
		UNION ALL
		SELECT 'rls ' || c.relname, c.relrowsecurity::text || '/' || c.relforcerowsecurity::text
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// Second passage sur une base pleine : aucun DDL. Une table neuve est la seule touchée.
func TestTransform_ReplayOnFullBaseRunsNoDDL(t *testing.T) {
	ctx := context.Background()
	e := newSharedBase(t)
	s, err := newSuite(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	s.fill()
	if len(s.leaks) != 0 {
		t.Fatalf("remplissage : %v", s.leaks)
	}
	s.close()
	snap1, err := catalogSnapshot(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Transform(ctx, e.owner)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(rep.Constraints) + len(rep.Indexes) + len(rep.ForeignKeys) + len(rep.Policies); n != 0 {
		t.Errorf("second passage sur schéma conforme : %d action(s) : contraintes %v, index %v, clés %v, politiques %v",
			n, rep.Constraints, rep.Indexes, rep.ForeignKeys, rep.Policies)
	}
	snap2, err := catalogSnapshot(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	if diff := diffSnapshots(snap1, snap2); len(diff) != 0 {
		t.Errorf("DDL au second passage : %v", diff)
	}
	execOwner(t, e, `CREATE TABLE public.veridian_late (id text PRIMARY KEY)`)
	if _, err := Transform(ctx, e.owner); err != nil {
		t.Fatal(err)
	}
	snap3, err := catalogSnapshot(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diffSnapshots(snap2, snap3) {
		if !strings.Contains(d, "veridian_late") {
			t.Errorf("objet touché hors de la table neuve : %s", d)
		}
	}
	if _, ok := snap3["rls veridian_late"]; !ok {
		t.Error("la table neuve n'a pas été transformée")
	}
}

func diffSnapshots(a, b map[string]string) []string {
	var out []string
	for k, v := range a {
		if b[k] != v {
			out = append(out, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// Effacement d'un espace : toutes les tables, l'autre espace intact, rejouable, sans ligne restante.
func TestDelete_ClearsOneWorkspaceOnly(t *testing.T) {
	ctx := context.Background()
	e := newSharedBase(t)
	s, err := newSuite(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	s.fill()
	if len(s.leaks) != 0 {
		t.Fatalf("remplissage : %v", s.leaks)
	}
	beforeB := map[string]int64{}
	for _, tb := range s.all {
		tr, err := s.truth(tb)
		if err != nil {
			t.Fatalf("%s : %v", tb.name, err)
		}
		if tr[0] < 1 || tr[1] < 1 {
			t.Errorf("%s : remplissage incomplet (A=%d, B=%d)", tb.name, tr[0], tr[1])
		}
		beforeB[tb.name] = tr[1]
	}
	door := s.door(e.appPool, "app|"+wsA, wsA)
	n, err := Delete(ctx, door, wsA)
	if err != nil {
		t.Fatalf("Delete : %v", err)
	}
	if n < 1 {
		t.Fatal("Delete n'a rien effacé")
	}
	for _, tb := range s.all {
		tr, err := s.truth(tb)
		if err != nil {
			t.Fatalf("%s : %v", tb.name, err)
		}
		if tr[0] != 0 {
			t.Errorf("%s : %d ligne(s) restante(s) chez l'espace effacé", tb.name, tr[0])
		}
		if tr[1] != beforeB[tb.name] {
			t.Errorf("%s : espace B touché, %d ligne(s) au lieu de %d", tb.name, tr[1], beforeB[tb.name])
		}
	}
	if n2, err := Delete(ctx, door, wsA); err != nil || n2 != 0 {
		t.Errorf("second Delete : %d ligne(s), err %v (attendu 0)", n2, err)
	}
	if _, err := Delete(ctx, door, wsB); err == nil {
		t.Error("Delete accepte une porte qui n'est pas celle de l'espace visé")
	}
	t.Logf("lignes effacées : %d, tables : %d", n, len(s.all))
}

func TestGrantAppRole_RefusesPrivilegedRoles(t *testing.T) {
	ctx := context.Background()
	e := newSharedBase(t)
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	for _, attrs := range []string{"SUPERUSER", "BYPASSRLS"} {
		role := "ws_bad_" + attrs + "_" + suffix
		if _, err := e.admin.Exec(`CREATE ROLE ` + pq.QuoteIdentifier(role) + ` LOGIN ` + attrs); err != nil {
			t.Fatal(err)
		}
		r := role
		t.Cleanup(func() { _, _ = e.admin.Exec(`DROP ROLE IF EXISTS ` + pq.QuoteIdentifier(r)) })
		if err := GrantAppRole(ctx, e.owner, role); err == nil {
			t.Errorf("rôle %s accepté", attrs)
		}
	}
	if err := GrantAppRole(ctx, e.owner, e.ownerRole); err == nil {
		t.Error("le propriétaire des tables accepté comme rôle applicatif")
	}
}

// ---------------------------------------------------------------- sabotages : le test doit rougir

func assertCaught(t *testing.T, s *suite, table string) {
	t.Helper()
	var hits []string
	for _, v := range append(append([]string{}, s.leaks...), s.structure...) {
		if strings.HasPrefix(v, table+" :") {
			hits = append(hits, v)
		}
	}
	if len(hits) == 0 {
		t.Fatalf("sabotage NON DÉTECTÉE sur %s", table)
	}
	t.Logf("sabotage détectée sur %s : %d violation(s), ex. %q", table, len(hits), hits[0])
}

func TestSabotage_PolicyRemoved(t *testing.T) {
	e := newSharedBase(t)
	execOwner(t, e, `DROP POLICY `+PolicyName+` ON public.contacts`)
	s, err := runSuite(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	assertCaught(t, s, "contacts")
}

func TestSabotage_ForceRemoved(t *testing.T) {
	e := newSharedBase(t)
	execOwner(t, e, `ALTER TABLE public.contacts NO FORCE ROW LEVEL SECURITY`)
	s, err := runSuite(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	assertCaught(t, s, "contacts")
}

func TestSabotage_WithCheckTrue(t *testing.T) {
	e := newSharedBase(t)
	expr := WorkspaceColumn + " = NULLIF(current_setting('" + SettingName + "', true), '')"
	execOwner(t, e, `DROP POLICY `+PolicyName+` ON public.contacts`)
	execOwner(t, e, `CREATE POLICY `+PolicyName+` ON public.contacts USING (`+expr+`) WITH CHECK (true)`)
	s, err := runSuite(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	assertCaught(t, s, "contacts")
}

// Oubli réel de WITH CHECK : PostgreSQL reprend USING pour les écritures, donc aucune fuite de
// données. Seule l'audit structurelle le voit ; on le vérifie.
func TestSabotage_WithCheckOmitted(t *testing.T) {
	e := newSharedBase(t)
	expr := WorkspaceColumn + " = NULLIF(current_setting('" + SettingName + "', true), '')"
	execOwner(t, e, `DROP POLICY `+PolicyName+` ON public.contacts`)
	execOwner(t, e, `CREATE POLICY `+PolicyName+` ON public.contacts USING (`+expr+`)`)
	s, err := runSuite(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.leaks) != 0 {
		t.Errorf("sans WITH CHECK, une fuite inattendue : %v", s.leaks)
	}
	if len(s.structure) == 0 {
		t.Error("sans WITH CHECK, l'audit structurelle ne l'a pas vu")
	}
	t.Logf("WITH CHECK omis : fuites %d, audit structurelle %d", len(s.leaks), len(s.structure))
}

func TestSabotage_UntransformedTable(t *testing.T) {
	e := newSharedBase(t)
	execOwner(t, e, `CREATE TABLE public.sabotage_plain (id text PRIMARY KEY, note text)`)
	if err := GrantAppRole(context.Background(), e.owner, e.appRole); err != nil {
		t.Fatal(err)
	}
	s, err := runSuite(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	assertCaught(t, s, "sabotage_plain")
}

func TestSabotage_AppRoleBypassRLS(t *testing.T) {
	e := newSharedBase(t)
	if _, err := e.admin.Exec(`ALTER ROLE ` + pq.QuoteIdentifier(e.appRole) + ` BYPASSRLS`); err != nil {
		t.Fatal(err)
	}
	if err := GrantAppRole(context.Background(), e.owner, e.appRole); err == nil {
		t.Error("GrantAppRole accepte un rôle BYPASSRLS")
	}
	s, err := runSuite(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	assertCaught(t, s, "contacts")
}

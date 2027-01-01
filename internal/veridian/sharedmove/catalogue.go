// Package sharedmove déplace un espace client entre une base dédiée et la base partagée de Mail (fiche 128, lot E) :
// exporter, restaurer, comparer par clé, et l'enchaînement sûr `deplacer`.
//
// Rien n'est codé en dur par table : la liste des tables, leurs colonnes, leurs clés et l'ordre parents-avant-enfants
// sont LUS AU CATALOGUE PostgreSQL. Une table ajoutée par une migration est donc exportée, restaurée et comparée sans
// changer ce paquet. Une table que le jeu de test ne sait pas remplir fait échouer le test (voir fixture_test.go).
package sharedmove

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/lib/pq"
)

// Querier : une base, un pool d'espace ou une transaction.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

const (
	// WorkspaceColumn isole un espace dans la base partagée. Absente d'une base dédiée.
	WorkspaceColumn = "workspace_id"
	// LedgerTable : registre des migrations. Commun à la base, hors de tout espace : jamais exporté ni comparé.
	LedgerTable = "veridian_migrations"
	// SharedOnlyTable : n'existe que dans la base partagée (une ligne par automation active). Elle est reconstruite
	// par le déplacement à partir des automations, pas copiée : exclue de l'export, de la restauration et de la comparaison.
	SharedOnlyTable = "veridian_automation_declencheur"
)

// Column : une colonne copiée. Serial = valeur par défaut nextval() ou identité : à la restauration, la base attribue
// une valeur neuve (voir restaurer.go, « curseurs »).
type Column struct {
	Name    string
	Type    string
	Serial  bool // valeur par défaut nextval() ou identité
	NotNull bool
}

// FK : une clé étrangère de la table vers une autre (colonnes dans l'ordre).
type FK struct {
	Cols      []string
	Parent    string
	ParentCol []string
}

// Table : ce que le catalogue dit d'une table d'espace.
type Table struct {
	Name    string
	Columns []Column // sans workspace_id, sans colonnes générées
	PK      []string // clé primaire, dans l'ordre de la contrainte
	HasWS   bool     // porte workspace_id (base partagée)
	FKs     []FK
}

// Renumbered : les colonnes que la restauration laisse à la base (séquences).
func (t Table) Renumbered() []string {
	var out []string
	for _, c := range t.Columns {
		if c.Serial {
			out = append(out, c.Name)
		}
	}
	return out
}

// Key : la clé de comparaison, sans les colonnes renumérotées (elles ne sont pas une identité, voir comparer.go).
func (t Table) Key() []string {
	var out []string
	for _, k := range t.PK {
		if !t.isSerial(k) {
			out = append(out, k)
		}
	}
	if len(out) != len(t.PK) {
		// Une clé qui contient une séquence n'a plus d'identité stable : la comparaison passe alors par le contenu.
		return nil
	}
	return out
}

func (t Table) isSerial(col string) bool {
	for _, c := range t.Columns {
		if c.Name == col {
			return c.Serial
		}
	}
	return false
}

// Copied : les colonnes écrites à la restauration (sans les renumérotées).
func (t Table) Copied() []Column {
	var out []Column
	for _, c := range t.Columns {
		if !c.Serial {
			out = append(out, c)
		}
	}
	return out
}

// ErrCycle : des clés étrangères bouclent, aucun ordre parents-avant-enfants n'existe.
var ErrCycle = errors.New("sharedmove : cycle de clés étrangères, ordre de copie introuvable")

// Catalogue lit les tables ordinaires et partitionnées du schéma public (partitions exclues : leur parent les porte),
// avec leurs colonnes, clés et dépendances, et les rend dans l'ordre parents-avant-enfants.
func Catalogue(ctx context.Context, q Querier) ([]Table, error) {
	rels, err := relations(ctx, q, `SELECT c.oid::bigint, c.relname::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND NOT c.relispartition AND c.relname <> $1
		ORDER BY c.relname`, LedgerTable)
	if err != nil {
		return nil, err
	}
	var tables []Table
	byName := map[string]int{}
	for _, r := range rels {
		if Excluded(r.name) {
			continue
		}
		oid := r.oid
		t := Table{Name: r.name}
		cols, err := rowsOf(ctx, q, `SELECT a.attname::text, format_type(a.atttypid, a.atttypmod), COALESCE(pg_get_expr(d.adbin, d.adrelid), ''),
			a.attidentity::text, a.attgenerated::text, a.attnotnull::text
			FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
			WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum`, oid)
		if err != nil {
			return nil, fmt.Errorf("%s : colonnes : %w", r.name, err)
		}
		for _, c := range cols {
			name, typ, def, ident, gen := c[0], c[1], c[2], c[3], c[4]
			notNull := c[5] == "true"
			switch {
			case name == WorkspaceColumn:
				t.HasWS = true
			case gen != "":
				// colonne générée : la base la calcule, on ne l'écrit pas
			default:
				t.Columns = append(t.Columns, Column{Name: name, Type: typ, NotNull: notNull, Serial: strings.HasPrefix(def, "nextval(") || ident != ""})
			}
		}
		pk, err := scan1(ctx, q, `SELECT a.attname::text FROM pg_constraint con
			CROSS JOIN LATERAL unnest(con.conkey) WITH ORDINALITY AS k(n, o)
			JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.n
			WHERE con.conrelid = $1 AND con.contype = 'p' ORDER BY k.o`, oid)
		if err != nil {
			return nil, fmt.Errorf("%s : clé : %w", r.name, err)
		}
		t.PK = pk
		fks, err := rowsOf(ctx, q, `SELECT cf.relname::text,
			ARRAY(SELECT a.attname::text FROM unnest(con.conkey) WITH ORDINALITY k(n, o)
				JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.n ORDER BY k.o),
			ARRAY(SELECT a.attname::text FROM unnest(con.confkey) WITH ORDINALITY k(n, o)
				JOIN pg_attribute a ON a.attrelid = con.confrelid AND a.attnum = k.n ORDER BY k.o)
			FROM pg_constraint con JOIN pg_class cf ON cf.oid = con.confrelid
			WHERE con.conrelid = $1 AND con.contype = 'f' ORDER BY con.conname`, oid)
		if err != nil {
			return nil, fmt.Errorf("%s : clés étrangères : %w", r.name, err)
		}
		for _, f := range fks {
			if f[0] == LedgerTable {
				continue
			}
			t.FKs = append(t.FKs, FK{Parent: f[0], Cols: parseArray(f[1]), ParentCol: parseArray(f[2])})
		}
		byName[t.Name] = len(tables)
		tables = append(tables, t)
	}
	return order(tables, byName)
}

// order range les tables : un parent passe avant ses enfants ; à égalité, par nom. Les dépendances hors de la liste
// (table exclue) sont ignorées ; un cycle est une erreur.
func order(tables []Table, byName map[string]int) ([]Table, error) {
	done := map[string]bool{}
	var out []Table
	for len(out) < len(tables) {
		var ready []int
		for i, t := range tables {
			if done[t.Name] {
				continue
			}
			ok := true
			for _, f := range t.FKs {
				if _, in := byName[f.Parent]; in && f.Parent != t.Name && !done[f.Parent] {
					ok = false
					break
				}
			}
			if ok {
				ready = append(ready, i)
			}
		}
		if len(ready) == 0 {
			return nil, ErrCycle
		}
		sort.Slice(ready, func(a, b int) bool { return tables[ready[a]].Name < tables[ready[b]].Name })
		for _, i := range ready {
			done[tables[i].Name] = true
			out = append(out, tables[i])
		}
	}
	return out, nil
}

// Excluded : tables que le déplacement ne copie jamais (registre, table reconstruite).
func Excluded(name string) bool { return name == LedgerTable || name == SharedOnlyTable }

// rowsOf lit une requête et rend ses lignes en texte (chaque valeur NULL = "" avec nul). Les lignes sont fermées
// avant le retour : une connexion ne sert qu'à une requête à la fois.
func rowsOf(ctx context.Context, q Querier, query string, args ...any) ([][]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out [][]string
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make([]string, len(cols))
		for i, v := range vals {
			row[i] = v.String
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func scan1(ctx context.Context, q Querier, query string, args ...any) ([]string, error) {
	rows, err := rowsOf(ctx, q, query, args...)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r[0])
	}
	return out, nil
}

// relation : une table du catalogue, avec son oid.
type relation struct {
	oid  int64
	name string
}

func relations(ctx context.Context, q Querier, query string, args ...any) ([]relation, error) {
	rows, err := rowsOf(ctx, q, query, args...)
	if err != nil {
		return nil, err
	}
	out := make([]relation, 0, len(rows))
	for _, r := range rows {
		var oid int64
		if _, err := fmt.Sscan(r[0], &oid); err != nil {
			return nil, err
		}
		out = append(out, relation{oid, r[1]})
	}
	return out, nil
}

// parseArray lit un tableau texte PostgreSQL de noms d'identifiants (pq le rend sous la forme {a,b}).
func parseArray(s string) []string {
	var arr pq.StringArray
	if err := arr.Scan(s); err != nil {
		return nil
	}
	return arr
}

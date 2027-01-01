package sharedmove

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/lib/pq"
)

// Source : d'où vient l'espace exporté.
type Source string

const (
	// SourceDediee : une base d'espace à lui. Aucune colonne workspace_id.
	SourceDediee Source = "dediee"
	// SourcePartagee : la base partagée, filtrée sur l'espace (RLS et clause WHERE).
	SourcePartagee Source = "partagee"
)

// Exporter écrit tout l'espace ws dans w, au format sharedmove/1.
//
// Une SEULE transaction REPEATABLE READ en lecture seule : toutes les tables voient le même instantané, même si Mail
// écrit pendant l'export. Le déplacement gèle l'espace avant (voir deplacer.go) ; sans gel, l'export reste cohérent
// mais ne contient que l'état à l'instant de l'instantané.
func Exporter(ctx context.Context, db *sql.DB, ws string, src Source, w io.Writer) (Manifest, error) {
	return exporter(ctx, db, ws, src, w, nil)
}

// ExporterVersion : comme Exporter, mais la version du schéma est celle donnée. Sert quand la source ne lit pas le registre
// (le rôle de déplacement n'y a pas accès) : la version vient du propriétaire, et c'est la même base.
func ExporterVersion(ctx context.Context, db *sql.DB, ws string, src Source, w io.Writer, version int64) (Manifest, error) {
	return exporter(ctx, db, ws, src, w, &version)
}

func exporter(ctx context.Context, db *sql.DB, ws string, src Source, w io.Writer, version *int64) (Manifest, error) {
	if ws == "" {
		return Manifest{}, errors.New("export : identifiant d'espace vide")
	}
	var out Manifest
	err := avecEspace(ctx, db, ws, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(tx *sql.Tx) error {
		var e error
		out, e = exporterDans(ctx, tx, ws, src, w, version)
		return e
	})
	return out, err
}

// exporterDans : le corps de l'export, dans la transaction de l'espace (lecture cohérente, REPEATABLE READ).
func exporterDans(ctx context.Context, tx *sql.Tx, ws string, src Source, w io.Writer, version *int64) (Manifest, error) {
	var m Manifest
	// Délai propre à la lecture : le voisin pose ses propres délais sur les connexions partagées.
	if _, err := tx.ExecContext(ctx, `SET LOCAL statement_timeout = '30min'`); err != nil {
		return m, fmt.Errorf("export : délai : %w", err)
	}
	for _, s := range reglages {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return m, fmt.Errorf("export : réglage : %w", err)
		}
	}
	var v int64
	if version != nil {
		v = *version
	} else {
		var err error
		if v, err = schemaVersion(ctx, tx); err != nil {
			return m, err
		}
	}
	tables, err := Catalogue(ctx, tx)
	if err != nil {
		return m, fmt.Errorf("export : catalogue : %w", err)
	}
	bw := bufio.NewWriterSize(w, 1<<20)
	enc := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = bw.Write(append(b, '\n'))
		return err
	}
	m = Manifest{T: "manifeste", Format: Format, Espace: ws, Source: string(src), Version: v}
	if err := enc(entete{T: "entete", Format: Format, Espace: ws, Source: string(src), Version: v, Date: now()}); err != nil {
		return m, err
	}
	for _, t := range tables {
		if src == SourcePartagee && !t.HasWS {
			return m, fmt.Errorf("export : %s n'a pas %s dans la base partagée", t.Name, WorkspaceColumn)
		}
		if len(t.Columns) == 0 {
			return m, fmt.Errorf("export : %s n'a aucune colonne à copier", t.Name)
		}
		n, err := countLignes(ctx, tx, t, ws, src)
		if err != nil {
			return m, fmt.Errorf("export : %s : %w", t.Name, err)
		}
		decl := tableDecl{T: "table", Nom: t.Name, Cle: t.PK, Lignes: n}
		for _, c := range t.Columns {
			decl.Colonnes = append(decl.Colonnes, colDecl{Nom: c.Name, Type: c.Type, Serie: c.Serial})
		}
		if err := enc(decl); err != nil {
			return m, err
		}
		count, sum, err := ecrireLignes(ctx, tx, t, ws, src, bw)
		if err != nil {
			return m, fmt.Errorf("export : %s : %w", t.Name, err)
		}
		if count != n {
			return m, fmt.Errorf("export : %s : %d lignes comptées, %d lues dans le même instantané", t.Name, n, count)
		}
		if err := enc(finDecl{T: "fin", Table: t.Name, Lignes: count, Empreinte: sum}); err != nil {
			return m, err
		}
		m.Tables = append(m.Tables, ManifestTable{Nom: t.Name, Lignes: count, Empreinte: sum})
		m.Lignes += count
	}
	if err := enc(m); err != nil {
		return m, err
	}
	if err := bw.Flush(); err != nil {
		return m, err
	}
	return m, nil
}

// schemaVersion lit le numéro de la dernière migration Veridian. -1 : registre absent ou illisible pour ce rôle.
// Lu par has_table_privilege d'abord : une erreur SQL dans une transaction la rendrait inutilisable.
func schemaVersion(ctx context.Context, tx *sql.Tx) (int64, error) {
	var lisible bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('public.veridian_migrations') IS NOT NULL
		AND has_table_privilege('public.veridian_migrations', 'SELECT')`).Scan(&lisible); err != nil {
		return -1, fmt.Errorf("export : registre : %w", err)
	}
	if !lisible {
		return -1, nil
	}
	var v int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0)::bigint FROM veridian_migrations`).Scan(&v); err != nil {
		return -1, fmt.Errorf("export : version : %w", err)
	}
	return v, nil
}

func countLignes(ctx context.Context, q Querier, t Table, ws string, src Source) (int64, error) {
	query := `SELECT COUNT(*) FROM ` + quoteTable(t.Name)
	var args []any
	if src == SourcePartagee {
		query += ` WHERE ` + pq.QuoteIdentifier(WorkspaceColumn) + ` = $1`
		args = append(args, ws)
	}
	var n int64
	err := q.QueryRowContext(ctx, query, args...).Scan(&n)
	return n, err
}

// ecrireLignes écrit les lignes d'une table et rend leur nombre et leur empreinte.
func ecrireLignes(ctx context.Context, q Querier, t Table, ws string, src Source, bw *bufio.Writer) (int64, string, error) {
	cols := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		cols[i] = pq.QuoteIdentifier(c.Name) + "::text"
	}
	query := `SELECT ` + strings.Join(cols, ", ") + ` FROM ` + quoteTable(t.Name)
	var args []any
	if src == SourcePartagee {
		query += ` WHERE ` + pq.QuoteIdentifier(WorkspaceColumn) + ` = $1`
		args = append(args, ws)
	}
	if ord := orderBy(t); ord != "" {
		query += ` ORDER BY ` + ord
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, "", err
	}
	defer rows.Close()
	h := newHasher()
	var count int64
	vals := make([]*string, len(t.Columns))
	ptrs := make([]any, len(t.Columns))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return count, "", err
		}
		vb, err := jsonLigne(vals)
		if err != nil {
			return count, "", err
		}
		h.add(vb)
		if _, err := bw.WriteString(`{"t":"ligne","v":`); err != nil {
			return count, "", err
		}
		if _, err := bw.Write(vb); err != nil {
			return count, "", err
		}
		if _, err := bw.WriteString("}\n"); err != nil {
			return count, "", err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return count, "", err
	}
	return count, h.sum(), nil
}

// orderBy : la clé, dans un ordre qui ne dépend pas de la collation de la base (COLLATE "C" pour le texte).
func orderBy(t Table) string {
	var parts []string
	for _, k := range t.PK {
		typ := ""
		for _, c := range t.Columns {
			if c.Name == k {
				typ = c.Type
			}
		}
		p := pq.QuoteIdentifier(k)
		if isTexte(typ) {
			p += ` COLLATE "C"`
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, ", ")
}

// isTexte : un type texte scalaire (un tableau de texte n'a pas de collation).
func isTexte(typ string) bool {
	if strings.HasSuffix(typ, "[]") {
		return false
	}
	return strings.HasPrefix(typ, "text") || strings.HasPrefix(typ, "character") || strings.HasPrefix(typ, "name")
}

func quoteTable(name string) string {
	return pq.QuoteIdentifier("public") + "." + pq.QuoteIdentifier(name)
}

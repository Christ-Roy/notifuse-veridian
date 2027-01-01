package sharedmove

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// Le remplissage de test lit le catalogue : chaque table de l'espace reçoit des lignes, sans liste écrite à la main.
// Une colonne dont le type n'est pas géré ne se remplit pas : le test ÉCHOUE alors, et dit laquelle. C'est voulu : une
// table que le test ne sait pas remplir n'est pas une table qu'il prouve.

// valeurN : valeur de la ligne k d'une colonne. Les valeurs sont difficiles à dessein : NULL, chaîne vide, JSON, tableaux,
// bytea, dates avec fuseau, accents, apostrophes, guillemets, très long texte.
func valeurN(table string, c Column, k int, longue bool) (any, error) {
	typ := c.Type
	base := fmt.Sprintf("Élodie l'O'Brien \"é\" \\x ✓ %d", k)
	if strings.HasSuffix(c.Name, "fingerprint") {
		// empreinte SHA-256 en hexadécimal minuscule (CHECK ~ '^[0-9a-f]{64}$')
		return fmt.Sprintf("%064x", k+1), nil
	}
	switch {
	case strings.HasSuffix(typ, "[]"):
		// tableaux d'abord : « text[] » commence par « text » mais n'est pas un texte
		if isTexte(strings.TrimSuffix(typ, "[]")) {
			return fmt.Sprintf(`{"a b","c\"d",""%s}`, fmt.Sprintf(`,"%d"`, k)), nil
		}
		if strings.HasPrefix(typ, "integer") || strings.HasPrefix(typ, "bigint") || strings.HasPrefix(typ, "smallint") {
			return fmt.Sprintf("{%d,2}", k+1), nil
		}
	case isTexte(typ):
		if longue && k == 0 && strings.HasPrefix(typ, "text") && !strings.Contains(typ, "(") {
			// très long texte : 3 000 caractères, accents compris
			return strings.Repeat("aé'\"", 750) + fmt.Sprintf("#%d", k), nil
		}
		if n := longueur(typ); n > 0 {
			r := []rune(base)
			if len(r) > n {
				r = r[:n]
			}
			return string(r), nil
		}
		return base, nil
	case typ == "smallint" || typ == "integer" || typ == "bigint":
		return int64(100*k + 7), nil
	case strings.HasPrefix(typ, "numeric") || typ == "real" || typ == "double precision":
		return fmt.Sprintf("%d.5", 12+k), nil
	case typ == "boolean":
		return k%2 == 0, nil
	case typ == "timestamp with time zone":
		return fmt.Sprintf("2026-03-29 23:3%d:15.123456+02", k), nil
	case typ == "timestamp without time zone":
		return fmt.Sprintf("2026-03-29 23:3%d:15.5", k), nil
	case typ == "date":
		return "2026-03-29", nil
	case typ == "time without time zone":
		return "23:30:15.25", nil
	case typ == "interval":
		return "3 days 04:05:0" + fmt.Sprint(k), nil
	case typ == "json" || typ == "jsonb":
		return fmt.Sprintf(`{"cle":"é \"x\"","n":[1,2,null],"k":%d}`, k), nil
	case typ == "bytea":
		return fmt.Sprintf(`\xdeadbeef%02x`, k), nil
	case typ == "uuid":
		return fmt.Sprintf("8f1e2d3c-4b5a-4f6e-8d7c-0a1b2c3d4e%02x", k), nil
	case typ == "inet" || typ == "cidr":
		return fmt.Sprintf("10.0.0.%d", k+1), nil
	}
	return nil, fmt.Errorf("%s.%s : type %q non géré par le remplissage de test", table, c.Name, typ)
}

// longueur lit n dans varchar(n) ou character(n) ; 0 si illimité.
func longueur(typ string) int {
	i := strings.Index(typ, "(")
	if i < 0 {
		return 0
	}
	var n int
	if _, err := fmt.Sscanf(typ[i:], "(%d)", &n); err != nil {
		return 0
	}
	return n
}

// valeursAutorisees lit les contraintes CHECK de la table (pg_get_constraintdef) et rend, pour chaque colonne qu'une
// liste « ARRAY[...] » contraint, sa première valeur autorisée. Le remplissage prend cette valeur au lieu d'une valeur libre.
func valeursAutorisees(t *testing.T, q Querier, tb Table) map[string]string {
	t.Helper()
	rows, err := q.QueryContext(context.Background(), `SELECT pg_get_constraintdef(con.oid) FROM pg_constraint con
		WHERE con.contype = 'c' AND con.conrelid = $1::regclass`, quoteTable(tb.Name))
	require.NoError(t, err)
	var defs []string
	for rows.Next() {
		var d string
		require.NoError(t, rows.Scan(&d))
		defs = append(defs, d)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	out := map[string]string{}
	for _, d := range defs {
		// première valeur littérale de la contrainte : ARRAY['x', …], = 'x', IN ('x', …)
		j := strings.Index(d, "'")
		if j < 0 {
			continue
		}
		rest := d[j+1:]
		k := strings.Index(rest, "'")
		if k < 0 {
			continue
		}
		val := rest[:k]
		if val == "" {
			continue
		}
		for _, c := range tb.Columns {
			if _, dejaVu := out[c.Name]; !dejaVu && contientMot(d, c.Name) {
				out[c.Name] = val
			}
		}
	}
	return out
}

// contientMot : le nom apparaît dans la définition comme mot entier (« col », « col::text », « (col) »).
func contientMot(def, nom string) bool {
	for i := 0; ; {
		k := strings.Index(def[i:], nom)
		if k < 0 {
			return false
		}
		p := i + k
		avant := p == 0 || !isMot(def[p-1])
		apres := p+len(nom) >= len(def) || !isMot(def[p+len(nom)])
		if avant && apres {
			return true
		}
		i = p + len(nom)
	}
}

func isMot(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// remplir insère n lignes dans chaque table de q, parents d'abord. La ligne k d'un enfant référence la ligne k du
// parent. Une table qui porte workspace_id reçoit ws. Si `seulement` est donné, seules ces tables et leurs parents
// (fermeture par clés étrangères) sont remplies : un test qui n'a besoin que de quelques lignes ne dépend pas des 55
// tables. Toutes les erreurs sont rapportées (toutes les tables parcourues), puis le test échoue.
func remplir(t *testing.T, q Querier, ws string, n int, seulement ...string) map[string]int {
	t.Helper()
	ctx := context.Background()
	tables, err := Catalogue(ctx, q)
	require.NoError(t, err)
	require.NotEmpty(t, tables)
	voulues := fermeture(tables, seulement)
	vals := map[string][]map[string]any{}
	inseres := map[string]int{}
	var erreurs []string
	erreur := func(format string, args ...any) { erreurs = append(erreurs, fmt.Sprintf(format, args...)) }
	for _, tb := range tables {
		if voulues != nil && !voulues[tb.Name] {
			continue
		}
		autorisees := valeursAutorisees(t, q, tb)
		fkCol := map[string]FK{}
		for _, f := range tb.FKs {
			for _, c := range f.Cols {
				fkCol[c] = f
			}
		}
		for k := 0; k < n; k++ {
			names := []string{}
			args := []any{}
			row := map[string]any{}
			ligneOK := true
			for _, c := range tb.Columns {
				if c.Serial {
					continue
				}
				var v any
				if f, ok := fkCol[c.Name]; ok {
					parent, has := vals[f.Parent]
					if f.Parent == tb.Name || !has || len(parent) <= k {
						if c.NotNull {
							erreur("%s.%s : clé obligatoire vers %s, non remplie", tb.Name, c.Name, f.Parent)
							ligneOK = false
						}
						v = nil
					} else {
						v = parent[k][f.ParentCol[indexOf(f.Cols, c.Name)]]
					}
				} else if lit, ok := autorisees[c.Name]; ok && isTexte(c.Type) {
					v = lit // contrainte CHECK : une valeur autorisée
				} else if !c.NotNull && k == 1 && !contient(tb.PK, c.Name) {
					v = nil
				} else if !c.NotNull && k == 0 && isTexte(c.Type) && !contient(tb.PK, c.Name) {
					v = "" // chaîne vide, distincte de NULL
				} else {
					var err error
					v, err = valeurN(tb.Name, c, k, !contient(tb.PK, c.Name))
					if err != nil {
						erreur("%v", err)
						ligneOK = false
					}
				}
				row[c.Name] = v
				names = append(names, pq.QuoteIdentifier(c.Name))
				args = append(args, v)
			}
			if tb.HasWS {
				names = append(names, pq.QuoteIdentifier(WorkspaceColumn))
				args = append(args, ws)
			}
			if !ligneOK {
				continue
			}
			if len(names) == 0 {
				erreur("%s : aucune colonne à remplir", tb.Name)
				continue
			}
			ph := make([]string, len(args))
			for i := range ph {
				ph[i] = fmt.Sprintf("$%d", i+1)
			}
			query := "INSERT INTO " + quoteTable(tb.Name) + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(ph, ", ") + ")"
			// Insertion SANS déclencheurs, une transaction par ligne (comme la restauration) : sinon les déclencheurs
			// remplissent déjà les tables suivantes. Une ligne refusée est rapportée, et la table continue.
			var ex Querier = q
			var tx *sql.Tx
			if b, ok := q.(interface {
				BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
			}); ok {
				if tx, err = b.BeginTx(ctx, nil); err != nil {
					erreur("%s, ligne %d : %v", tb.Name, k, err)
					continue
				}
				if _, err := tx.ExecContext(ctx, `SET LOCAL session_replication_role = 'replica'`); err != nil {
					_ = tx.Rollback()
					erreur("%s, ligne %d : %v", tb.Name, k, err)
					continue
				}
				ex = tx
			}
			var echec error
			if serie := colonnesSerie(tb); len(serie) == 0 {
				_, echec = ex.ExecContext(ctx, query, args...)
			} else {
				back := make([]any, len(serie))
				ptrs := make([]any, len(serie))
				for i := range back {
					ptrs[i] = &back[i]
				}
				echec = ex.QueryRowContext(ctx, query+" RETURNING "+strings.Join(serie, ", "), args...).Scan(ptrs...)
				if echec == nil {
					for i, name := range nomsSerie(tb) {
						row[name] = back[i]
					}
				}
			}
			if echec != nil {
				if tx != nil {
					_ = tx.Rollback()
				}
				erreur("%s, ligne %d : %v", tb.Name, k, echec)
				continue
			}
			if tx != nil {
				if err := tx.Commit(); err != nil {
					erreur("%s, ligne %d, validation : %v", tb.Name, k, err)
					continue
				}
			}
			vals[tb.Name] = append(vals[tb.Name], row)
			inseres[tb.Name]++
		}
	}
	for _, e := range erreurs {
		t.Errorf("remplissage : %s", e)
	}
	if len(erreurs) > 0 {
		t.FailNow()
	}
	return inseres
}

// fermeture : les tables demandées et leurs parents par clés étrangères. nil si rien n'est demandé (toutes les tables).
func fermeture(tables []Table, demandees []string) map[string]bool {
	if len(demandees) == 0 {
		return nil
	}
	voulues := map[string]bool{}
	for _, d := range demandees {
		voulues[d] = true
	}
	for changed := true; changed; {
		changed = false
		for _, tb := range tables {
			if !voulues[tb.Name] {
				continue
			}
			for _, f := range tb.FKs {
				if !voulues[f.Parent] {
					voulues[f.Parent] = true
					changed = true
				}
			}
		}
	}
	return voulues
}

func colonnesSerie(tb Table) []string {
	var out []string
	for _, c := range tb.Columns {
		if c.Serial {
			out = append(out, pq.QuoteIdentifier(c.Name))
		}
	}
	return out
}

func nomsSerie(tb Table) []string {
	var out []string
	for _, c := range tb.Columns {
		if c.Serial {
			out = append(out, c.Name)
		}
	}
	return out
}

func indexOf(liste []string, s string) int {
	for i, v := range liste {
		if v == s {
			return i
		}
	}
	return -1
}

// compteurs : lignes par table d'un espace, lues par un rôle qui voit tout (superutilisateur, base partagée ou dédiée).
func compteurs(t *testing.T, db *sql.DB, ws string, shared bool) map[string]int64 {
	t.Helper()
	tables, err := Catalogue(context.Background(), db)
	require.NoError(t, err)
	out := map[string]int64{}
	for _, tb := range tables {
		query := "SELECT COUNT(*) FROM " + quoteTable(tb.Name)
		var args []any
		if shared && tb.HasWS {
			query += " WHERE " + pq.QuoteIdentifier(WorkspaceColumn) + " = $1"
			args = append(args, ws)
		}
		var n int64
		require.NoError(t, db.QueryRow(query, args...).Scan(&n), query)
		out[tb.Name] = n
	}
	return out
}

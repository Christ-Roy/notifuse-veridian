package sharedmove

import (
	"context"
	"fmt"
	"strings"

	"github.com/lib/pq"
)

// Orphelins compte, pour chaque clé étrangère de la base partagée, les lignes de l'espace ws qui pointent vers rien.
// session_replication_role = replica coupe AUSSI les contrôles de clés étrangères : la restauration ne les fait donc
// pas respecter. Ce contrôle les remplace : lu au catalogue, une requête par clé, toutes les lignes (pas d'échantillon).
// Rend une entrée par clé étrangère dont le décompte n'est pas nul, et le total.
func Orphelins(ctx context.Context, q Querier, ws string) (map[string]int64, int64, error) {
	tables, err := Catalogue(ctx, q)
	if err != nil {
		return nil, 0, err
	}
	out := map[string]int64{}
	var total int64
	for _, tb := range tables {
		// Table d'espace : les lignes de l'espace seulement. Table sans workspace_id (base dédiée) : toute la table,
		// qui ne porte qu'un espace.
		for _, f := range tb.FKs {
			n, err := orphelinsDe(ctx, q, ws, tb.Name, f, tb.HasWS)
			if err != nil {
				return nil, 0, fmt.Errorf("%s → %s : %w", tb.Name, f.Parent, err)
			}
			if n > 0 {
				out[fmt.Sprintf("%s(%s) → %s", tb.Name, strings.Join(f.Cols, ","), f.Parent)] = n
				total += n
			}
		}
	}
	return out, total, nil
}

// orphelinsDe : lignes enfant dont toutes les colonnes de clé sont remplies (MATCH SIMPLE) sans parent correspondant.
// workspace_id figure dans les colonnes de clé de la base partagée : le parent est donc forcément du même espace.
func orphelinsDe(ctx context.Context, q Querier, ws, child string, f FK, avecWS bool) (int64, error) {
	var conds, joins []string
	for i, c := range f.Cols {
		conds = append(conds, fmt.Sprintf("c.%s IS NOT NULL", pq.QuoteIdentifier(c)))
		joins = append(joins, fmt.Sprintf("p.%s = c.%s", pq.QuoteIdentifier(f.ParentCol[i]), pq.QuoteIdentifier(c)))
	}
	var n int64
	if !avecWS {
		query := `SELECT COUNT(*) FROM ` + quoteTable(child) + ` c WHERE ` + strings.Join(conds, " AND ") +
			` AND NOT EXISTS (SELECT 1 FROM ` + quoteTable(f.Parent) + ` p WHERE ` + strings.Join(joins, " AND ") + `)`
		err := q.QueryRowContext(ctx, query).Scan(&n)
		return n, err
	}
	query := `SELECT COUNT(*) FROM ` + quoteTable(child) + ` c WHERE c.` + pq.QuoteIdentifier(WorkspaceColumn) + ` = $1 AND ` +
		strings.Join(conds, " AND ") + ` AND NOT EXISTS (SELECT 1 FROM ` + quoteTable(f.Parent) + ` p WHERE ` + strings.Join(joins, " AND ") + `)`
	err := q.QueryRowContext(ctx, query, ws).Scan(&n)
	return n, err
}

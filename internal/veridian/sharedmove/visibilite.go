package sharedmove

import (
	"context"
	"database/sql"
	"fmt"
	"sort"

	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
	"github.com/lib/pq"
)

// verifierVisibilite : le propriétaire et la porte (rôle de déplacement) doivent voir le MÊME nombre de lignes, table par
// table, pour l'espace. Un écart, un espace à zéro ligne partout, ou un total qui ne fait pas `attendu` (si attendu ≥ 0)
// est un refus : une comparaison 0 contre 0 n'est jamais un succès (le propriétaire sous RLS forcée voit zéro ligne sans
// le contexte de l'espace, et ne le dirait pas).
func verifierVisibilite(ctx context.Context, prop *sql.DB, door *tenantdb.Pool, ws string, attendu int64) error {
	var tables []Table
	if err := avecProprietaire(ctx, prop, nil, func(tx *sql.Tx) error {
		var e error
		tables, e = Catalogue(ctx, tx)
		return e
	}); err != nil {
		return fmt.Errorf("visibilité : catalogue : %w", err)
	}
	var vue map[string]int64
	var total int64
	if err := avecEspace(ctx, prop, ws, nil, func(tx *sql.Tx) error {
		var e error
		vue, total, e = compterParTable(ctx, tx, ws, tables)
		return e
	}); err != nil {
		return fmt.Errorf("visibilité : propriétaire : %w", err)
	}
	porte, err := door.Workspace(ws)
	if err != nil {
		return fmt.Errorf("visibilité : porte : %w", err)
	}
	vuPorte, totalPorte, err := compterParTable(ctx, porte, ws, tables)
	if err != nil {
		return fmt.Errorf("visibilité : porte : %w", err)
	}
	return comparerVisibilite(ws, vue, vuPorte, total, totalPorte, attendu)
}

// comparerVisibilite : la décision pure. Une différence dans UNE table suffit à refuser ; zéro ligne partout aussi.
func comparerVisibilite(ws string, vue, porte map[string]int64, total, totalPorte, attendu int64) error {
	var noms []string
	for n := range vue {
		noms = append(noms, n)
	}
	for n := range porte {
		if _, ok := vue[n]; !ok {
			noms = append(noms, n)
		}
	}
	sort.Strings(noms)
	for _, n := range noms {
		if vue[n] != porte[n] {
			return fmt.Errorf("visibilité : %s : %d ligne(s) vues par le propriétaire, %d par la porte : refus", n, vue[n], porte[n])
		}
	}
	if total != totalPorte {
		return fmt.Errorf("visibilité : %d ligne(s) au total pour le propriétaire, %d pour la porte : refus", total, totalPorte)
	}
	if total == 0 {
		return fmt.Errorf("visibilité : espace %s à zéro ligne : refus, une comparaison vide n'est pas un succès", ws)
	}
	if attendu >= 0 && total != attendu {
		return fmt.Errorf("visibilité : %d ligne(s) vues, %d attendues : refus", total, attendu)
	}
	return nil
}

// compterParTable : les lignes de l'espace, table par table (tables d'espace seulement).
func compterParTable(ctx context.Context, q Querier, ws string, tables []Table) (map[string]int64, int64, error) {
	out := map[string]int64{}
	var total int64
	for _, t := range tables {
		if !t.HasWS || Excluded(t.Name) {
			continue
		}
		var n int64
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+quoteTable(t.Name)+` WHERE `+pq.QuoteIdentifier(WorkspaceColumn)+` = $1`, ws).Scan(&n); err != nil {
			return nil, 0, fmt.Errorf("%s : %w", t.Name, err)
		}
		out[t.Name] = n
		total += n
	}
	return out, total, nil
}

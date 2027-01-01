package sharedschema

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
)

// deleteBatch : lignes par DELETE, borne la transaction et le verrou de chaque lot.
const deleteBatch = 5000

// maxPasses borne les passes : un déclencheur AFTER DELETE qui réécrit dans une table déjà vidée
// est repris à la passe suivante, jusqu'à une passe sans ligne.
const maxPasses = 10

// Delete efface toutes les lignes de l'espace ws, table par table, enfants avant parents, par lots
// de deleteBatch lignes (ctid). db est la porte de l'espace (tenantdb.Pool.Workspace) : Delete refuse
// un contexte de session différent de ws, pour ne jamais effacer sans filtre de fait. Rejouable après
// une interruption : chaque lot est un autocommit, et un second appel ne trouve que le reste.
func Delete(ctx context.Context, db querier, ws string) (int64, error) {
	var cur string
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(current_setting('`+SettingName+`', true), '')`).Scan(&cur); err != nil {
		return 0, err
	}
	if cur != ws {
		return 0, fmt.Errorf("contexte d'espace %q posé, %q attendu : refus", cur, ws)
	}
	// Un espace gelé se supprime entièrement : sa ligne de gel part d'abord, sous le verrou exclusif de l'espace.
	if err := retirerGel(ctx, db, ws); err != nil {
		return 0, err
	}
	rels, err := listRelations(ctx, db)
	if err != nil {
		return 0, err
	}
	order, leaves, err := deletePlan(ctx, db, rels)
	if err != nil {
		return 0, err
	}
	var total int64
	for pass := 0; pass < maxPasses; pass++ {
		var passTotal int64
		for _, name := range order {
			for _, leaf := range leaves[name] {
				n, err := deleteLeaf(ctx, db, leaf, ws)
				if err != nil {
					return total, fmt.Errorf("%s : %w", leaf, err)
				}
				passTotal += n
			}
		}
		total += passTotal
		if passTotal == 0 {
			return total, nil
		}
	}
	return total, fmt.Errorf("effacement non convergé après %d passes", maxPasses)
}

func deleteLeaf(ctx context.Context, db querier, leaf, ws string) (int64, error) {
	var total int64
	for {
		res, err := db.ExecContext(ctx, `DELETE FROM `+qualified(leaf)+` WHERE ctid IN (SELECT ctid FROM `+
			qualified(leaf)+` WHERE `+WorkspaceColumn+` = $1 LIMIT `+fmt.Sprint(deleteBatch)+`)`, ws)
		if err != nil {
			return total, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += n
		if n == 0 {
			return total, nil
		}
	}
}

// deletePlan : ordre des relations (enfants avant parents, d'après les clés étrangères de premier
// niveau) et, pour chaque relation, les partitions feuilles à vider. Un cycle est rendu dans l'ordre
// des noms : son effacement échoue alors sur la clé, explicitement.
func deletePlan(ctx context.Context, db querier, rels []relation) ([]string, map[string][]string, error) {
	leaves := map[string][]string{}
	var names []string
	for _, r := range rels {
		if r.partition {
			continue
		}
		names = append(names, r.name)
		if r.kind == "p" {
			children, err := textList(ctx, db, `SELECT c.relname::text FROM pg_inherits h JOIN pg_class c ON c.oid = h.inhrelid
				WHERE h.inhparent = $1 ORDER BY c.relname`, r.oid)
			if err != nil {
				return nil, nil, err
			}
			leaves[r.name] = children
		} else {
			leaves[r.name] = []string{r.name}
		}
	}
	fks, err := foreignKeys(ctx, db)
	if err != nil {
		return nil, nil, err
	}
	// childCount[p] : nombre de tables qui référencent p et ne sont pas encore vidées.
	childCount := map[string]int{}
	parentsOf := map[string][]string{}
	for _, f := range fks {
		if f.child == f.parent {
			continue
		}
		childCount[f.parent]++
		parentsOf[f.child] = append(parentsOf[f.child], f.parent)
	}
	var order []string
	done := map[string]bool{}
	for len(order) < len(names) {
		var ready []string
		for _, n := range names {
			if !done[n] && childCount[n] == 0 {
				ready = append(ready, n)
			}
		}
		if len(ready) == 0 {
			// cycle : on prend les restes par nom, la clé le dira
			for _, n := range names {
				if !done[n] {
					ready = append(ready, n)
					break
				}
			}
		}
		sort.Strings(ready)
		n := ready[0]
		done[n] = true
		order = append(order, n)
		for _, p := range parentsOf[n] {
			childCount[p]--
		}
	}
	return order, leaves, nil
}

// retirerGel : retire la ligne de gel de l'espace s'il en a une. Le verrou exclusif de l'espace attend les écritures en
// cours ; il est pris dans la transaction de l'appelant, ou dans une transaction propre si on lui donne une base.
func retirerGel(ctx context.Context, db querier, ws string) error {
	var existe bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+GelTable+` WHERE workspace_id = $1)`, ws).Scan(&existe); err != nil {
		return err
	}
	if !existe {
		return nil
	}
	d, ok := db.(*sql.DB)
	if !ok {
		return retirerGelDans(ctx, db, ws)
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := retirerGelDans(ctx, tx, ws); err != nil {
		return err
	}
	return tx.Commit()
}

func retirerGelDans(ctx context.Context, db querier, ws string) error {
	if _, err := db.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('veridian_espace_gel:' || $1, 0))`, ws); err != nil {
		return fmt.Errorf("gel : verrou : %w", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM `+GelTable+` WHERE workspace_id = $1`, ws); err != nil {
		return fmt.Errorf("gel : retrait : %w", err)
	}
	return nil
}

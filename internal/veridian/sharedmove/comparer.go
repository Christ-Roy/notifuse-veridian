package sharedmove

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/lib/pq"
)

// Verdict : trois issues, trois codes de sortie. 0 identique, 1 différent, 2 non abouti (rien n'est jugé).
type Verdict int

const (
	Identique Verdict = 0
	Different Verdict = 1
	NonAbouti Verdict = 2
)

func (v Verdict) String() string {
	switch v {
	case Identique:
		return "identique"
	case Different:
		return "différent"
	}
	return "non abouti"
}

// Ecart : ce qui diffère dans une table. Compté sur TOUTES les lignes, jamais sur un échantillon ; les exemples ne
// servent qu'à lire.
type Ecart struct {
	Table       string
	Manquantes  int64 // dans la source, absentes de la destination
	EnTrop      int64 // dans la destination, absentes de la source
	Differentes int64 // même clé, une ou plusieurs colonnes différentes
	Exemples    []string
}

// Rapport : le verdict et le détail. Lignes = lignes lues côté source.
type Rapport struct {
	Verdict Verdict
	Tables  int
	Lignes  int64
	Ecarts  []Ecart
}

const exemplesMax = 5

// Comparer confronte la source (une base dédiée, ou la base partagée filtrée sur srcWS) à la destination (la base partagée,
// filtrée sur ws). Par clé primaire, toutes colonnes, toutes tables. Une table sans clé utilisable (clé contenant une
// séquence) est comparée par contenu, en multi-ensemble : une ligne identique compte pour une, peu importe son rang.
//
// Toutes les colonnes sont comparées, séquences comprises : les valeurs d'origine sont copiées telles quelles.
// Le workspace_id de la destination n'est pas comparé : il vaut ws partout.
func Comparer(ctx context.Context, src Querier, srcWS string, dst Querier, ws string) (Rapport, error) {
	rep := Rapport{Verdict: NonAbouti}
	if ws == "" {
		return rep, errors.New("comparaison : identifiant d'espace vide")
	}
	st, err := Catalogue(ctx, src)
	if err != nil {
		return rep, fmt.Errorf("comparaison : catalogue source : %w", err)
	}
	dt, err := Catalogue(ctx, dst)
	if err != nil {
		return rep, fmt.Errorf("comparaison : catalogue destination : %w", err)
	}
	if len(st) != len(dt) {
		return rep, fmt.Errorf("comparaison : %d tables à la source, %d à la destination : non abouti", len(st), len(dt))
	}
	dn := map[string]Table{}
	for _, t := range dt {
		dn[t.Name] = t
	}
	rep.Tables = len(st)
	for _, s := range st {
		d, ok := dn[s.Name]
		if !ok {
			return rep, fmt.Errorf("comparaison : %s absente de la destination : non abouti", s.Name)
		}
		colsSrc := s.Columns
		if !d.HasWS {
			colsSrc = sansWorkspace(s).Columns
		}
		if err := memesColonnesCol(colsSrc, d.Columns); err != nil {
			return rep, fmt.Errorf("comparaison : %s : %w : non abouti", s.Name, err)
		}
		if srcWS != "" && !s.HasWS {
			return rep, fmt.Errorf("comparaison : %s sans %s à la source : non abouti", s.Name, WorkspaceColumn)
		}
		cmp, dstWS := s, ws
		if !d.HasWS {
			// Destination dédiée : la table n'a pas workspace_id. On compare sans cette colonne, sans filtre d'espace à l'arrivée.
			cmp, dstWS = sansWorkspace(s), ""
		}
		ec, lignes, err := comparerTable(ctx, src, srcWS, cmp, dst, dstWS)
		if err != nil {
			return rep, fmt.Errorf("comparaison : %s : %w : non abouti", s.Name, err)
		}
		rep.Lignes += lignes
		if ec.Manquantes+ec.EnTrop+ec.Differentes > 0 {
			rep.Ecarts = append(rep.Ecarts, ec)
		}
	}
	rep.Verdict = Identique
	if len(rep.Ecarts) > 0 {
		rep.Verdict = Different
	}
	return rep, nil
}

// memesColonnesCol : mêmes noms et mêmes types, dans le même ordre (la copie ne réordonne rien).
func memesColonnesCol(a, b []Column) error {
	if len(a) != len(b) {
		return fmt.Errorf("%d colonnes copiables à la source, %d à la destination", len(a), len(b))
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Type != b[i].Type {
			return fmt.Errorf("colonne %s : source %q, destination %s %q", a[i].Name, a[i].Type, b[i].Name, b[i].Type)
		}
	}
	return nil
}

// empreinte d'une table lue : par clé (une empreinte de ligne par clé) ou sans clé (compte par empreinte).
type empreinte struct {
	lignes int64
	cles   map[string][32]byte
	multi  map[[32]byte]int64
}

func comparerTable(ctx context.Context, src Querier, srcWS string, s Table, dst Querier, ws string) (Ecart, int64, error) {
	ec := Ecart{Table: s.Name}
	cle := s.Key()
	keyed := cle != nil
	var valeurs []string
	for _, c := range s.Columns {
		if !contient(cle, c.Name) {
			valeurs = append(valeurs, c.Name)
		}
	}
	if !keyed {
		valeurs = nil
		for _, c := range s.Columns {
			valeurs = append(valeurs, c.Name)
		}
	}
	sd, err := lireEmpreinte(ctx, src, s.Name, srcWS != "", srcWS, cle, valeurs, keyed)
	if err != nil {
		return ec, 0, fmt.Errorf("lecture source : %w", err)
	}
	dd, err := lireEmpreinte(ctx, dst, s.Name, ws != "", ws, cle, valeurs, keyed)
	if err != nil {
		return ec, 0, fmt.Errorf("lecture destination : %w", err)
	}
	if keyed {
		for k, h := range sd.cles {
			hd, ok := dd.cles[k]
			switch {
			case !ok:
				ec.Manquantes++
				ajouter(&ec, "manquante, clé "+k)
			case hd != h:
				ec.Differentes++
				detail, err := colonnesDifferentes(ctx, src, srcWS, dst, ws, s, cle, valeurs, k)
				if err != nil {
					return ec, 0, err
				}
				ajouter(&ec, "différente, clé "+k+" : "+detail)
			}
		}
		for k := range dd.cles {
			if _, ok := sd.cles[k]; !ok {
				ec.EnTrop++
				ajouter(&ec, "en trop, clé "+k)
			}
		}
	} else {
		for h, n := range sd.multi {
			if m := dd.multi[h]; m < n {
				ec.Manquantes += n - m
				ajouter(&ec, fmt.Sprintf("%d ligne(s) au contenu absent de la destination", n-m))
			}
		}
		for h, m := range dd.multi {
			if n := sd.multi[h]; m > n {
				ec.EnTrop += m - n
				ajouter(&ec, fmt.Sprintf("%d ligne(s) en trop à la destination", m-n))
			}
		}
	}
	return ec, sd.lignes, nil
}

func ajouter(ec *Ecart, s string) {
	if len(ec.Exemples) < exemplesMax {
		ec.Exemples = append(ec.Exemples, s)
	}
}

// lireEmpreinte lit TOUTE la table (pas d'échantillon) et n'en garde qu'une empreinte par ligne.
func lireEmpreinte(ctx context.Context, q Querier, table string, filtre bool, ws string, cle, valeurs []string, keyed bool) (empreinte, error) {
	e := empreinte{cles: map[string][32]byte{}, multi: map[[32]byte]int64{}}
	cols := append(append([]string{}, cle...), valeurs...)
	sel := make([]string, len(cols))
	for i, c := range cols {
		sel[i] = pq.QuoteIdentifier(c) + "::text"
	}
	query := "SELECT " + strings.Join(sel, ", ") + " FROM " + quoteTable(table)
	var args []any
	if filtre {
		query += " WHERE " + pq.QuoteIdentifier(WorkspaceColumn) + " = $1"
		args = append(args, ws)
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return e, err
	}
	defer rows.Close()
	vals := make([]*string, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return e, err
		}
		e.lignes++
		if keyed {
			kb, err := json.Marshal(vals[:len(cle)])
			if err != nil {
				return e, err
			}
			hb, err := json.Marshal(vals[len(cle):])
			if err != nil {
				return e, err
			}
			k := string(kb)
			if _, dup := e.cles[k]; dup {
				return e, fmt.Errorf("clé en double %s : la clé primaire ne tient pas", k)
			}
			e.cles[k] = sha256.Sum256(hb)
			continue
		}
		all, err := json.Marshal(vals)
		if err != nil {
			return e, err
		}
		e.multi[sha256.Sum256(all)]++
	}
	return e, rows.Err()
}

// colonnesDifferentes nomme les colonnes qui diffèrent pour UNE ligne (lue des deux côtés), pour qu'un écart se lise.
func colonnesDifferentes(ctx context.Context, src Querier, srcWS string, dst Querier, ws string, t Table, cle, valeurs []string, k string) (string, error) {
	var cleVals []*string
	if err := json.Unmarshal([]byte(k), &cleVals); err != nil {
		return "", err
	}
	cols := append(append([]string{}, cle...), valeurs...)
	a, err := uneLigne(ctx, src, srcWS != "", srcWS, t.Name, cols, cle, cleVals)
	if err != nil {
		return "", err
	}
	b, err := uneLigne(ctx, dst, ws != "", ws, t.Name, cols, cle, cleVals)
	if err != nil {
		return "", err
	}
	var diff []string
	for i, c := range cols {
		if !sameText(a[i], b[i]) {
			diff = append(diff, fmt.Sprintf("%s [source=%s | destination=%s]", c, montrer(a[i]), montrer(b[i])))
		}
	}
	return "colonnes " + strings.Join(diff, ", "), nil
}

func uneLigne(ctx context.Context, q Querier, filtre bool, ws, table string, cols, cle []string, cleVals []*string) ([]*string, error) {
	sel := make([]string, len(cols))
	for i, c := range cols {
		sel[i] = pq.QuoteIdentifier(c) + "::text"
	}
	query := "SELECT " + strings.Join(sel, ", ") + " FROM " + quoteTable(table) + " WHERE TRUE"
	var args []any
	for i, c := range cle {
		args = append(args, cleVals[i])
		query += fmt.Sprintf(" AND %s::text IS NOT DISTINCT FROM $%d", pq.QuoteIdentifier(c), len(args))
	}
	if filtre {
		args = append(args, ws)
		query += fmt.Sprintf(" AND %s = $%d", pq.QuoteIdentifier(WorkspaceColumn), len(args))
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	vals := make([]*string, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if !rows.Next() {
		return nil, errors.New("ligne absente au moment du détail")
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	return vals, rows.Err()
}

func sameText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func contient(liste []string, s string) bool {
	for _, v := range liste {
		if v == s {
			return true
		}
	}
	return false
}

// montrer : une valeur pour un rapport, tronquée à 60 caractères.
func montrer(v *string) string {
	if v == nil {
		return "NULL"
	}
	r := []rune(*v)
	if len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return string(r)
}

// sansWorkspace : la table vue sans sa colonne d'espace (destination dédiée, ou comparaison de colonnes).
func sansWorkspace(t Table) Table {
	out := t
	out.HasWS = false
	out.Columns = nil
	for _, c := range t.Columns {
		if c.Name != WorkspaceColumn {
			out.Columns = append(out.Columns, c)
		}
	}
	return out
}

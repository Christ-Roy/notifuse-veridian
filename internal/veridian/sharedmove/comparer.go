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

// Renumerotee : une colonne à séquence, nommée. OrdreConserve : l'ordre relatif des lignes, trié par cette colonne,
// est le même à la source et à la destination (sans lui, un curseur relu ne voit plus le même fil).
type Renumerotee struct {
	Table         string
	Colonne       string
	OrdreConserve bool
}

// Rapport : le verdict et le détail. Lignes = lignes lues côté source. Renumerotees : la liste nommée des colonnes
// à séquence, colonne par colonne, avec le contrôle d'ordre.
type Rapport struct {
	Verdict      Verdict
	Tables       int
	Lignes       int64
	Ecarts       []Ecart
	Renumerotees []Renumerotee
}

const exemplesMax = 5

// Comparer confronte la source (une base dédiée, ou la base partagée filtrée sur srcWS) à la destination (la base partagée,
// filtrée sur ws). Par clé primaire, toutes colonnes, toutes tables. Une table sans clé utilisable (clé contenant une
// séquence) est comparée par contenu, en multi-ensemble : une ligne identique compte pour une, peu importe son rang.
//
// Les colonnes renumérotées (séquences) ne sont pas comparées : la base leur donne de nouvelles valeurs à l'arrivée.
// Le workspace_id de la destination n'est pas comparé non plus : il vaut ws partout.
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
		if err := memesColonnesCol(s.Copied(), d.Copied()); err != nil {
			return rep, fmt.Errorf("comparaison : %s : %w : non abouti", s.Name, err)
		}
		if !d.HasWS || (srcWS != "" && !s.HasWS) {
			return rep, fmt.Errorf("comparaison : %s sans %s : non abouti", s.Name, WorkspaceColumn)
		}
		ec, lignes, err := comparerTable(ctx, src, srcWS, s, dst, ws)
		if err != nil {
			return rep, fmt.Errorf("comparaison : %s : %w : non abouti", s.Name, err)
		}
		rep.Lignes += lignes
		if ec.Manquantes+ec.EnTrop+ec.Differentes > 0 {
			rep.Ecarts = append(rep.Ecarts, ec)
		}
		for _, col := range s.Renumbered() {
			ok, err := ordreConserve(ctx, src, srcWS, dst, ws, s, col)
			if err != nil {
				return rep, fmt.Errorf("comparaison : %s.%s : %w : non abouti", s.Name, col, err)
			}
			rep.Renumerotees = append(rep.Renumerotees, Renumerotee{Table: s.Name, Colonne: col, OrdreConserve: ok})
			if !ok {
				rep.Ecarts = append(rep.Ecarts, Ecart{Table: s.Name, Differentes: 1,
					Exemples: []string{"ordre relatif rompu sur " + s.Name + "." + col}})
			}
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
	for _, c := range s.Copied() {
		if !contient(cle, c.Name) {
			valeurs = append(valeurs, c.Name)
		}
	}
	if !keyed {
		valeurs = nil
		for _, c := range s.Copied() {
			valeurs = append(valeurs, c.Name)
		}
	}
	sd, err := lireEmpreinte(ctx, src, s.Name, srcWS != "", srcWS, cle, valeurs, keyed)
	if err != nil {
		return ec, 0, fmt.Errorf("lecture source : %w", err)
	}
	dd, err := lireEmpreinte(ctx, dst, s.Name, true, ws, cle, valeurs, keyed)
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
	b, err := uneLigne(ctx, dst, true, ws, t.Name, cols, cle, cleVals)
	if err != nil {
		return "", err
	}
	var diff []string
	for i, c := range cols {
		if !sameText(a[i], b[i]) {
			diff = append(diff, c)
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

// ordreConserve lit, de chaque côté, l'identité de chaque ligne triée par la colonne à séquence, et compare les deux
// suites. Identité = la clé, ou le contenu si la table n'a pas de clé utilisable. Toutes les lignes, pas d'échantillon.
func ordreConserve(ctx context.Context, src Querier, srcWS string, dst Querier, ws string, s Table, serie string) (bool, error) {
	ident := s.Key()
	if ident == nil {
		for _, c := range s.Copied() {
			ident = append(ident, c.Name)
		}
	}
	a, err := suiteParSerie(ctx, src, s.Name, srcWS != "", srcWS, ident, serie)
	if err != nil {
		return false, err
	}
	b, err := suiteParSerie(ctx, dst, s.Name, true, ws, ident, serie)
	if err != nil {
		return false, err
	}
	if len(a) != len(b) {
		return false, nil
	}
	for i := range a {
		if a[i] != b[i] {
			return false, nil
		}
	}
	return true, nil
}

func suiteParSerie(ctx context.Context, q Querier, table string, filtre bool, ws string, ident []string, serie string) ([][32]byte, error) {
	sel := make([]string, len(ident))
	for i, c := range ident {
		sel[i] = pq.QuoteIdentifier(c) + "::text"
	}
	query := "SELECT " + strings.Join(sel, ", ") + " FROM " + quoteTable(table)
	var args []any
	if filtre {
		query += " WHERE " + pq.QuoteIdentifier(WorkspaceColumn) + " = $1"
		args = append(args, ws)
	}
	query += " ORDER BY " + pq.QuoteIdentifier(serie)
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	vals := make([]*string, len(ident))
	ptrs := make([]any, len(ident))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	var out [][32]byte
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		b, err := json.Marshal(vals)
		if err != nil {
			return nil, err
		}
		out = append(out, sha256.Sum256(b))
	}
	return out, rows.Err()
}

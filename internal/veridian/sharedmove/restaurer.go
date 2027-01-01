package sharedmove

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/lib/pq"
)

// Options de la restauration.
type Options struct {
	// Reprendre : une restauration coupée reprend. Une table déjà complète (son nombre de lignes = celui de l'archive)
	// est sautée après lecture de son empreinte ; une table vide est refaite. Une table partielle est refusée.
	Reprendre bool
	// Version : version du schéma de la base d'arrivée. Doit être égale à celle de l'archive (-1 : inconnue, refus).
	Version int64
	// Ecriture : connexion du rôle de déplacement (SET ON PARAMETER session_replication_role, RLS limitée à son espace) qui
	// écrit les lignes d'une restauration dans la PARTAGÉE. Sans elle, le propriétaire (qui n'a pas SET) sert. Le propriétaire
	// ne reçoit pas ce droit : le rôle qui sert les clients et le propriétaire restent sans lui.
	Ecriture *sql.DB
	// Dediee : la base d'arrivée est une base dédiée. Ses tables sans workspace_id reçoivent les lignes sans cette colonne
	// (la partagée l'ajoute à toutes les tables) ; une table dédiée doit être vide, sans compte par espace.
	Dediee bool
}

// Reprise : le bilan d'une table restaurée. Maxima : la plus grande valeur importée de chaque colonne à séquence.
type Reprise struct {
	Table     string
	Lignes    int64
	Empreinte string
	Sautee    bool
	Maxima    map[string]int64
}

// Bilan : ce qu'une restauration a fait, table par table, après vérification du manifeste.
type Bilan struct {
	Tables   []Reprise
	Lignes   int64
	Manifest Manifest
}

// maxParams : limite de paramètres d'une requête PostgreSQL (65 535), avec marge.
const maxParams = 60000

// Restaurer écrit l'archive dans l'espace ws de la base partagée, par pool (porte de l'espace, rôle de déplacement).
//
// Un ordre par table, parents d'abord (l'archive l'écrit dans cet ordre). Chaque table est UNE transaction : une coupure
// au milieu annule la table entière, donc une reprise ne peut jamais trouver une table à moitié écrite. Dans la
// transaction, Suppression pose session_replication_role = replica : les déclencheurs ordinaires ne tirent pas, donc
// aucun événement, aucun webhook, aucune inscription à une séquence ne naît de la copie (voir la fiche 128).
//
// Colonnes à séquence : la VALEUR D'ORIGINE est insérée telle quelle (le curseur d'un consommateur reste valable, et
// deux espaces peuvent porter le même numéro : la clé unique commence par workspace_id). Après chaque table validée,
// la séquence commune est avancée au-delà de la plus grande valeur importée, sans jamais la reculer (avancer).
func Restaurer(ctx context.Context, pool *sql.DB, ws string, in io.Reader, opts Options) (Bilan, error) {
	var bilan Bilan
	ecriture := pool // le propriétaire, sauf si le rôle de déplacement écrit (opts.Ecriture)
	if opts.Ecriture != nil {
		ecriture = opts.Ecriture
	}
	br := bufio.NewReaderSize(in, 1<<20)
	line, err := lireLigne(br)
	if err != nil {
		return bilan, err
	}
	var e entete
	if err := json.Unmarshal(line, &e); err != nil || e.T != "entete" || e.Format != Format {
		return bilan, fmt.Errorf("%w : en-tête", ErrArchive)
	}
	if e.Espace != ws {
		return bilan, fmt.Errorf("archive de l'espace %q, restauration vers %q : refus", e.Espace, ws)
	}
	if e.Version < 0 {
		return bilan, errors.New("version du schéma de l'archive inconnue : refus")
	}
	if opts.Version < 0 || opts.Version != e.Version {
		return bilan, fmt.Errorf("version du schéma : archive %d, base d'arrivée %d : refus", e.Version, opts.Version)
	}
	target, err := Catalogue(ctx, pool)
	if err != nil {
		return bilan, fmt.Errorf("restauration : catalogue d'arrivée : %w", err)
	}
	byName := map[string]Table{}
	for _, t := range target {
		byName[t.Name] = t
	}
	if !opts.Reprendre {
		if err := avecEspace(ctx, ecriture, ws, nil, func(tx *sql.Tx) error {
			return verifierEspaceVide(ctx, tx, ws, target, opts)
		}); err != nil {
			return bilan, err
		}
	}
	vues := map[string]bool{}
	for {
		line, err := lireLigne(br)
		if err != nil {
			return bilan, err
		}
		var probe struct {
			T string `json:"t"`
		}
		if err := json.Unmarshal(line, &probe); err != nil {
			return bilan, fmt.Errorf("%w : %v", ErrArchive, err)
		}
		switch probe.T {
		case "table":
			var decl tableDecl
			if err := json.Unmarshal(line, &decl); err != nil {
				return bilan, fmt.Errorf("%w : table", ErrArchive)
			}
			if vues[decl.Nom] {
				return bilan, fmt.Errorf("table %s présente deux fois dans l'archive", decl.Nom)
			}
			vues[decl.Nom] = true
			rep, err := restaurerTable(ctx, ecriture, ws, br, decl, byName, opts)
			if err != nil {
				return bilan, fmt.Errorf("%s : %w", decl.Nom, err)
			}
			bilan.Tables = append(bilan.Tables, rep)
			bilan.Lignes += rep.Lignes
		case "manifeste":
			var m Manifest
			if err := json.Unmarshal(line, &m); err != nil {
				return bilan, fmt.Errorf("%w : manifeste", ErrArchive)
			}
			if err := verifierManifeste(m, bilan, target); err != nil {
				return bilan, err
			}
			bilan.Manifest = m
			return bilan, nil
		default:
			return bilan, fmt.Errorf("%w : ligne inconnue %q", ErrArchive, probe.T)
		}
	}
}

// verifierManifeste : le manifeste ferme l'archive. Mêmes tables, mêmes nombres, mêmes empreintes que ce qui a été lu.
func verifierManifeste(m Manifest, bilan Bilan, target []Table) error {
	if m.T != "manifeste" || m.Lignes != bilan.Lignes || len(m.Tables) != len(bilan.Tables) {
		return fmt.Errorf("%w : manifeste incohérent (lignes %d, lues %d)", ErrArchive, m.Lignes, bilan.Lignes)
	}
	if len(target) != len(bilan.Tables) {
		// Diagnostic : les noms en écart, pour ne pas deviner.
		ici := map[string]bool{}
		for _, t := range target {
			ici[t.Name] = true
		}
		lues := map[string]bool{}
		for _, r := range bilan.Tables {
			lues[r.Table] = true
		}
		var seuls, absentes []string
		for n := range ici {
			if !lues[n] {
				seuls = append(seuls, n)
			}
		}
		for n := range lues {
			if !ici[n] {
				absentes = append(absentes, n)
			}
		}
		sort.Strings(seuls)
		sort.Strings(absentes)
		return fmt.Errorf("la base d'arrivée a %d tables, l'archive en porte %d (seulement à l'arrivée : %v ; seulement dans l'archive : %v)",
			len(target), len(bilan.Tables), seuls, absentes)
	}
	for i, mt := range m.Tables {
		r := bilan.Tables[i]
		if mt.Nom != r.Table || mt.Lignes != r.Lignes || mt.Empreinte != r.Empreinte {
			return fmt.Errorf("%w : table %s, manifeste et lecture diffèrent", ErrArchive, mt.Nom)
		}
	}
	return nil
}

// restaurerTable copie une table dans sa propre transaction et vérifie son empreinte avant de la valider.
// restaurerTable : une table, dans UNE transaction du propriétaire avec le contexte de l'espace (validée à la fin).
func restaurerTable(ctx context.Context, pool *sql.DB, ws string, br *bufio.Reader, decl tableDecl, byName map[string]Table, opts Options) (Reprise, error) {
	var out Reprise
	err := avecEspace(ctx, pool, ws, nil, func(tx *sql.Tx) error {
		var e error
		out, e = restaurerTableDans(ctx, tx, ws, br, decl, byName, opts)
		return e
	})
	return out, err
}

func restaurerTableDans(ctx context.Context, tx *sql.Tx, ws string, br *bufio.Reader, decl tableDecl, byName map[string]Table, opts Options) (Reprise, error) {
	rep := Reprise{Table: decl.Nom, Lignes: decl.Lignes}
	t, ok := byName[decl.Nom]
	if !ok {
		return rep, errors.New("table absente de la base d'arrivée")
	}
	projection := opts.Dediee && !t.HasWS
	if err := memeColonnes(decl, t, projection); err != nil {
		return rep, err
	}
	var existant int64
	compte := `SELECT COUNT(*) FROM ` + quoteTable(t.Name)
	var cargs []any
	if !projection {
		compte += ` WHERE ` + pq.QuoteIdentifier(WorkspaceColumn) + ` = $1`
		cargs = append(cargs, ws)
	}
	if err := tx.QueryRowContext(ctx, compte, cargs...).Scan(&existant); err != nil {
		return rep, err
	}
	switch {
	case existant == 0:
	case opts.Reprendre && existant == decl.Lignes:
		rep.Sautee = true
	default:
		return rep, fmt.Errorf("%d ligne(s) déjà présentes pour l'espace : table partielle, refus", existant)
	}

	var copie []int
	names := []string{}
	tips := []string{} // type de chaque colonne : la valeur part en TEXTE, PostgreSQL la lit à ce type
	wsDansArchive := -1
	for i, c := range decl.Colonnes {
		if c.Nom == WorkspaceColumn {
			wsDansArchive = i
		}
	}
	for i, c := range decl.Colonnes {
		if projection && i == wsDansArchive {
			continue // table dédiée : pas de colonne d'espace
		}
		copie = append(copie, i)
		names = append(names, pq.QuoteIdentifier(c.Nom))
		tips = append(tips, c.Type)
	}
	maxima := map[string]int64{}
	ajouteWS := !projection && wsDansArchive < 0
	if ajouteWS {
		names = append(names, pq.QuoteIdentifier(WorkspaceColumn))
		tips = append(tips, "text")
	}
	lot := maxParams / len(names)
	if lot > 500 {
		lot = 500
	}
	if lot < 1 {
		lot = 1
	}

	for _, s := range reglages {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return rep, fmt.Errorf("réglage : %w", err)
		}
	}
	if Suppression != "" {
		if _, err := tx.ExecContext(ctx, Suppression); err != nil {
			return rep, fmt.Errorf("déclencheurs : %w", err)
		}
	}

	h := newHasher()
	var count int64
	var lignes [][]any
	flush := func() error {
		if len(lignes) == 0 {
			return nil
		}
		query, args := construireInsert(t.Name, names, tips, lignes)
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
		lignes = lignes[:0]
		return nil
	}
	for {
		line, err := lireLigne(br)
		if err != nil {
			return rep, err
		}
		var probe struct {
			T string `json:"t"`
		}
		if err := json.Unmarshal(line, &probe); err != nil {
			return rep, ErrArchive
		}
		switch probe.T {
		case "ligne":
			var l struct {
				V json.RawMessage `json:"v"`
			}
			if err := json.Unmarshal(line, &l); err != nil {
				return rep, ErrArchive
			}
			var vals []*string
			if err := json.Unmarshal(l.V, &vals); err != nil || len(vals) != len(decl.Colonnes) {
				return rep, fmt.Errorf("%w : ligne de %d valeurs, %d colonnes", ErrArchive, len(vals), len(decl.Colonnes))
			}
			h.add(l.V)
			count++
			for i, c := range decl.Colonnes {
				if c.Serie && vals[i] != nil {
					v, err := strconv.ParseInt(*vals[i], 10, 64)
					if err != nil {
						return rep, fmt.Errorf("%w : colonne à séquence %s non entière", ErrArchive, c.Nom)
					}
					if v > maxima[c.Nom] {
						maxima[c.Nom] = v
					}
				}
			}
			if rep.Sautee {
				continue
			}
			row := make([]any, 0, len(names))
			for _, i := range copie {
				if vals[i] == nil {
					row = append(row, nil)
				} else {
					row = append(row, *vals[i])
				}
			}
			if ajouteWS {
				row = append(row, ws)
			}
			lignes = append(lignes, row)
			if len(lignes) >= lot {
				if err := flush(); err != nil {
					return rep, err
				}
			}
		case "fin":
			var f finDecl
			if err := json.Unmarshal(line, &f); err != nil || f.T != "fin" || f.Table != decl.Nom {
				return rep, fmt.Errorf("%w : fin de table", ErrArchive)
			}
			sum := h.sum()
			if count != decl.Lignes || f.Lignes != count || f.Empreinte != sum {
				return rep, fmt.Errorf("empreinte ou nombre de lignes différent : lu %d, annoncé %d, fin %d : table non validée", count, decl.Lignes, f.Lignes)
			}
			if err := flush(); err != nil {
				return rep, err
			}
			rep.Lignes, rep.Empreinte, rep.Maxima = count, sum, maxima
			for col, max := range maxima {
				if err := avancerSequence(ctx, tx, decl.Nom, col, max); err != nil {
					return rep, fmt.Errorf("séquence %s.%s : %w", decl.Nom, col, err)
				}
			}
			return rep, nil
		default:
			return rep, fmt.Errorf("%w : ligne %q dans une table", ErrArchive, probe.T)
		}
	}
}

// memeColonnes : l'archive et la base d'arrivée ont les mêmes colonnes copiables, avec le même type.
func memeColonnes(decl tableDecl, t Table, sansWS bool) error {
	cols := decl.Colonnes
	if sansWS {
		cols = nil
		for _, c := range decl.Colonnes {
			if c.Nom != WorkspaceColumn {
				cols = append(cols, c)
			}
		}
	}
	if len(cols) != len(t.Columns) {
		return fmt.Errorf("%d colonnes dans l'archive, %d à l'arrivée", len(cols), len(t.Columns))
	}
	types := map[string]string{}
	for _, c := range t.Columns {
		types[c.Name] = c.Type
	}
	for _, c := range cols {
		typ, ok := types[c.Nom]
		if !ok || typ != c.Type {
			return fmt.Errorf("colonne %s : archive %q, arrivée %q", c.Nom, c.Type, typ)
		}
	}
	return nil
}

// construireInsert : une instruction INSERT à plusieurs lignes. Chaque paramètre est du TEXTE, lu par PostgreSQL au type
// de la colonne : `$n::text::<type>`. Jamais de paramètre nu : lib/pq encode une chaîne destinée à une colonne bytea
// comme des octets bruts, et une valeur exportée (texte `\x…`) serait alors écrite deux fois (défaut trouvé au lot T).
func construireInsert(table string, names, tips []string, lignes [][]any) (string, []any) {
	var b strings.Builder
	b.WriteString("INSERT INTO " + quoteTable(table) + " (" + strings.Join(names, ", ") + ") VALUES ")
	args := make([]any, 0, len(lignes)*len(names))
	n := 0
	for r, ligne := range lignes {
		if r > 0 {
			b.WriteString(", ")
		}
		b.WriteString("(")
		for i, v := range ligne {
			if i > 0 {
				b.WriteString(", ")
			}
			n++
			fmt.Fprintf(&b, "$%d::text::%s", n, tips[i])
			args = append(args, v)
		}
		b.WriteString(")")
	}
	return b.String(), args
}

// GrantRestore : le droit de suspendre les déclencheurs (SET LOCAL session_replication_role), accordé au seul rôle de
// DÉPLACEMENT (notifuse_deplace), jamais au rôle qui sert les clients (notifuse_app). À jouer par un SUPERUTILISATEUR.
// Le rôle de déplacement n'est membre de rien, sans BYPASSRLS ni CREATEDB : la protection par ligne reste active
// (testée sous replica, voir sharedmove_test.go).
func GrantRestore(ctx context.Context, admin *sql.DB, role string) error {
	if role == "" {
		return errors.New("rôle de déplacement requis")
	}
	if role == "notifuse_app" {
		return errors.New("refus : le rôle qui sert les clients ne reçoit jamais le droit de suspendre les déclencheurs")
	}
	err := avecProprietaire(ctx, admin, nil, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `GRANT SET ON PARAMETER session_replication_role TO `+pq.QuoteIdentifier(role))
		return e
	})
	return err
}

// avancerSequence amène la séquence de la colonne au-delà de max, sans jamais la reculer. Seul nextval est utilisé
// (droit USAGE, déjà accordé au rôle de déplacement) : chaque appel est atomique et strictement croissant, donc une
// insertion concurrente d'un autre espace ne peut ni reculer la séquence ni recevoir une valeur déjà donnée. Les
// valeurs consommées sans ligne sont des trous : les curseurs les ignorent sans erreur.
func avancerSequence(ctx context.Context, pool Querier, table, col string, max int64) error {
	var seq sql.NullString
	if err := pool.QueryRowContext(ctx, `SELECT pg_get_serial_sequence($1, $2)`, quoteTable(table), col).Scan(&seq); err != nil {
		return err
	}
	if !seq.Valid {
		return fmt.Errorf("%s.%s : pas de séquence", table, col)
	}
	for tour := 0; tour < 4; tour++ {
		var v int64
		if err := pool.QueryRowContext(ctx, `SELECT nextval($1::regclass)`, seq.String).Scan(&v); err != nil {
			return err
		}
		if v >= max {
			return nil
		}
		if _, err := pool.ExecContext(ctx, `SELECT count(nextval($1::regclass)) FROM generate_series(1, $2::bigint)`, seq.String, max-v); err != nil {
			return err
		}
	}
	return errors.New("la séquence n'a pas atteint la valeur importée")
}

// verifierEspaceVide : dans la transaction de l'espace (le propriétaire sous RLS ne voit rien sans le contexte).
func verifierEspaceVide(ctx context.Context, tx *sql.Tx, ws string, target []Table, opts Options) error {
	for _, t := range target {
		var n int64
		if !t.HasWS && !opts.Dediee {
			return fmt.Errorf("%s n'a pas %s : pas une base partagée", t.Name, WorkspaceColumn)
		}
		q := `SELECT COUNT(*) FROM ` + quoteTable(t.Name)
		var args []any
		if t.HasWS {
			q += ` WHERE ` + pq.QuoteIdentifier(WorkspaceColumn) + ` = $1`
			args = append(args, ws)
		}
		if err := tx.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			return fmt.Errorf("%s : %w", t.Name, err)
		}
		if n > 0 {
			return fmt.Errorf("l'espace %s n'est pas vide (%s : %d ligne(s)) : restauration refusée", ws, t.Name, n)
		}
	}
	return nil
}

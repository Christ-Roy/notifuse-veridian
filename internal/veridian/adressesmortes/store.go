// Package adressesmortes tient la liste commune des adresses mortes (Robert, 28/12/2026 : « noter les mails en hard bounces sur odh
// pour ne plus les réimporter »). Fiche 124.
//
// Une adresse dont un serveur a dit « cette boîte n'existe pas » dans un espace n'est plus écrite dans aucun autre. Mesuré le 28/12 :
// 12 adresses réimportées ailleurs après leur rebond, 98 déjà présentes et encore envoyables.
//
//   - Entrée : seulement un motif QUALIFIÉ lu dans la réponse du serveur (domain.VeridianBounceReasonOf), ou un piège poussé par ODH.
//   - Usage : la garde finale de la file (internal/veridian/suppression) et l'inscription à une liste (statut « bounced »).
//   - Sortie : la personne répond, ouvre ou clique depuis ; ou un retrait à la main.
//   - Lecture par ODH : route interne au cluster, empreintes seules.
//
// Seule l'empreinte est gardée. Un client ne voit jamais chez qui on l'a appris, ni le mot « piège ».
package adressesmortes

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Motifs de la liste.
const (
	MotifBoite   = string(domain.VeridianBounceReasonNoMailbox)
	MotifDomaine = string(domain.VeridianBounceReasonNoDomain)
	MotifPiege   = "piege"
)

// PublicMotif : ce qu'un client peut lire. Un piège n'est jamais nommé.
func PublicMotif(motif string) string {
	if motif == MotifPiege {
		return "adresse_non_utilisable"
	}
	return motif
}

// Empreinte : SHA-256 hexadécimal de l'adresse, blancs retirés aux bords seulement (espace, tabulation, CR, LF), puis minuscules.
// Contrat avec ODH, exemples dans adresse_test.go : ne rien corriger d'autre, les deux côtés doivent calculer la même chose.
func Empreinte(adresse string) string {
	h := sha256.Sum256([]byte(strings.ToLower(strings.Trim(adresse, " \t\r\n"))))
	return hex.EncodeToString(h[:])
}

// Entree : une ligne à inscrire.
type Entree struct {
	Empreinte string
	Motif     string
	Constate  time.Time
}

// Ligne : ce qu'ODH lit.
type Ligne struct {
	Empreinte string    `json:"empreinte"`
	Motif     string    `json:"motif"`
	Constate  time.Time `json:"constate_le"`
	Maj       time.Time `json:"maj_le"`
	Retiree   bool      `json:"retiree"`
}

// Store : la table, dans la base système.
type Store struct{ DB *sql.DB }

// Inscrire ajoute des entrées. Une adresse retirée ne revient que sur un constat postérieur à son retrait ; un piège n'est jamais
// remplacé par un simple rebond. Rend les empreintes réellement ajoutées ou rouvertes.
func (s *Store) Inscrire(ctx context.Context, entrees []Entree, par string) ([]string, error) {
	if len(entrees) == 0 {
		return nil, nil
	}
	recentes := map[string]Entree{}
	for _, e := range entrees {
		if prev, ok := recentes[e.Empreinte]; !ok || e.Constate.After(prev.Constate) {
			recentes[e.Empreinte] = e
		}
	}
	var emp, motifs []string
	var dates []time.Time
	for _, e := range recentes {
		emp, motifs, dates = append(emp, e.Empreinte), append(motifs, e.Motif), append(dates, e.Constate.UTC())
	}
	rows, err := s.DB.QueryContext(ctx, `
		INSERT INTO veridian_adresse_morte AS a (empreinte, motif, constate_le, par)
		SELECT e, m, d, $4 FROM unnest($1::text[], $2::text[], $3::timestamptz[]) AS t(e, m, d)
		ON CONFLICT (empreinte) DO UPDATE SET motif = EXCLUDED.motif, constate_le = EXCLUDED.constate_le, par = EXCLUDED.par,
			retiree = FALSE, maj_le = clock_timestamp()
		WHERE (a.retiree AND EXCLUDED.constate_le > a.maj_le)
		   OR (NOT a.retiree AND a.motif <> EXCLUDED.motif AND a.motif <> 'piege' AND EXCLUDED.constate_le > a.constate_le)
		RETURNING empreinte`, pq.Array(emp), pq.Array(motifs), pq.Array(dates), par)
	if err != nil {
		return nil, fmt.Errorf("inscrire les adresses mortes : %w", err)
	}
	return lire(rows)
}

// Retirer sort des adresses de la liste. avant[i] : date de la preuve de vie, qui doit suivre le constat ; zéro = retrait sans condition
// (à la main, ou par ODH). Un piège ne sort jamais sur une preuve de vie : ces boîtes ouvrent et cliquent.
func (s *Store) Retirer(ctx context.Context, empreintes []string, preuve []time.Time, par string) ([]string, error) {
	if len(empreintes) == 0 {
		return nil, nil
	}
	q := `UPDATE veridian_adresse_morte a SET retiree = TRUE, par = $2, maj_le = clock_timestamp()
		WHERE a.empreinte = ANY($1) AND NOT a.retiree RETURNING a.empreinte`
	args := []any{pq.Array(empreintes), par}
	if preuve != nil {
		q = `UPDATE veridian_adresse_morte a SET retiree = TRUE, par = $2, maj_le = clock_timestamp()
			FROM (SELECT e, max(d) d FROM unnest($1::text[], $3::timestamptz[]) AS t(e, d) GROUP BY e) p
			WHERE a.empreinte = p.e AND NOT a.retiree AND a.motif <> 'piege' AND p.d > a.constate_le RETURNING a.empreinte`
		args = append(args, pq.Array(preuve))
	}
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("retirer des adresses mortes : %w", err)
	}
	return lire(rows)
}

func lire(rows *sql.Rows) ([]string, error) {
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Mortes rend, parmi ces adresses, celles qui sont dans la liste, avec leur motif.
func (s *Store) Mortes(ctx context.Context, adresses []string) (map[string]string, error) {
	par := make(map[string][]string, len(adresses))
	emp := make([]string, 0, len(adresses))
	for _, a := range adresses {
		e := Empreinte(a)
		if par[e] == nil {
			emp = append(emp, e)
		}
		par[e] = append(par[e], a)
	}
	out := map[string]string{}
	if len(emp) == 0 {
		return out, nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT empreinte, motif FROM veridian_adresse_morte WHERE empreinte = ANY($1) AND NOT retiree`, pq.Array(emp))
	if err != nil {
		return nil, fmt.Errorf("lire les adresses mortes : %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var e, m string
		if err := rows.Scan(&e, &m); err != nil {
			return nil, err
		}
		for _, a := range par[e] {
			out[a] = m
		}
	}
	return out, rows.Err()
}

// Morte : une adresse, pour la garde finale de la file. "" si elle n'est pas dans la liste.
func (s *Store) Morte(ctx context.Context, adresse string) (string, error) {
	var m string
	err := s.DB.QueryRowContext(ctx, `SELECT motif FROM veridian_adresse_morte WHERE empreinte = $1 AND NOT retiree`, Empreinte(adresse)).Scan(&m)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return m, err
}

// Page rend les lignes modifiées à partir de `depuis` (compris), après le couple (maj, empreinte) du curseur. Les cinq dernières
// secondes sont laissées de côté : une écriture encore en cours porterait une date déjà dépassée par le lecteur.
func (s *Store) Page(ctx context.Context, depuis, apresMaj time.Time, apresEmpreinte string, limite int) ([]Ligne, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT empreinte, motif, constate_le, maj_le, retiree FROM veridian_adresse_morte
		WHERE maj_le >= $1 AND (maj_le, empreinte) > ($2, $3) AND maj_le < now() - interval '5 seconds'
		ORDER BY maj_le, empreinte LIMIT $4`, depuis, apresMaj, apresEmpreinte, limite)
	if err != nil {
		return nil, fmt.Errorf("lire la liste : %w", err)
	}
	defer rows.Close()
	out := []Ligne{}
	for rows.Next() {
		var l Ligne
		if err := rows.Scan(&l.Empreinte, &l.Motif, &l.Constate, &l.Maj, &l.Retiree); err != nil {
			return nil, err
		}
		l.Constate, l.Maj = l.Constate.UTC(), l.Maj.UTC()
		out = append(out, l)
	}
	return out, rows.Err()
}

// DeposerPieges : dépôt d'ODH, en une transaction. Un piège l'emporte sur tout autre motif, et ne se retire que s'il en est encore un.
func (s *Store) DeposerPieges(ctx context.Context, ajouter, retirer []string) (map[string]int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	a, err := tx.ExecContext(ctx, `
		INSERT INTO veridian_adresse_morte AS a (empreinte, motif, constate_le, par)
		SELECT DISTINCT e, 'piege', now(), 'odh' FROM unnest($1::text[]) e
		ON CONFLICT (empreinte) DO UPDATE SET motif = 'piege', constate_le = now(), par = 'odh', retiree = FALSE, maj_le = clock_timestamp()
		WHERE a.retiree OR a.motif <> 'piege'`, pq.Array(ajouter))
	if err != nil {
		return nil, fmt.Errorf("déposer les pièges : %w", err)
	}
	r, err := tx.ExecContext(ctx, `UPDATE veridian_adresse_morte SET retiree = TRUE, par = 'odh', maj_le = clock_timestamp()
		WHERE empreinte = ANY($1) AND motif = 'piege' AND NOT retiree`, pq.Array(retirer))
	if err != nil {
		return nil, fmt.Errorf("reprendre les pièges : %w", err)
	}
	na, _ := a.RowsAffected()
	nr, _ := r.RowsAffected()
	return map[string]int64{"ajoutees": na, "retirees": nr}, tx.Commit()
}

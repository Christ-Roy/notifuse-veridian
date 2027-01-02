// Package refussociete fait survivre les refus des prospects à l'effacement d'un compte (fiche 139) : la page publique promet de respecter
// durablement leur choix. Ils sont gardés en empreintes, rattachés à la société, et rendus à son nouvel espace si elle revient.
//
// Une société se reconnaît à l'adresse de ses personnes, et au domaine de ses personnes et de ses boîtes d'envoi, messageries grand public exclues.
// Limite connue du Hub : revenue avec une autre adresse grand public et aucun domaine à elle, elle n'est pas reconnue.
package refussociete

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/adresseprouvee"
	"github.com/Notifuse/notifuse/internal/veridian/prospect/prospectsql"
	"github.com/Notifuse/notifuse/internal/veridian/refus"
)

// Personne : un propriétaire de l'espace. Prouvee : le Hub a attesté cette adresse-là.
type Personne struct {
	Email   string
	Prouvee bool
}

// Cles rend les empreintes qui désignent la société. Une adresse non attestée ne désigne qu'elle-même, jamais son domaine : mal saisie par
// l'administration, elle désignerait une autre société. maison : nos comptes d'office, membres de tous les espaces.
func Cles(espace *domain.Workspace, personnes []Personne, maison []string) []string {
	exclus, vues := map[string]bool{}, map[string]bool{}
	for _, m := range maison {
		exclus[strings.ToLower(strings.TrimSpace(m))] = true
	}
	ajouter := func(adresse string, prouvee bool) {
		a := strings.ToLower(strings.TrimSpace(adresse))
		i := strings.LastIndex(a, "@")
		if i <= 0 || i == len(a)-1 || exclus[a] || aNous(a[i+1:]) {
			return
		}
		vues[empreinte("adresse:"+a)] = true
		if prouvee && !partage(a[i+1:]) {
			vues[empreinte("domaine:"+a[i+1:])] = true
		}
	}
	for _, p := range personnes {
		ajouter(p.Email, p.Prouvee)
	}
	if espace != nil {
		for i := range espace.Integrations {
			ajouter(adresseProuvee(&espace.Integrations[i].EmailProvider), true)
		}
	}
	out := make([]string, 0, len(vues))
	for c := range vues {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// Serveurs qui n'authentifient une adresse que si son domaine a été prouvé chez eux. Un hébergeur ordinaire n'y est pas : on peut y créer une boîte sur
// un domaine qui n'est pas à soi.
var domainesVerifies = map[string]bool{"smtp.gmail.com": true, domain.VeridianHubGmailHost: true, "smtp.office365.com": true, "smtp-mail.outlook.com": true}

// adresseProuvee rend l'adresse de la boîte d'envoi quand son fournisseur l'a authentifiée, rien sinon : un expéditeur se déclare librement, et une
// société ne se reconnaît pas à ce que quelqu'un déclare.
func adresseProuvee(p *domain.EmailProvider) string {
	if p.Kind != domain.EmailProviderKindSMTP || p.SMTP == nil || p.VeridianTransportVerifiedAt == nil ||
		!domainesVerifies[strings.TrimSuffix(strings.ToLower(strings.TrimSpace(p.SMTP.Host)), ".")] {
		return ""
	}
	compte := strings.TrimSpace(p.SMTP.Username)
	for _, s := range p.Senders {
		if strings.EqualFold(strings.TrimSpace(s.Email), compte) {
			return compte
		}
	}
	return ""
}

func empreinte(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func aNous(d string) bool {
	for _, n := range prospectsql.OwnDomains {
		if d == n || strings.HasSuffix(d, "."+n) {
			return true
		}
	}
	return false
}

func partage(d string) bool {
	for _, w := range prospectsql.WebmailDomains {
		if d == w {
			return true
		}
	}
	return false
}

// personnes : les propriétaires de l'espace, gelés compris (le gel garde l'appartenance). Un membre invité (un prestataire, une agence) n'y apporte pas les refus de sa propre société.
func personnes(ctx context.Context, systeme *sql.DB, ws string) ([]Personne, error) {
	rows, err := systeme.QueryContext(ctx, `SELECT u.email, p.user_id IS NOT NULL FROM users u JOIN user_workspaces m ON m.user_id = u.id
		`+adresseprouvee.JointureSQL+` WHERE u.type = 'user' AND m.workspace_id = $1 AND m.role = 'owner' ORDER BY u.email`, ws)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Personne
	for rows.Next() {
		var p Personne
		if err := rows.Scan(&p.Email, &p.Prouvee); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// refusSQL : qui a dit non dans cet espace, en empreintes. Une désinscription vaut pour la société entière : ses listes n'existent plus, et la
// personne ne distinguait pas une liste d'une autre. Ni rebond ni simple réponse : ce ne sont pas des refus.
var refusSQL = `SELECT empreinte, motif, max(le) FROM (
		SELECT empreinte, CASE motif WHEN 'plainte' THEN 'plainte' ELSE 'opposition' END AS motif, constate_le AS le
		  FROM veridian_refus WHERE motif IN ('desinscrit', 'plainte', 'opposition')
		UNION ALL
		SELECT ` + refus.EmpreinteSQL("email") + `, CASE status WHEN 'complained' THEN 'plainte' ELSE 'opposition' END, updated_at
		  FROM contact_lists WHERE status IN ('unsubscribed', 'complained')
		UNION ALL
		SELECT ` + refus.EmpreinteSQL("contact_email") + `, 'plainte', complained_at FROM message_history WHERE complained_at IS NOT NULL
		UNION ALL
		SELECT ` + refus.EmpreinteSQL("contact_email") + `, 'opposition', unsubscribed_at FROM message_history WHERE unsubscribed_at IS NOT NULL
		UNION ALL
		SELECT ` + refus.EmpreinteSQL("contact_email") + `, 'opposition', opposed_at FROM veridian_contact_opposition WHERE annulee_at IS NULL
	) x GROUP BY 1, 2`

const lot = 5000

// Garder copie les refus d'un espace qu'on va effacer vers la base système, sous les clés de sa société. Rejouable. Rend combien de personnes.
func Garder(ctx context.Context, systeme, base *sql.DB, espace *domain.Workspace, maison []string) (int, error) {
	gens, err := personnes(ctx, systeme, espace.ID)
	if err != nil {
		return 0, fmt.Errorf("personnes : %w", err)
	}
	cles := Cles(espace, gens, maison)
	if len(cles) == 0 {
		return 0, nil // un espace sans personne ni boîte n'a écrit à personne
	}
	rows, err := base.QueryContext(ctx, refusSQL)
	if err != nil {
		return 0, fmt.Errorf("refus de l'espace : %w", err)
	}
	defer func() { _ = rows.Close() }()
	var emp, mot []string
	var le []time.Time
	for rows.Next() {
		var e, m string
		var t sql.NullTime
		if err := rows.Scan(&e, &m, &t); err != nil {
			return 0, err
		}
		if !t.Valid {
			t.Time = time.Now()
		}
		emp, mot, le = append(emp, e), append(mot, m), append(le, t.Time.UTC())
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	tx, err := systeme.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	for i := 0; i < len(emp); i += lot {
		j := min(i+lot, len(emp))
		if _, err := tx.ExecContext(ctx, `INSERT INTO veridian_refus_societe (cle, empreinte, motif, constate_le)
			SELECT c, r.e, r.m, r.le FROM unnest($1::text[]) c CROSS JOIN unnest($2::text[], $3::text[], $4::timestamptz[]) AS r(e, m, le)
			ON CONFLICT ON CONSTRAINT veridian_refus_societe_pk DO UPDATE SET constate_le = GREATEST(veridian_refus_societe.constate_le, EXCLUDED.constate_le)`,
			pq.Array(cles), pq.Array(emp[i:j]), pq.Array(mot[i:j]), pq.Array(le[i:j])); err != nil {
			return 0, fmt.Errorf("garder les refus : %w", err)
		}
	}
	return len(emp), tx.Commit()
}

// Rendre pose dans un espace les refus gardés pour sa société. Un refus déjà connu de l'espace n'est pas touché. Rend combien sont arrivés.
// Un refus levé depuis par une personne de l'espace ne revient pas : veridian_refus_rendu dit jusqu'où cet espace a été servi.
func Rendre(ctx context.Context, systeme, base *sql.DB, espace *domain.Workspace, maison []string) (int, error) {
	gens, err := personnes(ctx, systeme, espace.ID)
	if err != nil {
		return 0, fmt.Errorf("personnes : %w", err)
	}
	cles := Cles(espace, gens, maison)
	if len(cles) == 0 {
		return 0, nil
	}
	total := 0
	for _, cle := range cles {
		var depuis time.Time
		var jusque sql.NullTime
		if err := systeme.QueryRowContext(ctx, `SELECT COALESCE((SELECT rendu_le FROM veridian_refus_rendu WHERE workspace_id = $2 AND cle = $1), 'epoch'),
			(SELECT max(garde_le) FROM veridian_refus_societe WHERE cle = $1)`, cle, espace.ID).Scan(&depuis, &jusque); err != nil {
			return total, err
		}
		if !jusque.Valid || !jusque.Time.After(depuis) {
			continue
		}
		for apres := [2]string{}; ; {
			var emp, mot []string
			var le []time.Time
			rows, err := systeme.QueryContext(ctx, `SELECT empreinte, motif, constate_le FROM veridian_refus_societe WHERE cle = $1 AND (empreinte, motif) > ($2, $3) AND garde_le > $4
				ORDER BY empreinte, motif LIMIT $5`, cle, apres[0], apres[1], depuis, lot)
			if err != nil {
				return total, err
			}
			for rows.Next() {
				var e, m string
				var t time.Time
				if err := rows.Scan(&e, &m, &t); err != nil {
					_ = rows.Close()
					return total, err
				}
				emp, mot, le, apres = append(emp, e), append(mot, m), append(le, t), [2]string{e, m}
			}
			if err := rows.Err(); err != nil {
				return total, err
			}
			if len(emp) == 0 {
				break
			}
			res, err := base.ExecContext(ctx, `INSERT INTO veridian_refus (empreinte, motif, list_id, constate_le)
				SELECT e, m, '', le FROM unnest($1::text[], $2::text[], $3::timestamptz[]) AS r(e, m, le)
				ON CONFLICT ON CONSTRAINT veridian_refus_pk DO NOTHING`, pq.Array(emp), pq.Array(mot), pq.Array(le))
			if err != nil {
				return total, fmt.Errorf("rendre les refus : %w", err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return total, err
			}
			total += int(n)
		}
		if _, err := systeme.ExecContext(ctx, `INSERT INTO veridian_refus_rendu (workspace_id, cle, rendu_le) VALUES ($1, $2, $3)
			ON CONFLICT ON CONSTRAINT veridian_refus_rendu_pk DO UPDATE SET rendu_le = EXCLUDED.rendu_le`, espace.ID, cle, jusque.Time); err != nil {
			return total, err
		}
	}
	return total, nil
}

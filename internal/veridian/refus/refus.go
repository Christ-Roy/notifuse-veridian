// Package refus garde la trace d'un refus quand la fiche d'un contact est effacée (fiche 136, V116). Seule une empreinte de l'adresse
// reste : elle ne se relit pas, elle se compare. Les gardes d'envoi, les listes et les réservoirs la consultent.
package refus

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Motifs d'un refus gardé.
const (
	Desinscrit = "desinscrit" // par liste
	Plainte    = "plainte"
	Rebond     = "rebond"
	Reponse    = "reponse"
	Opposition = "opposition"
)

// EmpreinteSQL calcule en SQL la même empreinte que adressesmortes.Empreinte (un test compare les deux).
func EmpreinteSQL(expr string) string {
	return `encode(sha256(convert_to(lower(btrim(` + expr + `, E' \t\r\n')), 'UTF8')), 'hex')`
}

// AutreAdresseSQL : une réponse humaine à un de nos mails, écrite depuis $1 alors que le mail était parti vers une autre adresse. Index
// idx_vmm_reponse_humaine_de. Comparaison directe, sans lower() : en base partagée, la protection par client interdit de chercher dans un
// index par une fonction que PostgreSQL ne sait pas étanche, et la requête lirait toutes les réponses de l'espace. Les adresses sont rangées en
// minuscules (Store.InsertInbound). Partagé par le garde d'envoi et la levée, pour qu'ils ne divergent pas.
const AutreAdresseSQL = `FROM veridian_mail_message m
	WHERE m.direction = 'in' AND m.kind = 'reply_human' AND m.from_addr = $1 AND m.contact_email <> $1
	  AND m.contact_email <> '' AND m.link->>'match_type' = 'message_id'`

type Executeur interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

// Une inscription active d'aujourd'hui annule une désinscription gardée autrefois : la personne est revenue depuis.
var oublierSQL = `DELETE FROM veridian_refus r USING contact_lists cl
	WHERE r.empreinte = ` + EmpreinteSQL("$1::text") + ` AND r.motif = 'desinscrit' AND cl.email = $1 AND cl.list_id = r.list_id
	  AND cl.status = 'active' AND cl.deleted_at IS NULL`

var garderSQL = `INSERT INTO veridian_refus (empreinte, motif, list_id, constate_le)
	SELECT ` + EmpreinteSQL("$1::text") + `, motif, list_id, COALESCE(max(le), now()) FROM (
		SELECT CASE status WHEN 'unsubscribed' THEN 'desinscrit' WHEN 'complained' THEN 'plainte' ELSE 'rebond' END AS motif,
		       CASE status WHEN 'unsubscribed' THEN list_id::text ELSE '' END AS list_id, updated_at AS le
		  FROM contact_lists WHERE email = $1 AND status IN ('unsubscribed', 'complained', 'bounced')
		UNION ALL
		SELECT 'plainte', '', complained_at FROM message_history WHERE contact_email = $1 AND complained_at IS NOT NULL
		UNION ALL
		SELECT 'rebond', '', bounced_at FROM message_history WHERE contact_email = $1 AND bounced_at IS NOT NULL AND bounce_type ILIKE 'hard%'
		UNION ALL
		SELECT 'opposition', '', opposed_at FROM veridian_contact_opposition WHERE contact_email = $1 AND annulee_at IS NULL
		UNION ALL
		SELECT 'reponse', '', r.replied_at FROM veridian_contact_reply r WHERE r.contact_email = $1 AND r.reply_type = 'human'
		   AND NOT EXISTS (SELECT 1 FROM veridian_contact_levee l WHERE l.contact_email = $1 AND l.reponse_vue_le >= r.replied_at)
	) x GROUP BY motif, list_id
	ON CONFLICT ON CONSTRAINT veridian_refus_pk DO UPDATE SET constate_le = GREATEST(veridian_refus.constate_le, EXCLUDED.constate_le), garde_le = now()`

// Ce que l'empreinte remplace ne garde plus l'adresse. La ligne de réponse reste, sans adresse : les chiffres d'une campagne passée ne
// bougent pas. Un mail en file vers une personne effacée ne part pas.
var effacerSQL = []string{
	`DELETE FROM veridian_contact_opposition WHERE contact_email = $1`,
	`DELETE FROM veridian_contact_levee WHERE contact_email = $1`,
	`DELETE FROM veridian_contact_recontact WHERE contact_email = $1`,
	`DELETE FROM veridian_contact_reply WHERE contact_email = ` + EmpreinteSQL("$1::text"),
	`UPDATE veridian_contact_reply SET contact_email = ` + EmpreinteSQL("$1::text") + ` WHERE contact_email = $1`,
	`DELETE FROM email_queue WHERE contact_email = $1 AND status <> 'processing'`,
}

// Retenir garde les refus d'un contact qu'on va effacer, puis retire son adresse des tables que l'empreinte remplace. D'un seul tenant :
// en cas d'échec rien n'a bougé, et l'effacement ne doit pas continuer.
func Retenir(ctx context.Context, db *sql.DB, email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("garder les refus : %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := RetenirDans(ctx, tx, email); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("garder les refus : %w", err)
	}
	return nil
}

// RetenirDans fait la même chose dans la transaction de l'appelant (la corbeille, fiche 137).
func RetenirDans(ctx context.Context, tx Executeur, email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	for _, q := range append([]string{oublierSQL, garderSQL}, effacerSQL...) {
		if _, err := tx.ExecContext(ctx, q, email); err != nil {
			return fmt.Errorf("garder les refus : %w", err)
		}
	}
	return nil
}

// Date rend la date d'un refus gardé parmi ces motifs, zéro s'il n'y en a pas.
func Date(ctx context.Context, db Executeur, email string, motifs ...string) (time.Time, error) {
	var le sql.NullTime
	err := db.QueryRowContext(ctx, `SELECT max(constate_le) FROM veridian_refus WHERE empreinte = `+EmpreinteSQL("$1::text")+
		` AND motif = ANY(string_to_array($2, ','))`, email, strings.Join(motifs, ",")).Scan(&le)
	if err != nil || !le.Valid {
		return time.Time{}, err
	}
	return le.Time.UTC(), nil
}

// Inscription rend le motif gardé qui s'oppose à une inscription dans cette liste, "" sinon.
func Inscription(ctx context.Context, db Executeur, email, liste string) (string, error) {
	var motif sql.NullString
	err := db.QueryRowContext(ctx, `SELECT (SELECT motif FROM veridian_refus WHERE empreinte = `+EmpreinteSQL("$1::text")+`
		AND (motif IN ('plainte', 'rebond') OR (motif = 'desinscrit' AND list_id = $2))
		ORDER BY CASE motif WHEN 'plainte' THEN 0 WHEN 'rebond' THEN 1 ELSE 2 END LIMIT 1)`, email, liste).Scan(&motif)
	return motif.String, err
}

// Lever retire un refus gardé, sur le geste d'une personne. Rend false s'il n'y en avait pas.
func Lever(ctx context.Context, db Executeur, email, motif string) (bool, error) {
	res, err := db.ExecContext(ctx, `DELETE FROM veridian_refus WHERE empreinte = `+EmpreinteSQL("$1::text")+` AND motif = $2`, email, motif)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

package recontact

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/opposition"
	"github.com/Notifuse/notifuse/internal/veridian/refus"
)

// Levée (fiche 132) : une personne qui a répondu « plus tard » est recontactable après une levée posée par une
// personne. Jamais levée toute seule, aucun envoi déclenché : la levée ne fait que retirer le blocage pour la réponse
// qu'elle a vue. Une opposition passe avant : une personne opposée ne se lève pas.

// ErrOpposee : la personne a une opposition active (« ne m'écrivez plus »). Refus, code 409 opposition_active.
var ErrOpposee = errors.New("opposition_active")

// ErrPasDeReponse : aucune réponse humaine enregistrée pour cette personne. Refus, code 409 pas_de_reponse.
var ErrPasDeReponse = errors.New("pas_de_reponse")

// recueSQL : la réponse humaine la plus récente, de confiance (même provenance que replystop et le prédicat Bloque).
// DOUBLON volontaire de la requête de VeridianContactReplyRepository.Bloque : un test de parcours vérifie que la levée
// et le prédicat s'accordent. Si l'un change, l'autre doit changer.
var recueSQL = `
	SELECT GREATEST(
		(SELECT MAX(COALESCE(m.received_at, m.occurred_at)) FROM veridian_mail_message m
		  WHERE m.direction = 'in' AND m.kind = 'reply_human' AND m.contact_email = $1
		    AND (m.link->>'match_type' = 'message_id'
		         OR (m.link->>'match_type' = 'sender' AND NOT starts_with(COALESCE(m.mailbox_integration_id, ''), 'mx:')))),
		(SELECT MAX(COALESCE(m.received_at, m.occurred_at)) ` + refus.AutreAdresseSQL + `),
		(SELECT max(f.constate_le) FROM veridian_refus f WHERE f.empreinte = ` + refus.EmpreinteSQL("$1::text") + ` AND f.motif = 'reponse'),
		(SELECT MAX(r.replied_at) FROM veridian_contact_reply r WHERE r.contact_email = $1 AND r.reply_type = 'human'))`

// Lever pose la levée de `email` par `par` (une personne identifiée). Rend ErrOpposee ou ErrPasDeReponse en refus.
// Exige une réponse déjà rangée dans le signal (veridian_contact_reply) : ainsi, replystop n'aura plus rien à
// « découvrir » sur cette réponse, et il ne la reposera pas comme nouvelle.
func Lever(ctx context.Context, db *sql.DB, email, par, genre string, at time.Time) error {
	email = strings.ToLower(strings.TrimSpace(email))
	par = strings.TrimSpace(par)
	if genre != "cle" {
		genre = "personne"
	}
	if email == "" || par == "" {
		return errors.New("email et personne requis")
	}
	opposed, err := opposition.Active(ctx, db, email)
	if err != nil {
		return err
	}
	if opposed {
		return ErrOpposee
	}
	var rangee bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM veridian_contact_reply WHERE contact_email = $1 AND reply_type = 'human')
		OR EXISTS(SELECT 1 `+refus.AutreAdresseSQL+`)
		OR EXISTS(SELECT 1 FROM veridian_refus WHERE empreinte = `+refus.EmpreinteSQL("$1::text")+` AND motif = 'reponse')`, email).Scan(&rangee); err != nil {
		return err
	}
	if !rangee {
		return ErrPasDeReponse
	}
	var recue sql.NullTime
	if err := db.QueryRowContext(ctx, recueSQL, email).Scan(&recue); err != nil {
		return err
	}
	if !recue.Valid {
		return ErrPasDeReponse
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := refus.Lever(ctx, tx, email, refus.Reponse); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO veridian_contact_levee (contact_email, levee_le, levee_par, par_genre, reponse_vue_le)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT ON CONSTRAINT veridian_contact_levee_pk DO UPDATE SET
			levee_le = EXCLUDED.levee_le, levee_par = EXCLUDED.levee_par, par_genre = EXCLUDED.par_genre, reponse_vue_le = EXCLUDED.reponse_vue_le`,
		email, at.UTC(), par, genre, recue.Time.UTC())
	if err != nil {
		return err
	}
	return tx.Commit()
}

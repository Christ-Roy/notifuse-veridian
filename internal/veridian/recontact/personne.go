package recontact

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/opposition"
)

// requetePersonne : l'état d'UNE personne, sans le filtre du jour. La liste ne porte que les dates arrivées : une date posée pour
// plus tard n'y est pas, et le fil d'un message doit pourtant la montrer. Même règle de confiance que candidatsDe.
const requetePersonne = `
	SELECT COALESCE(dm.reponse_le, d.recontact_a::timestamptz), d.recontact_a, COALESCE(d.pose_par, ''), COALESCE(d.pose_par_genre, ''),
	       dm.id, dm.body_text, COALESCE(dm.interet, '')
	FROM (SELECT $1::text AS email) p
	LEFT JOIN LATERAL (
		SELECT m.id, m.body_text, m.interest_label AS interet, COALESCE(m.received_at, m.occurred_at) AS reponse_le
		FROM veridian_mail_message m
		WHERE m.direction = 'in' AND m.kind = 'reply_human' AND lower(m.contact_email) = p.email
		  AND (m.link->>'match_type' = 'message_id'
		       OR (m.link->>'match_type' = 'sender' AND NOT starts_with(COALESCE(m.mailbox_integration_id, ''), 'mx:')))
		ORDER BY COALESCE(m.received_at, m.occurred_at) DESC, m.seq DESC
		LIMIT 1
	) dm ON TRUE
	LEFT JOIN veridian_contact_recontact d ON d.contact_email = p.email
	WHERE dm.id IS NOT NULL OR d.contact_email IS NOT NULL`

// Personne rend l'état d'une personne : sa dernière réponse, la date posée (même future) et la date que sa réponse suggère. nil si
// elle n'a ni réponse, ni date.
func Personne(ctx context.Context, db Requete, ws string, ouvreur Ouvreur, email string) (*Item, error) {
	it := Item{Email: strings.ToLower(strings.TrimSpace(email))}
	var (
		datePosee    sql.NullTime
		msgID, corps sql.NullString
	)
	err := db.QueryRowContext(ctx, requetePersonne, it.Email).
		Scan(&it.ReponseLe, &datePosee, &it.PosePar, &it.PoseParGenre, &msgID, &corps, &it.Interet)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	it.ReponseLe = it.ReponseLe.UTC()
	if datePosee.Valid {
		d := datePosee.Time.Format("2006-01-02")
		it.DatePosee = &d
	}
	if !msgID.Valid || ouvreur == nil {
		return &it, nil
	}
	it.ReponseID = &msgID.String
	// Un message illisible n'empêche pas de montrer la date posée.
	if enClair, err := ouvreur.OpenText(ws, corps.String); err == nil {
		texte := mailbox.ReplyText(opposition.TexteEcrit(enClair), 300)
		it.Reponse = &texte
		if s, ok := SuggererDate(texte, it.ReponseLe); ok {
			d := s.Format("2006-01-02")
			it.Suggestion = &d
		}
	}
	return &it, nil
}

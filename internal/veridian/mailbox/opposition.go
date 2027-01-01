package mailbox

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/veridian/mxauth"
)

// Opposition (fiche 131) : lecture des réponses humaines pas encore examinées, et chiffrement de la phrase gardée.
// Même règle de confiance que la bascule de replystop : un expéditeur seul ne vaut rien si le mail vient du port 25 public.

// OppositionItem : une réponse humaine à examiner. Body est le corps déchiffré (citations incluses : le détecteur les coupe).
type OppositionItem struct {
	ID           string
	ContactEmail string
	Body         string
	At           time.Time
}

// PendingOpposition rend jusqu'à limit réponses humaines reçues depuis since, non encore examinées, les plus anciennes d'abord.
func (s *Store) PendingOpposition(ctx context.Context, ws string, since time.Time, limit int) ([]OppositionItem, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := db.QueryContext(ctx, `SELECT id, lower(contact_email), body_text, COALESCE(received_at, occurred_at)
		FROM veridian_mail_message
		WHERE direction = 'in' AND kind = 'reply_human' AND duplicate_of IS NULL AND opposition_verifiee_at IS NULL
		  AND contact_email <> '' AND COALESCE(received_at, occurred_at) >= $1
		  AND (link->>'match_type' = 'message_id'
		       OR (link->>'match_type' = 'sender' AND NOT starts_with(COALESCE(mailbox_integration_id, ''), $2)))
		ORDER BY COALESCE(received_at, occurred_at) ASC, seq ASC
		LIMIT $3`, since, mxauth.SourceID+":", limit)
	if err != nil {
		return nil, fmt.Errorf("réponses à examiner : %w", err)
	}
	defer rows.Close()
	var out []OppositionItem
	for rows.Next() {
		var (
			it OppositionItem
			bt sql.NullString
		)
		if err := rows.Scan(&it.ID, &it.ContactEmail, &bt, &it.At); err != nil {
			return nil, err
		}
		body, err := s.open(ws, bt)
		if err != nil {
			return nil, fmt.Errorf("déchiffrement du texte: %w", err)
		}
		it.Body = body
		it.At = it.At.UTC()
		out = append(out, it)
	}
	return out, rows.Err()
}

// MarkOppositionChecked marque des réponses comme examinées (qu'elles contiennent une opposition ou non).
func (s *Store) MarkOppositionChecked(ctx context.Context, ws string, ids []string, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	db, err := s.db(ctx, ws)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE veridian_mail_message SET opposition_verifiee_at = $2 WHERE id = ANY($1)`, pq.Array(ids), at)
	return err
}

// SealText chiffre une phrase avec la clé de l'espace, comme le corps des mails.
func (s *Store) SealText(ws, plain string) (string, error) {
	v, err := s.seal(ws, plain)
	if err != nil {
		return "", err
	}
	str, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("chiffrement : forme inattendue")
	}
	return str, nil
}

// OpenText déchiffre une phrase gardée. Vide si rien.
func (s *Store) OpenText(ws, enc string) (string, error) {
	return s.open(ws, sql.NullString{String: enc, Valid: enc != ""})
}

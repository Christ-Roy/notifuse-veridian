package evenementshub

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox/dedupsql"
)

// Refus du rejeu. Chacun a un code stable, renvoyé tel quel à l'appelant.
var (
	ErrUnknownMessage = errors.New("message_inconnu")
	ErrNotIncoming    = errors.New("message_sortant")
	ErrCopy           = errors.New("copie")
	ErrHubOff         = errors.New("abonnement_hub_eteint")
)

// Replay rejoue UN message reçu vers l'abonnement du Hub : une livraison neuve de message.received, construite par la même
// fonction que le déclencheur. Rend l'identifiant de la livraison. Jamais vers un autre abonnement. Le Hub dédoublonne par
// message : un double rejeu est sans effet chez lui.
func Replay(ctx context.Context, db *sql.DB, hubSubID, messageID string) (string, error) {
	var direction string
	var copie, sieve bool
	err := db.QueryRowContext(ctx, `SELECT direction, duplicate_of IS NOT NULL, jsonb_exists(headers, '`+dedupsql.SieveHeader+`')
		FROM veridian_mail_message WHERE id = $1`, messageID).Scan(&direction, &copie, &sieve)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnknownMessage
	}
	if err != nil {
		return "", err
	}
	if direction != "in" {
		return "", ErrNotIncoming
	}
	if copie || sieve {
		return "", ErrCopy
	}
	var ok bool
	err = db.QueryRowContext(ctx, `SELECT enabled AND EXISTS (SELECT 1 FROM jsonb_array_elements_text(COALESCE(settings->'event_types', '[]'::jsonb)) e WHERE e = $2)
		FROM webhook_subscriptions WHERE id = $1`, hubSubID, EventReceived).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !ok) {
		return "", ErrHubOff
	}
	if err != nil {
		return "", err
	}
	var id string
	err = db.QueryRowContext(ctx, `INSERT INTO webhook_deliveries (id, subscription_id, event_type, payload, status, attempts, max_attempts, next_attempt_at)
		SELECT gen_random_uuid()::text, $2, 'message.received', veridian_evh_payload_received(m), 'pending', 0, 10, NOW()
		FROM veridian_mail_message m WHERE m.id = $1
		RETURNING id`, messageID, hubSubID).Scan(&id)
	if err != nil {
		return "", err
	}
	return id, nil
}

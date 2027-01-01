package boxpassword

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// Issues d'un essai (table veridian_box_repair, V105).
const (
	outcomeAccepted = "accepted"
	outcomeRefused  = "refused"
	outcomeUnclear  = "unclear" // serveur muet ou réglage changé pendant l'essai : on ne sait rien
)

// unclearRetry : après un essai sans réponse, ou coupé par un redémarrage, le même mot de passe peut être repris.
const unclearRetry = 10 * time.Minute

// Trials garde en base ce qui a été essayé, boîte par boîte.
type Trials interface {
	// Claim réserve l'essai fait SEUL de ce mot de passe. false : déjà refusé, ou en cours dans une autre copie de l'app.
	Claim(ctx context.Context, ws, boxID, fingerprint string) (bool, error)
	// Record écrit l'issue. previous : l'ancien mot de passe de lecture, chiffré ; vide, il ne remplace rien.
	Record(ctx context.Context, ws, boxID, fingerprint, outcome, previous string) error
}

// Store : Trials dans la base de l'espace.
type Store struct {
	DB func(ctx context.Context, workspaceID string) (*sql.DB, error)
}

// Claim : une seule écriture décide, donc deux copies de l'app ne peuvent pas prendre le même essai.
func (s Store) Claim(ctx context.Context, ws, boxID, fingerprint string) (bool, error) {
	db, err := s.DB(ctx, ws)
	if err != nil {
		return false, fmt.Errorf("workspace connection: %w", err)
	}
	var one int
	err = db.QueryRowContext(ctx, `INSERT INTO veridian_box_repair AS r (integration_id, sending_fingerprint, outcome) VALUES ($1, $2, 'trying')
		ON CONFLICT ON CONSTRAINT veridian_box_repair_pkey DO UPDATE SET outcome = 'trying', tried_at = clock_timestamp(), attempts = r.attempts + 1
		WHERE r.outcome = 'accepted' OR (r.outcome IN ('trying', 'unclear') AND r.tried_at < clock_timestamp() - make_interval(secs => $3))
		RETURNING 1`, boxID, fingerprint, unclearRetry.Seconds()).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim box repair: %w", err)
	}
	return true, nil
}

// Record : voir Trials.
func (s Store) Record(ctx context.Context, ws, boxID, fingerprint, outcome, previous string) error {
	db, err := s.DB(ctx, ws)
	if err != nil {
		return fmt.Errorf("workspace connection: %w", err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO veridian_box_repair AS r (integration_id, sending_fingerprint, outcome, previous_password) VALUES ($1, $2, $3, $4)
		ON CONFLICT ON CONSTRAINT veridian_box_repair_pkey DO UPDATE SET outcome = EXCLUDED.outcome, tried_at = clock_timestamp(),
			previous_password = CASE WHEN EXCLUDED.previous_password = '' THEN r.previous_password ELSE EXCLUDED.previous_password END`,
		boxID, fingerprint, outcome, previous)
	if err != nil {
		return fmt.Errorf("record box repair: %w", err)
	}
	return nil
}

// fingerprint : empreinte à clé d'un mot de passe. Sans la clé de l'instance, elle ne permet pas de le retrouver.
func fingerprint(secret, password string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("boxpassword\x00" + password))
	return hex.EncodeToString(m.Sum(nil))
}

package opposition

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Store : la table veridian_contact_opposition d'un espace (V111). Une ligne par contact. Une opposition active bloque
// tout envoi commercial de l'espace vers ce contact (garde de file, suppression.Checker).

// Row : une opposition telle que stockée. Phrase est CHIFFRÉE (même clé que le corps des mails).
type Row struct {
	Email           string
	OpposedAt       time.Time
	SourceMessageID string
	Motif           string
	PhraseChiffree  string
	AnnuleeAt       *time.Time
	AnnuleePar      string
}

// Active dit si le contact a une opposition non annulée dans l'espace.
func Active(ctx context.Context, db *sql.DB, email string) (bool, error) {
	var one int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM veridian_contact_opposition WHERE contact_email = $1 AND annulee_at IS NULL LIMIT 1`, strings.ToLower(strings.TrimSpace(email))).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Record pose une opposition. Une opposition déjà active n'est pas remplacée (la première gagne). Une opposition annulée
// est rouverte par une NOUVELLE réponse : l'annulation précédente disparaît avec elle. Rend true si une ligne a été posée.
func Record(ctx context.Context, db *sql.DB, email, sourceMessageID, motif, phraseChiffree string, at time.Time) (bool, error) {
	res, err := db.ExecContext(ctx, `INSERT INTO veridian_contact_opposition
			(contact_email, opposed_at, source_message_id, motif, phrase_chiffree)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT ON CONSTRAINT veridian_contact_opposition_pk DO UPDATE SET
			opposed_at = EXCLUDED.opposed_at, source_message_id = EXCLUDED.source_message_id, motif = EXCLUDED.motif,
			phrase_chiffree = EXCLUDED.phrase_chiffree, annulee_at = NULL, annulee_par = ''
		WHERE veridian_contact_opposition.annulee_at IS NOT NULL`,
		email, at, sourceMessageID, motif, phraseChiffree)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Get rend l'opposition d'un contact (active ou annulée), nil si aucune.
func Get(ctx context.Context, db *sql.DB, email string) (*Row, error) {
	var r Row
	var annulee sql.NullTime
	err := db.QueryRowContext(ctx, `SELECT contact_email, opposed_at, source_message_id, motif, phrase_chiffree, annulee_at, annulee_par
		FROM veridian_contact_opposition WHERE contact_email = $1`, email).
		Scan(&r.Email, &r.OpposedAt, &r.SourceMessageID, &r.Motif, &r.PhraseChiffree, &annulee, &r.AnnuleePar)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if annulee.Valid {
		t := annulee.Time.UTC()
		r.AnnuleeAt = &t
	}
	r.OpposedAt = r.OpposedAt.UTC()
	return &r, nil
}

// Annuler lève une opposition active, en gardant qui et quand. Rend false si aucune opposition active n'existe.
// Annuler ne relance aucun envoi : la file et les séquences restent telles quelles.
func Annuler(ctx context.Context, db *sql.DB, email, par string, at time.Time) (bool, error) {
	res, err := db.ExecContext(ctx, `UPDATE veridian_contact_opposition SET annulee_at = $3, annulee_par = $2
		WHERE contact_email = $1 AND annulee_at IS NULL`, email, par, at)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// EffacerPhrasesOrphelines vide la phrase gardée des oppositions dont le contact n'existe plus dans l'espace (effacement
// demandé, contact supprimé). La LIGNE reste : sans elle, un import recontacterait la personne. Pas de déclencheur sur
// contacts (verrou DDL sur la table partagée) : le worker balaie à chaque tour, par lots. Rend le nombre de lignes vidées.
func EffacerPhrasesOrphelines(ctx context.Context, db *sql.DB) (int64, error) {
	res, err := db.ExecContext(ctx, `UPDATE veridian_contact_opposition o SET phrase_chiffree = ''
		WHERE o.contact_email IN (
			SELECT o2.contact_email FROM veridian_contact_opposition o2
			WHERE o2.phrase_chiffree <> '' AND NOT EXISTS (SELECT 1 FROM contacts c WHERE c.email = o2.contact_email)
			LIMIT 500)`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

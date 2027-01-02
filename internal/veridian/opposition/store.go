package opposition

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/refus"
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

// MotifGarde : l'opposition vient d'un refus gardé après l'effacement de la fiche (fiche 136).
const MotifGarde = "garde_apres_effacement"

// Active dit si le contact a une opposition non annulée dans l'espace.
func Active(ctx context.Context, db *sql.DB, email string) (bool, error) {
	var active bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM veridian_contact_opposition WHERE contact_email = $1 AND annulee_at IS NULL)
		OR EXISTS (SELECT 1 FROM veridian_refus WHERE empreinte = `+refus.EmpreinteSQL("$1::text")+` AND motif = 'opposition')`,
		strings.ToLower(strings.TrimSpace(email))).Scan(&active)
	return active, err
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
	if errors.Is(err, sql.ErrNoRows) || (err == nil && annulee.Valid) {
		// Fiche effacée depuis (fiche 136) : le refus gardé vaut opposition, sans phrase ni message.
		le, errRefus := refus.Date(ctx, db, email, refus.Opposition)
		if errRefus != nil {
			return nil, errRefus
		}
		if !le.IsZero() {
			return &Row{Email: email, OpposedAt: le, Motif: MotifGarde}, nil
		}
	}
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
	if err != nil {
		return false, err
	}
	garde, err := refus.Lever(ctx, db, email, refus.Opposition)
	return n > 0 || garde, err
}

// EffacerPhrasesOrphelines vide la phrase gardée des oppositions dont le contact n'existe plus dans l'espace (effacement
// demandé, contact supprimé). La LIGNE reste : sans elle, un import recontacterait la personne. Pas de déclencheur sur
// contacts (verrou DDL sur la table partagée) : le balayage tourne une fois par heure (Worker.effacer), par lots de 50.
//
// Casse : les contacts sont normalisés en minuscules au décodage (domain.NormalizeEmail), mais ce n'est pas garanti sur
// tous les chemins d'écriture. Le balayage compare donc en minuscules des deux côtés : un contact présent sous une
// autre casse garde sa phrase. Le second test ne coûte un parcours de contacts que pour les candidats sans correspondance exacte.
func EffacerPhrasesOrphelines(ctx context.Context, db *sql.DB) (int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT contact_email FROM veridian_contact_opposition
		WHERE phrase_chiffree <> '' ORDER BY contact_email LIMIT 50`)
	if err != nil {
		return 0, err
	}
	var candidats []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			rows.Close()
			return 0, err
		}
		candidats = append(candidats, e)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	var vides int64
	for _, e := range candidats {
		var present bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM contacts WHERE email = $1)
			OR EXISTS (SELECT 1 FROM contacts WHERE lower(email) = $1)`, e).Scan(&present)
		if err != nil {
			return vides, err
		}
		if present {
			continue
		}
		res, err := db.ExecContext(ctx, `UPDATE veridian_contact_opposition SET phrase_chiffree = '' WHERE contact_email = $1 AND phrase_chiffree <> ''`, e)
		if err != nil {
			return vides, err
		}
		n, _ := res.RowsAffected()
		vides += n
	}
	return vides, nil
}

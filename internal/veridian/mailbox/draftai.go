package mailbox

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/lib/pq"
)

// Brouillons de réponse préparés par l'IA du client (fiche 84, Brique 1) et consignes de rédaction (Brique 2).
// Le brouillon vit dans le dossier Drafts, comme tout brouillon ; sa métadonnée (origine, message auquel il répond) vit à part.

// Origines d'un brouillon.
const (
	DraftOriginHuman = "humain"
	DraftOriginIA    = "ia"
)

// DraftMeta : ce que l'API sait d'un brouillon en plus de ses octets.
type DraftMeta struct {
	Origin          string
	SourceMessageID string // id du message reçu auquel il répond ; "" si aucun
}

// DraftRecord : un brouillon de la boîte, avec son origine. Raw : message RFC 822 déchiffré.
type DraftRecord struct {
	ProfileID       string
	UID             int64
	Origin          string
	SourceMessageID string
	InternalAt      time.Time
	Size            int64
	Raw             []byte
}

// ErrDraftExists : un brouillon existe déjà pour ce message reçu. ID : le sien (profil:uid).
type ErrDraftExists struct{ ID string }

func (e *ErrDraftExists) Error() string { return "un brouillon existe déjà pour ce message" }

// DraftAppendMeta range un brouillon avec son origine. Refuse (ErrDraftExists) un second brouillon pour le même message reçu,
// sous verrou : deux créations simultanées n'en font pas deux.
func (s *Store) DraftAppendMeta(ctx context.Context, ws, profileID string, raw []byte, flags []string, at time.Time, meta DraftMeta) (int64, error) {
	return s.draftAppend(ctx, ws, profileID, raw, flags, at, &meta)
}

func insertDraftMeta(ctx context.Context, tx *sql.Tx, profileID string, uid int64, meta DraftMeta) error {
	if meta.Origin != DraftOriginHuman && meta.Origin != DraftOriginIA {
		return errors.New("origine de brouillon inconnue")
	}
	if meta.SourceMessageID != "" {
		// Clé par ESPACE (session partagée, fiche 119) : un même Message-ID reçu par deux clients ne doit pas les faire s'attendre.
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('draft-source:' || COALESCE(NULLIF(current_setting('app.workspace_id', true), ''), current_database()) || ':' || $1::text))`, meta.SourceMessageID); err != nil {
			return err
		}
		var pid string
		var puid int64
		err := tx.QueryRowContext(ctx, `SELECT profile_id, uid FROM veridian_mail_draft WHERE source_message_id = $1 LIMIT 1`,
			meta.SourceMessageID).Scan(&pid, &puid)
		if err == nil {
			return &ErrDraftExists{ID: pid + ":" + strconv.FormatInt(puid, 10)}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE veridian_mail_draft SET origin = $3, source_message_id = $4
		WHERE profile_id = $1 AND uid = $2`, profileID, uid, meta.Origin, meta.SourceMessageID)
	return err
}

// DraftList rend les brouillons d'une boîte (profileID) ou de tout l'espace (profileID vide), du plus ancien au plus récent.
// Un brouillon déposé par IMAP vaut « humain », sans message source.
func (s *Store) DraftList(ctx context.Context, ws, profileID string) ([]DraftRecord, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT d.profile_id, d.uid, d.raw_eml, d.size_bytes, d.internal_at,
		d.origin, d.source_message_id
		FROM veridian_mail_draft d
		WHERE ($1 = '' OR d.profile_id = $1)
		ORDER BY d.internal_at, d.profile_id, d.uid`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DraftRecord
	for rows.Next() {
		var r DraftRecord
		var enc sql.NullString
		if err := rows.Scan(&r.ProfileID, &r.UID, &enc, &r.Size, &r.InternalAt, &r.Origin, &r.SourceMessageID); err != nil {
			return nil, err
		}
		plain, err := s.open(ws, enc)
		if err != nil {
			return nil, err
		}
		r.Raw = []byte(plain)
		out = append(out, r)
	}
	return out, rows.Err()
}

// DraftSourceIDs rend l'ensemble des messages reçus qui ont déjà un brouillon dans l'espace.
func (s *Store) DraftSourceIDs(ctx context.Context, ws string) (map[string]bool, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT source_message_id FROM veridian_mail_draft WHERE source_message_id <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// DraftRules : consignes de rédaction d'une boîte, ou de l'espace (profile_id vide).
type DraftRules struct {
	Ton                   string
	Longueur              string
	Offre                 string
	Signature             string
	TiretCadratinInterdit bool
	PhrasesInterdites     []string
	Cas                   []string
	Consignes             string
	UpdatedAt             time.Time
	UpdatedBy             string
}

// DraftRulesRow lit les consignes enregistrées pour une boîte (profileID) ou pour l'espace (""). Nil si aucune.
func (s *Store) DraftRulesRow(ctx context.Context, ws, profileID string) (*DraftRules, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return nil, err
	}
	var r DraftRules
	err = db.QueryRowContext(ctx, `SELECT ton, longueur, offre, signature, tiret_cadratin_interdit, phrases_interdites, cas,
		consignes, updated_at, updated_by FROM veridian_mail_draft_rules WHERE profile_id = $1`, profileID).Scan(
		&r.Ton, &r.Longueur, &r.Offre, &r.Signature, &r.TiretCadratinInterdit, pq.Array(&r.PhrasesInterdites), pq.Array(&r.Cas),
		&r.Consignes, &r.UpdatedAt, &r.UpdatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// DraftRulesSet enregistre les consignes d'une boîte ou de l'espace (remplace la version précédente en entier).
func (s *Store) DraftRulesSet(ctx context.Context, ws, profileID string, r DraftRules, by string) error {
	db, err := s.db(ctx, ws)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO veridian_mail_draft_rules (profile_id, ton, longueur, offre, signature,
		tiret_cadratin_interdit, phrases_interdites, cas, consignes, updated_at, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW(), $10)
		ON CONFLICT ON CONSTRAINT veridian_mail_draft_rules_pkey DO UPDATE SET ton = EXCLUDED.ton, longueur = EXCLUDED.longueur, offre = EXCLUDED.offre,
		signature = EXCLUDED.signature, tiret_cadratin_interdit = EXCLUDED.tiret_cadratin_interdit,
		phrases_interdites = EXCLUDED.phrases_interdites, cas = EXCLUDED.cas, consignes = EXCLUDED.consignes,
		updated_at = NOW(), updated_by = EXCLUDED.updated_by`,
		profileID, r.Ton, r.Longueur, r.Offre, r.Signature, r.TiretCadratinInterdit, pq.Array(nonNilStr(r.PhrasesInterdites)),
		pq.Array(nonNilStr(r.Cas)), r.Consignes, by)
	return err
}

// DraftRulesReset retire les consignes propres à une boîte : elle reprend celles de l'espace.
func (s *Store) DraftRulesReset(ctx context.Context, ws, profileID string) error {
	db, err := s.db(ctx, ws)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM veridian_mail_draft_rules WHERE profile_id = $1 AND profile_id <> ''`, profileID)
	return err
}

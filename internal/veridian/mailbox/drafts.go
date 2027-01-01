package mailbox

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/lib/pq"
)

// Brouillons de la boîte (fiche 84, dossier « Drafts »). Stockés pour de vrai, à part des messages : APPEND range le brut,
// FETCH le rend à l'identique, STORE \Deleted + EXPUNGE (ou MOVE vers la corbeille) l'efface définitivement.

// MaxDrafts : nombre de brouillons par boîte. MaxDraftBytes : taille cumulée des brouillons d'une boîte.
const (
	MaxDrafts     = 500
	MaxDraftBytes = 100 << 20
)

// draftCountMax et draftBytesMax : bornes effectives. Les tests les abaissent pour éprouver le refus sans écrire 500 messages.
var (
	draftCountMax int64 = MaxDrafts
	draftBytesMax int64 = MaxDraftBytes
)

var (
	// ErrDraftsFull : la boîte a déjà MaxDrafts brouillons.
	ErrDraftsFull = errors.New("trop de brouillons dans cette boite")
	// ErrDraftsBytes : le brouillon dépasserait MaxDraftBytes pour la boîte.
	ErrDraftsBytes = errors.New("brouillons trop volumineux pour cette boite")
	// ErrDraftTooBig : le brouillon dépasse MaxRawBytes.
	ErrDraftTooBig = errors.New("brouillon trop volumineux")
	// ErrDraftEmpty : rien à ranger.
	ErrDraftEmpty = errors.New("brouillon vide")
)

// draftUIDs lit les identifiants de brouillon (uid en décimal). Un identifiant illisible est ignoré.
func draftUIDs(ids []string) pq.Int64Array {
	out := make(pq.Int64Array, 0, len(ids))
	for _, id := range ids {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	return out
}

// DraftIndex rend les brouillons d'une boîte par numéro croissant, et son prochain numéro (UIDNEXT), qui ne redescend jamais.
func (s *Store) DraftIndex(ctx context.Context, ws, profileID string) ([]BoxEntry, int64, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return nil, 0, err
	}
	next := int64(1)
	err = db.QueryRowContext(ctx, `SELECT next_uid FROM veridian_mail_draft_box WHERE profile_id = $1`, profileID).Scan(&next)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, 0, err
	}
	rows, err := db.QueryContext(ctx, `SELECT uid, internal_at, size_bytes, flags FROM veridian_mail_draft
		WHERE profile_id = $1 ORDER BY uid`, profileID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []BoxEntry
	for rows.Next() {
		var e BoxEntry
		var uid int64
		if err := rows.Scan(&uid, &e.At, &e.Size, pq.Array(&e.Flags)); err != nil {
			return nil, 0, err
		}
		e.Seq = uid
		e.ID = strconv.FormatInt(uid, 10)
		out = append(out, e)
	}
	return out, next, rows.Err()
}

// DraftRaw rend les octets (déchiffrés) des brouillons demandés. Un identifiant absent ou d'une autre boîte est ignoré.
func (s *Store) DraftRaw(ctx context.Context, ws, profileID string, ids []string) (map[string][]byte, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT uid, raw_eml FROM veridian_mail_draft WHERE profile_id = $1 AND uid = ANY($2)`,
		profileID, draftUIDs(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]byte{}
	for rows.Next() {
		var uid int64
		var enc sql.NullString
		if err := rows.Scan(&uid, &enc); err != nil {
			return nil, err
		}
		plain, err := s.open(ws, enc)
		if err != nil {
			return nil, err
		}
		out[strconv.FormatInt(uid, 10)] = []byte(plain)
	}
	return out, rows.Err()
}

// DraftAppend range un brouillon neuf et rend son uid. Les bornes (nombre, taille cumulée) se vérifient sous verrou de la boîte :
// deux dépôts simultanés ne peuvent pas dépasser la borne. Un refus ne consomme aucun numéro.
func (s *Store) DraftAppend(ctx context.Context, ws, profileID string, raw []byte, flags []string, at time.Time) (int64, error) {
	return s.draftAppend(ctx, ws, profileID, raw, flags, at, nil)
}

// draftAppend range le brouillon et, si meta n'est pas nil, son origine, dans la même transaction (fiche 84, Brique 1).
func (s *Store) draftAppend(ctx context.Context, ws, profileID string, raw []byte, flags []string, at time.Time, meta *DraftMeta) (int64, error) {
	if len(raw) == 0 {
		return 0, ErrDraftEmpty
	}
	if len(raw) > MaxRawBytes {
		return 0, ErrDraftTooBig
	}
	enc, err := s.seal(ws, string(raw))
	if err != nil {
		return 0, err
	}
	db, err := s.db(ctx, ws)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO veridian_mail_draft_box (profile_id, next_uid) VALUES ($1, 1)
		ON CONFLICT ON CONSTRAINT veridian_mail_draft_box_pkey DO NOTHING`, profileID); err != nil {
		return 0, err
	}
	var uid int64
	if err := tx.QueryRowContext(ctx, `SELECT next_uid FROM veridian_mail_draft_box WHERE profile_id = $1 FOR UPDATE`,
		profileID).Scan(&uid); err != nil {
		return 0, err
	}
	var n, total int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM veridian_mail_draft
		WHERE profile_id = $1`, profileID).Scan(&n, &total); err != nil {
		return 0, err
	}
	if n >= draftCountMax {
		return 0, ErrDraftsFull
	}
	if total+int64(len(raw)) > draftBytesMax {
		return 0, ErrDraftsBytes
	}
	if _, err := tx.ExecContext(ctx, `UPDATE veridian_mail_draft_box SET next_uid = next_uid + 1 WHERE profile_id = $1`,
		profileID); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO veridian_mail_draft (profile_id, uid, raw_eml, size_bytes, flags, internal_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, profileID, uid, enc, int64(len(raw)), pq.Array(nonNilStr(flags)), at); err != nil {
		return 0, err
	}
	if meta != nil {
		if err := insertDraftMeta(ctx, tx, profileID, uid, *meta); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return uid, nil
}

// DraftSetFlags remplace les drapeaux d'un brouillon de la boîte ; un identifiant absent est sans effet.
func (s *Store) DraftSetFlags(ctx context.Context, ws, profileID, id string, flags []string) error {
	db, err := s.db(ctx, ws)
	if err != nil {
		return err
	}
	ids := draftUIDs([]string{id})
	if len(ids) == 0 {
		return ErrNotFound
	}
	_, err = db.ExecContext(ctx, `UPDATE veridian_mail_draft SET flags = $3 WHERE profile_id = $1 AND uid = $2`,
		profileID, ids[0], pq.Array(nonNilStr(flags)))
	return err
}

// DraftDelete efface définitivement un brouillon de la boîte ; un identifiant absent est sans effet.
func (s *Store) DraftDelete(ctx context.Context, ws, profileID, id string) error {
	db, err := s.db(ctx, ws)
	if err != nil {
		return err
	}
	ids := draftUIDs([]string{id})
	if len(ids) == 0 {
		return ErrNotFound
	}
	_, err = db.ExecContext(ctx, `DELETE FROM veridian_mail_draft WHERE profile_id = $1 AND uid = $2`, profileID, ids[0])
	return err
}

package mailbox

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"
)

// Intérêt des réponses (fiche 104, contrat veridian-classifieur v1). Colonnes interest_* sur veridian_mail_message ;
// seul le worker écrit ces colonnes (SaveInterest). Le texte passé au service est le corps sans citations, déchiffré ici.

// LabelAuto : label d'une auto-réponse (score NULL, n'exprime aucun intérêt).
const LabelAuto = "auto_reponse"

// maxInterestText : caractères envoyés au service par message (le service tronque à 20 000 aussi).
const maxInterestText = 20000

// InterestItem : un message à classer.
type InterestItem struct {
	ID      string
	Subject string
	Text    string
}

// InterestResult : ce que le service a rendu pour un message.
type InterestResult struct {
	ID    string
	Label string
	Score *float64
	Probs map[string]float64
	Model string
}

// pendingKinds : natures classées par le service (contrat : reply_human, reply_auto, other).
const pendingKinds = `'reply_human', 'reply_auto', 'other'`

// pendingScope : seuls les entrants de prospect sont classés (fiche 105). Une ligne NULL (pas encore calculée) reste classée.
const pendingScope = `prospect IS NOT FALSE`

// PendingInterest rend jusqu'à limit réponses non classées, de la plus récente à la plus ancienne. Une copie (duplicate_of)
// n'est jamais classée : c'est l'original qui porte l'intérêt.
func (s *Store) PendingInterest(ctx context.Context, ws string, limit int) ([]InterestItem, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 32
	}
	rows, err := db.QueryContext(ctx, `SELECT id, subject, body_text FROM veridian_mail_message
		WHERE direction = 'in' AND interest_at IS NULL AND duplicate_of IS NULL AND kind IN (`+pendingKinds+`) AND `+pendingScope+`
		ORDER BY occurred_at DESC, seq DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InterestItem
	for rows.Next() {
		var (
			it InterestItem
			bt sql.NullString
		)
		if err := rows.Scan(&it.ID, &it.Subject, &bt); err != nil {
			return nil, err
		}
		body, err := s.open(ws, bt)
		if err != nil {
			return nil, fmt.Errorf("déchiffrement du texte: %w", err)
		}
		it.Text = ReplyText(body, maxInterestText)
		out = append(out, it)
	}
	return out, rows.Err()
}

// OldestPendingInterest rend la date de la plus ancienne réponse non classée (nil si rien n'attend) : mesure du retard.
func (s *Store) OldestPendingInterest(ctx context.Context, ws string) (*time.Time, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return nil, err
	}
	var t sql.NullTime
	err = db.QueryRowContext(ctx, `SELECT MIN(occurred_at) FROM (SELECT occurred_at FROM veridian_mail_message
		WHERE direction = 'in' AND interest_at IS NULL AND duplicate_of IS NULL AND kind IN (`+pendingKinds+`) AND `+pendingScope+`
		ORDER BY occurred_at ASC LIMIT 1) x`).Scan(&t)
	if err != nil || !t.Valid {
		return nil, err
	}
	v := t.Time
	return &v, nil
}

// SaveInterest écrit le résultat d'un lot. Un id inconnu ou déjà classé ne compte pas comme erreur (course avec une
// autre instance) : il n'est simplement pas mis à jour. Rend le nombre de lignes écrites.
func (s *Store) SaveInterest(ctx context.Context, ws string, res []InterestResult) (int64, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var n int64
	for _, r := range res {
		probs, _ := json.Marshal(r.Probs)
		var score any
		if r.Score != nil {
			score = *r.Score
		}
		out, err := tx.ExecContext(ctx, `UPDATE veridian_mail_message SET interest_label=$2, interest_score=$3,
			interest_probs=$4, interest_model=$5, interest_at=NOW() WHERE id=$1 AND interest_at IS NULL`,
			r.ID, r.Label, score, string(probs), r.Model)
		if err != nil {
			return 0, err
		}
		k, _ := out.RowsAffected()
		n += k
	}
	return n, tx.Commit()
}

// MarkRefused marque un élément que le service a refusé seul (400, 413) : il sort de la file, sans label ni score, et
// reste visible avec son motif (interest_model = refus:<code>). Une panne ou une mauvaise configuration ne marque rien.
func (s *Store) MarkRefused(ctx context.Context, ws, id string, code int) error {
	db, err := s.db(ctx, ws)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE veridian_mail_message SET interest_label=NULL, interest_score=NULL,
		interest_probs=NULL, interest_model=$2, interest_at=NOW() WHERE id=$1 AND interest_at IS NULL`,
		id, fmt.Sprintf("refus:%d", code))
	return err
}

// InterestCursor : curseur des listes triées par intérêt (score, date, seq), score NULL compté -1.
type InterestCursor struct {
	S float64   `json:"s"`
	T time.Time `json:"t"`
	Q int64     `json:"q"`
}

// EncodeInterestCursor / DecodeInterestCursor : curseur opaque.
func EncodeInterestCursor(c InterestCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeInterestCursor lit un curseur ; illisible = ErrInvalidCursor.
func DecodeInterestCursor(s string) (InterestCursor, error) {
	var c InterestCursor
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &c) != nil {
		return c, ErrInvalidCursor
	}
	return c, nil
}

// interestOrder : ordre des listes par intérêt, identique à l'index idx_vmm_interest_open.
const interestOrder = " ORDER BY COALESCE(interest_score, -1) DESC, occurred_at DESC, seq DESC"

// interestWhere ajoute les filtres propres à l'intérêt (label, score minimum) à la clause de Filter.
func (f Filter) interestWhere(args *[]any, w []string) []string {
	if f.InterestMin != nil {
		*args = append(*args, *f.InterestMin)
		w = append(w, fmt.Sprintf("interest_score >= $%d", len(*args)))
	}
	if len(f.Labels) > 0 {
		*args = append(*args, pq.Array(f.Labels))
		w = append(w, fmt.Sprintf("interest_label = ANY($%d)", len(*args)))
	}
	if len(f.ExcludeLabels) > 0 {
		*args = append(*args, pq.Array(f.ExcludeLabels))
		w = append(w, fmt.Sprintf("COALESCE(interest_label, '') <> ALL($%d)", len(*args)))
	}
	return w
}

// listByInterest : messages.list avec sort=interest. Même périmètre que List (copies exclues, curseur), tri par intérêt.
func (s *Store) listByInterest(ctx context.Context, ws string, db *sql.DB, f Filter) ([]Summary, string, error) {
	var args []any
	base := f
	base.Sort = ""
	where := base.where(&args, !f.BodySearch)
	var conds []string
	if strings.HasPrefix(where, " WHERE ") {
		conds = append(conds, strings.TrimPrefix(where, " WHERE "))
	}
	conds = f.interestWhere(&args, conds)
	if f.Cursor != "" {
		c, err := DecodeInterestCursor(f.Cursor)
		if err != nil {
			return nil, "", err
		}
		args = append(args, c.S, c.T, c.Q)
		n := len(args)
		conds = append(conds, fmt.Sprintf("(COALESCE(interest_score, -1), occurred_at, seq) < ($%d, $%d, $%d)", n-2, n-1, n))
	}
	q := `SELECT ` + summaryColumns + ` FROM veridian_mail_message`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, f.Limit+1)
	rows, err := db.QueryContext(ctx, q+interestOrder+fmt.Sprintf(" LIMIT $%d", len(args)), args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out, err := s.scanSummaries(ws, rows, f.WithText)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > f.Limit {
		out = out[:f.Limit]
		last := out[len(out)-1]
		c := InterestCursor{S: -1, T: last.OccurredAt, Q: last.Seq}
		if last.InterestScore != nil {
			c.S = float64(*last.InterestScore)
		}
		next = EncodeInterestCursor(c)
	}
	return out, next, nil
}

// PriorityFilter : critères de mail.priorities.
type PriorityFilter struct {
	MailboxID    string
	Since, Until *time.Time
	Limit        int
	Cursor       string
}

// Priority : une réponse non traitée, classée ou en attente de classement.
type Priority struct {
	ID           string
	Seq          int64
	ThreadID     string
	ProfileID    string
	ContactEmail string
	From         string
	Subject      string
	Preview      string
	OccurredAt   time.Time
	Label        string
	Score        *float64
	Model        string
	// Origine : notre message d'origine (fiche 105).
	Origine *Origine
}

// Priorities : réponses humaines non traitées (hors auto-réponses), triées par score décroissant puis date. Les messages
// pas encore classés sortent en fin de liste, sans label. Copies exclues.
func (s *Store) Priorities(ctx context.Context, ws string, f PriorityFilter) ([]Priority, string, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return nil, "", err
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	conds := []string{
		"direction = 'in'", "handled_at IS NULL", "duplicate_of IS NULL",
		// Une réponse de prospect part en priorité, « reply_human » ou « other » (fiche 105). Une newsletter (hors prospection)
		// n'y entre jamais (01/12/2026 : une newsletter Bouygues remontait en pas_interesse 47) ; elle reste lisible en hors prospection.
		"kind IN ('reply_human', 'other')", "prospect IS NOT FALSE", "COALESCE(interest_label, '') <> '" + LabelAuto + "'",
	}
	var args []any
	if f.MailboxID != "" {
		args = append(args, f.MailboxID)
		conds = append(conds, fmt.Sprintf("(profile_id = $%d OR mailbox_integration_id = $%d)", len(args), len(args)))
	}
	if f.Since != nil {
		args = append(args, *f.Since)
		conds = append(conds, fmt.Sprintf("occurred_at >= $%d", len(args)))
	}
	if f.Until != nil {
		args = append(args, *f.Until)
		conds = append(conds, fmt.Sprintf("occurred_at < $%d", len(args)))
	}
	if f.Cursor != "" {
		c, err := DecodeInterestCursor(f.Cursor)
		if err != nil {
			return nil, "", err
		}
		args = append(args, c.S, c.T, c.Q)
		n := len(args)
		conds = append(conds, fmt.Sprintf("(COALESCE(interest_score, -1), occurred_at, seq) < ($%d, $%d, $%d)", n-2, n-1, n))
	}
	args = append(args, f.Limit+1)
	q := `SELECT id, seq, thread_id, profile_id, contact_email, from_addr, subject, body_text, occurred_at,
		interest_label, interest_score, interest_model FROM veridian_mail_message WHERE ` + strings.Join(conds, " AND ") +
		interestOrder + fmt.Sprintf(" LIMIT $%d", len(args))
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []Priority
	for rows.Next() {
		var (
			p                     Priority
			profile, label, model sql.NullString
			bt                    sql.NullString
			score                 sql.NullFloat64
		)
		if err := rows.Scan(&p.ID, &p.Seq, &p.ThreadID, &profile, &p.ContactEmail, &p.From, &p.Subject, &bt, &p.OccurredAt,
			&label, &score, &model); err != nil {
			return nil, "", err
		}
		body, err := s.open(ws, bt)
		if err != nil {
			return nil, "", fmt.Errorf("déchiffrement de l'aperçu: %w", err)
		}
		p.ProfileID, p.Label, p.Model = profile.String, label.String, model.String
		if score.Valid {
			v := score.Float64
			p.Score = &v
		}
		p.Preview = Preview(body, 180)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	ids := make([]string, 0, len(out))
	for _, p := range out {
		ids = append(ids, p.ID)
	}
	orig, err := s.originesOf(ctx, ws, db, ids)
	if err != nil {
		return nil, "", err
	}
	for i := range out {
		if o, ok := orig[out[i].ID]; ok {
			oc := o
			out[i].Origine = &oc
		}
	}
	next := ""
	if len(out) > f.Limit {
		out = out[:f.Limit]
		last := out[len(out)-1]
		c := InterestCursor{S: -1, T: last.OccurredAt, Q: last.Seq}
		if last.Score != nil {
			c.S = *last.Score
		}
		next = EncodeInterestCursor(c)
	}
	return out, next, nil
}

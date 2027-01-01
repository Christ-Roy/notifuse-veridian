package repository

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/journaldecisions"
)

// Veridian fork (fiche 62, lot 1) : journal des decisions d'envoi, table
// journaldecisions.Table de la base du workspace (V62, partitionné par semaine depuis V99).
//
// Conservation (25/12/2026) : le journal vit dans journaldecisions.Table, partitionné par
// semaine. Au plus une fois toutes les 6 h par workspace, à l'écriture, une passe crée les
// semaines à venir et retire d'un coup celles qui ont passé 30 jours (la place revient au
// disque, ce que le DELETE de l'ancienne table ne faisait pas).

const (
	veridianDecisionMaintainEvery = 6 * time.Hour
	veridianDecisionDefaultLimit  = 50
	veridianDecisionMaxLimit      = 200
)

type veridianSendDecisionRepository struct {
	workspaceRepo domain.WorkspaceRepository
	db            *sql.DB // tests
	now           func() time.Time
	mu            sync.Mutex
	maintained    map[string]time.Time
}

// NewVeridianSendDecisionRepository cree le depot du journal des decisions.
func NewVeridianSendDecisionRepository(workspaceRepo domain.WorkspaceRepository) domain.VeridianSendDecisionRepository {
	return &veridianSendDecisionRepository{workspaceRepo: workspaceRepo}
}

// NewVeridianSendDecisionRepositoryWithDB cree le depot sur une connexion directe (tests).
func NewVeridianSendDecisionRepositoryWithDB(db *sql.DB) domain.VeridianSendDecisionRepository {
	return &veridianSendDecisionRepository{db: db}
}

func (r *veridianSendDecisionRepository) conn(ctx context.Context, workspaceID string) (*sql.DB, error) {
	if r.db != nil {
		return r.db, nil
	}
	return r.workspaceRepo.GetConnection(ctx, workspaceID)
}

func nullIfEmpty(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// Insert ecrit une decision puis, de temps en temps, applique la retention.
func (r *veridianSendDecisionRepository) Insert(ctx context.Context, workspaceID string, d *domain.VeridianSendDecision) error {
	db, err := r.conn(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}
	var trace interface{}
	if d.Trace != nil {
		b, err := json.Marshal(d.Trace)
		if err != nil {
			return fmt.Errorf("failed to marshal decision trace: %w", err)
		}
		trace = b
	}
	var until sql.NullTime
	if d.Until != nil {
		until = sql.NullTime{Time: *d.Until, Valid: true}
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO `+journaldecisions.Table+`
			(id, at, entry_id, message_id, contact_email, automation_id, node_id, outcome, reason, detail, until, profile_id, sampled, trace)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		d.ID, d.At, nullIfEmpty(d.EntryID), nullIfEmpty(d.MessageID), d.ContactEmail,
		nullIfEmpty(d.AutomationID), nullIfEmpty(d.NodeID), d.Outcome, nullIfEmpty(d.Reason),
		nullIfEmpty(d.Detail), until, nullIfEmpty(d.ProfileID), d.Sampled, trace)
	if err != nil {
		return fmt.Errorf("failed to insert send decision: %w", err)
	}
	r.maintain(ctx, workspaceID, db)
	return nil
}

// maintain : la passe de conservation, au plus une fois toutes les 6 h par workspace. Best-effort : une erreur est
// rendue au prochain passage (aucune écriture n'en dépend, la partition de secours reçoit tout).
func (r *veridianSendDecisionRepository) maintain(ctx context.Context, workspaceID string, db *sql.DB) {
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	r.mu.Lock()
	if r.maintained == nil {
		r.maintained = map[string]time.Time{}
	}
	last, seen := r.maintained[workspaceID]
	if seen && now.Sub(last) < veridianDecisionMaintainEvery {
		r.mu.Unlock()
		return
	}
	r.maintained[workspaceID] = now
	r.mu.Unlock()
	if p, ok := r.workspaceRepo.(veridianPlacement); ok {
		if shared, err := p.VeridianIsShared(ctx, workspaceID); shared || err != nil {
			return // base partagée : les partitions s'entretiennent une fois pour tous, en propriétaire (sharedspace/boot, fiche 119)
		}
	}
	_, _ = journaldecisions.Maintain(ctx, db, now)
}

func encodeDecisionCursor(at time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id))
}

func decodeDecisionCursor(c string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, "", fmt.Errorf("invalid cursor")
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return time.Time{}, "", fmt.Errorf("invalid cursor")
	}
	at, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, "", fmt.Errorf("invalid cursor")
	}
	return at, parts[1], nil
}

// List rend les decisions, les plus recentes d'abord.
func (r *veridianSendDecisionRepository) List(ctx context.Context, workspaceID string, f domain.VeridianSendDecisionFilter) ([]*domain.VeridianSendDecision, string, error) {
	db, err := r.conn(ctx, workspaceID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to get database connection: %w", err)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = veridianDecisionDefaultLimit
	}
	if limit > veridianDecisionMaxLimit {
		limit = veridianDecisionMaxLimit
	}

	var where []string
	var args []interface{}
	add := func(cond string, v interface{}) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if f.AutomationID != "" {
		add("automation_id = ?", f.AutomationID)
	}
	if f.NodeID != "" {
		add("node_id = ?", f.NodeID)
	}
	if f.Email != "" {
		add("contact_email = ?", strings.ToLower(strings.TrimSpace(f.Email)))
	}
	if f.EntryID != "" {
		add("entry_id = ?", f.EntryID)
	}
	if f.Reason != "" {
		add("reason = ?", f.Reason)
	}
	if f.Outcome != "" {
		add("outcome = ?", f.Outcome)
	}
	if f.Since != nil {
		add("at >= ?", *f.Since)
	}
	if f.Cursor != "" {
		at, id, err := decodeDecisionCursor(f.Cursor)
		if err != nil {
			return nil, "", err
		}
		args = append(args, at, id)
		where = append(where, fmt.Sprintf("(at, id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	cond := ""
	if len(where) > 0 {
		cond = "WHERE " + strings.Join(where, " AND ")
	}
	traceCol := "NULL::jsonb"
	if f.WithTrace {
		traceCol = "trace"
	}
	args = append(args, limit+1)
	query := fmt.Sprintf(`
		SELECT id, at, COALESCE(entry_id,''), COALESCE(message_id,''), contact_email, COALESCE(automation_id,''),
		       COALESCE(node_id,''), outcome, COALESCE(reason,''), COALESCE(detail,''), until,
		       COALESCE(profile_id,''), sampled, %s
		FROM %s %s
		ORDER BY at DESC, id DESC
		LIMIT $%d`, traceCol, journaldecisions.Table, cond, len(args))

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("failed to list send decisions: %w", err)
	}
	defer rows.Close()

	var out []*domain.VeridianSendDecision
	for rows.Next() {
		var d domain.VeridianSendDecision
		var until sql.NullTime
		var trace []byte
		if err := rows.Scan(&d.ID, &d.At, &d.EntryID, &d.MessageID, &d.ContactEmail, &d.AutomationID,
			&d.NodeID, &d.Outcome, &d.Reason, &d.Detail, &until, &d.ProfileID, &d.Sampled, &trace); err != nil {
			return nil, "", fmt.Errorf("failed to scan send decision: %w", err)
		}
		if until.Valid {
			t := until.Time
			d.Until = &t
		}
		if len(trace) > 0 {
			var tr domain.VeridianSendTrace
			if err := json.Unmarshal(trace, &tr); err == nil {
				d.Trace = &tr
			}
		}
		out = append(out, &d)
	}
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("failed to iterate send decisions: %w", err)
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		last := out[len(out)-1]
		next = encodeDecisionCursor(last.At, last.ID)
	}
	return out, next, nil
}

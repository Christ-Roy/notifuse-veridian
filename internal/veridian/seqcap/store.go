// Package seqcap porte la part de Mail dans le parcours gratuit du Hub (fiche 122, veridian-hub/docs/ONBOARDING-IA.md, décisions de
// Robert du 25/12/2026) : le plafond du jour d'une séquence, et l'événement signé reponse.interessee.
//
// Portée : une séquence qui porte le réglage, dans un espace au plan « free ». Rien d'autre n'est jamais freiné. Le compteur des
// trois réponses et l'arrêt des envois vivent au Hub.
//
// Routes (JWT ou clé API de l'espace) :
//
//	GET  /api/veridian/automations.dailyCap     (automations:read)  automation_id
//	POST /api/veridian/automations.setDailyCap  (automations:write) automation_id, daily_cap (1 à 200, null ou 0 : retiré)
package seqcap

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service/queue"
)

const (
	// MaxCap : borne haute du réglage, la même que ONBOARDING_ENVOIS_JOUR au Hub.
	MaxCap = 200
	// interested : achat, rendez-vous, devis, la définition de la vue « Chauds » de la console (HOT_LABELS).
	interested = `'achat', 'rdv', 'devis'`
)

// Connector ouvre la base d'un espace.
type Connector interface {
	GetConnection(ctx context.Context, workspaceID string) (*sql.DB, error)
}

// Plans lit le plan d'un espace.
type Plans interface {
	Get(ctx context.Context, workspaceID string) (*domain.VeridianPlan, error)
}

// Store : réglages et compteurs. Implémente queue.VeridianSequenceCapChecker.
type Store struct {
	WS    Connector
	Plans Plans
}

var _ queue.VeridianSequenceCapChecker = (*Store)(nil)

// Free : l'espace est-il au plan gratuit ? Sans plan connu, non : le plafond ne vise que ce qui est gratuit à coup sûr.
func (s *Store) Free(ctx context.Context, ws string) (bool, error) {
	p, err := s.Plans.Get(ctx, ws)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && p == nil) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("plan de l'espace : %w", err)
	}
	return p.Plan == string(domain.CanonicalPlanFree), nil
}

// cap rend le plafond qui s'applique, 0 si aucun. Une seule lecture par clé primaire quand la séquence n'est pas concernée.
func (s *Store) cap(ctx context.Context, db *sql.DB, ws, automationID string) (int, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT daily_cap FROM veridian_automation_daily_cap WHERE automation_id = $1`, automationID).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	free, err := s.Free(ctx, ws)
	if err != nil || !free {
		return 0, err
	}
	return n, nil
}

const usedSQL = `SELECT used FROM veridian_daily_quota_counters
	WHERE workspace_id = $1 AND quota_day = $2 AND quota_kind = $3 AND sender_domain = $4 AND provider_class = ''`

// Today rend l'état du jour sans rien réserver.
func (s *Store) Today(ctx context.Context, ws, automationID string, day domain.VeridianDay) (queue.VeridianSequenceCap, error) {
	var out queue.VeridianSequenceCap
	db, err := s.WS.GetConnection(ctx, ws)
	if err != nil {
		return out, err
	}
	if out.Cap, err = s.cap(ctx, db, ws, automationID); err != nil || out.Cap == 0 {
		return queue.VeridianSequenceCap{}, err
	}
	out.Applies = true
	err = db.QueryRowContext(ctx, usedSQL, ws, day.LabelDate(), domain.VeridianDailyQuotaKindSequence, automationID).Scan(&out.Used)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return out, err
}

// Reserve prend une place pour ce message. Le compteur part de l'historique du jour (un plafond posé en cours de journée compte ce qui
// est déjà parti) ; sa ligne reste verrouillée jusqu'à la fin, deux envois simultanés ne prennent jamais la même place.
func (s *Store) Reserve(ctx context.Context, ws, automationID, messageID string, day domain.VeridianDay) (queue.VeridianSequenceCap, error) {
	var out queue.VeridianSequenceCap
	db, err := s.WS.GetConnection(ctx, ws)
	if err != nil {
		return out, err
	}
	if out.Cap, err = s.cap(ctx, db, ws, automationID); err != nil || out.Cap == 0 {
		return queue.VeridianSequenceCap{}, err
	}
	out.Applies = true
	const kind = domain.VeridianDailyQuotaKindSequence
	label := day.LabelDate()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := tx.QueryRowContext(ctx, `INSERT INTO veridian_daily_quota_counters AS c (workspace_id, quota_day, quota_kind, sender_domain, provider_class, used)
		SELECT $1, $2::date, $3, $4, '', count(*) FROM message_history
		WHERE automation_id = $5 AND sent_at >= $6 AND sent_at < $7 AND failed_at IS NULL
		ON CONFLICT (workspace_id, quota_day, quota_kind, sender_domain, provider_class)
		DO UPDATE SET used = GREATEST(c.used, EXCLUDED.used), updated_at = NOW() RETURNING used`,
		ws, label, kind, automationID, automationID, day.Start.UTC(), day.End.UTC()).Scan(&out.Used); err != nil {
		return out, fmt.Errorf("compteur du jour : %w", err)
	}

	var same bool
	err = tx.QueryRowContext(ctx, `SELECT quota_day = $4::date FROM veridian_daily_quota_reservations
		WHERE workspace_id = $1 AND message_id = $2 AND quota_kind = $3`, ws, messageID, kind, label).Scan(&same)
	switch {
	case err == nil && same:
		out.Reserved, out.AlreadyReserved = true, true
		return out, tx.Commit()
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return out, fmt.Errorf("place déjà prise : %w", err)
	}
	if out.Used >= out.Cap {
		return out, tx.Commit() // garde le compteur recalé : la porte d'entrée le lira
	}
	// Place d'un jour passé (nouvel essai après minuit) : elle est reprise pour aujourd'hui.
	if _, err := tx.ExecContext(ctx, `INSERT INTO veridian_daily_quota_reservations (workspace_id, message_id, quota_kind, quota_day, sender_domain)
		VALUES ($1, $2, $3, $4::date, $5)
		ON CONFLICT (workspace_id, message_id, quota_kind) DO UPDATE SET quota_day = EXCLUDED.quota_day, sender_domain = EXCLUDED.sender_domain`,
		ws, messageID, kind, label, automationID); err != nil {
		return out, fmt.Errorf("réservation : %w", err)
	}
	if err := tx.QueryRowContext(ctx, `UPDATE veridian_daily_quota_counters SET used = used + 1, updated_at = NOW()
		WHERE workspace_id = $1 AND quota_day = $2::date AND quota_kind = $3 AND sender_domain = $4 AND provider_class = '' RETURNING used`,
		ws, label, kind, automationID).Scan(&out.Used); err != nil {
		return out, fmt.Errorf("place du jour : %w", err)
	}
	if err := tx.Commit(); err != nil {
		return out, err
	}
	out.Reserved = true
	return out, nil
}

// Setting : le réglage d'une séquence. DailyCap nil : aucun.
type Setting struct {
	AutomationID string     `json:"automation_id"`
	DailyCap     *int       `json:"daily_cap"`
	Applies      bool       `json:"applies"` // faux hors du plan gratuit : le réglage est gardé, il ne freine rien
	By           string     `json:"by,omitempty"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
}

// ErrNotFound : séquence absente ou supprimée.
var ErrNotFound = errors.New("séquence introuvable dans cet espace")

func (s *Store) exists(ctx context.Context, db *sql.DB, automationID string) error {
	var ok bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM automations WHERE id = $1 AND deleted_at IS NULL)`, automationID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// Get rend le réglage d'une séquence.
func (s *Store) Get(ctx context.Context, ws, automationID string) (*Setting, error) {
	db, err := s.WS.GetConnection(ctx, ws)
	if err != nil {
		return nil, err
	}
	if err := s.exists(ctx, db, automationID); err != nil {
		return nil, err
	}
	out := &Setting{AutomationID: automationID}
	var n int
	var at time.Time
	err = db.QueryRowContext(ctx, `SELECT daily_cap, par, maj_le FROM veridian_automation_daily_cap WHERE automation_id = $1`, automationID).Scan(&n, &out.By, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.DailyCap, out.UpdatedAt = &n, &at
	out.Applies, err = s.Free(ctx, ws)
	return out, err
}

// Set pose le plafond (0 : retiré). Le total déjà annoncé au Hub est gardé quand le plafond change.
func (s *Store) Set(ctx context.Context, ws, automationID string, n int, by string) error {
	db, err := s.WS.GetConnection(ctx, ws)
	if err != nil {
		return err
	}
	if err := s.exists(ctx, db, automationID); err != nil {
		return err
	}
	if n == 0 {
		_, err = db.ExecContext(ctx, `DELETE FROM veridian_automation_daily_cap WHERE automation_id = $1`, automationID)
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO veridian_automation_daily_cap (automation_id, daily_cap, par) VALUES ($1, $2, $3)
		ON CONFLICT ON CONSTRAINT veridian_automation_daily_cap_pkey DO UPDATE SET daily_cap = EXCLUDED.daily_cap, par = EXCLUDED.par, maj_le = NOW()`, automationID, n, by)
	return err
}

// Due : une séquence dont le total de personnes intéressées dépasse ce que le Hub a accepté.
type Due struct {
	AutomationID string
	Compte       int
	At           time.Time // quand la dernière réponse a été classée
}

// Due rend les totaux à annoncer. Des personnes, pas des messages : trois réponses de la même comptent pour une.
func (s *Store) Due(ctx context.Context, ws string) ([]Due, error) {
	db, err := s.WS.GetConnection(ctx, ws)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT c.automation_id, m.n, m.at FROM veridian_automation_daily_cap c
		CROSS JOIN LATERAL (SELECT count(DISTINCT lower(contact_email)) AS n, max(interest_at) AS at FROM veridian_mail_message
			WHERE direction = 'in' AND interest_label IN (`+interested+`) AND duplicate_of IS NULL AND contact_email <> ''
			AND link->>'automation_id' = c.automation_id) m
		WHERE m.n > c.hub_compte ORDER BY c.automation_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Due
	for rows.Next() {
		var d Due
		if err := rows.Scan(&d.AutomationID, &d.Compte, &d.At); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Accepted note le total que le Hub vient d'accepter ; il ne recule jamais.
func (s *Store) Accepted(ctx context.Context, ws, automationID string, compte int) error {
	db, err := s.WS.GetConnection(ctx, ws)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE veridian_automation_daily_cap SET hub_compte = GREATEST(hub_compte, $2) WHERE automation_id = $1`, automationID, compte)
	return err
}

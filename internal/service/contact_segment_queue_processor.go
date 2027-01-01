package service

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// ContactSegmentQueueProcessor processes queued contacts for segment recomputation
type ContactSegmentQueueProcessor struct {
	queueRepo     domain.ContactSegmentQueueRepository
	segmentRepo   domain.SegmentRepository
	contactRepo   domain.ContactRepository
	workspaceRepo domain.WorkspaceRepository
	queryBuilder  *QueryBuilder
	logger        logger.Logger
	batchSize     int
}

// NewContactSegmentQueueProcessor creates a new contact segment queue processor
func NewContactSegmentQueueProcessor(
	queueRepo domain.ContactSegmentQueueRepository,
	segmentRepo domain.SegmentRepository,
	contactRepo domain.ContactRepository,
	workspaceRepo domain.WorkspaceRepository,
	logger logger.Logger,
) *ContactSegmentQueueProcessor {
	return &ContactSegmentQueueProcessor{
		queueRepo:     queueRepo,
		segmentRepo:   segmentRepo,
		contactRepo:   contactRepo,
		workspaceRepo: workspaceRepo,
		queryBuilder:  NewQueryBuilder(),
		logger:        logger,
		batchSize:     100, // Process up to 100 contacts at a time
	}
}

// ProcessQueue processes pending contacts in the queue for segment recomputation
// Uses a transaction to ensure row locks are held during processing
// Returns the number of contacts successfully processed
func (p *ContactSegmentQueueProcessor) ProcessQueue(ctx context.Context, workspaceID string) (int, error) {
	workspaceDB, err := p.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Pré-contrôle HORS transaction : une file vide ne coûte ni lecture des segments, ni transaction (fiche 119).
	taille, err := p.queueRepo.GetQueueSize(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get queue size: %w", err)
	}
	if taille == 0 {
		return 0, nil
	}

	// Les segments se lisent AVANT la transaction : une lecture faite pendant qu'elle est ouverte emprunterait une seconde connexion.
	segments, err := p.segmentRepo.GetSegments(ctx, workspaceID, false)
	if err != nil {
		return 0, fmt.Errorf("failed to get segments: %w", err)
	}
	actifs := make([]*domain.Segment, 0, len(segments))
	for _, segment := range segments {
		if segment.Status == string(domain.SegmentStatusActive) {
			actifs = append(actifs, segment)
		}
	}

	tx, err := workspaceDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	// Le paquet : les contacts dus, verrouillés (FOR UPDATE SKIP LOCKED) jusqu'au commit.
	emails, err := p.getPendingEmailsInTx(ctx, tx, p.batchSize)
	if err != nil {
		return 0, fmt.Errorf("failed to get pending emails: %w", err)
	}
	if len(emails) == 0 {
		p.logger.WithField("workspace_id", workspaceID).Debug("No pending contacts to process")
		return 0, nil
	}
	p.logger.WithFields(map[string]interface{}{
		"workspace_id": workspaceID,
		"count":        len(emails),
	}).Info("Processing contact segment queue")

	if len(actifs) == 0 {
		p.logger.WithField("workspace_id", workspaceID).Debug("No active segments found, clearing queue")
		if err := p.removeBatchFromQueueInTx(ctx, tx, emails); err != nil {
			p.logger.WithField("error", err.Error()).Warn("Failed to clear queue")
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return len(emails), nil
	}

	// 1. Le paquet entier, dans la transaction du paquet.
	if err := p.traiteLot(ctx, workspaceID, tx, emails, actifs); err == nil {
		if err := tx.Commit(); err != nil {
			return 0, fmt.Errorf("failed to commit transaction: %w", err)
		}
		p.logger.WithFields(map[string]interface{}{
			"workspace_id":    workspaceID,
			"processed_count": len(emails),
		}).Info("Completed processing contact segment queue")
		return len(emails), nil
	} else {
		p.logger.WithField("error", err.Error()).Warn("Segment batch failed, retrying the batch in a new transaction")
	}
	_ = tx.Rollback()

	// 2. Une seconde tentative du paquet entier, dans une nouvelle transaction (une erreur passagère ne coûte pas le paquet).
	if err := p.traiteLotDansTransaction(ctx, workspaceID, workspaceDB, emails, actifs); err == nil {
		return len(emails), nil
	}

	// 3. Toujours en échec : un contact à la fois, chacun dans SA transaction. Un contact fautif reste en file, les autres passent.
	traites := 0
	for _, email := range emails {
		if err := p.traiteLotDansTransaction(ctx, workspaceID, workspaceDB, []string{email}, actifs); err != nil {
			p.logger.WithFields(map[string]interface{}{
				"email": email,
				"error": err.Error(),
			}).Error("Failed to process contact")
			continue
		}
		traites++
	}
	p.logger.WithFields(map[string]interface{}{
		"workspace_id":    workspaceID,
		"processed_count": traites,
		"failed_count":    len(emails) - traites,
	}).Info("Completed processing contact segment queue")
	return traites, nil
}

// traiteLotDansTransaction : un lot dans sa propre transaction, commit à la fin.
func (p *ContactSegmentQueueProcessor) traiteLotDansTransaction(ctx context.Context, workspaceID string, db *sql.DB, emails []string, segments []*domain.Segment) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if err := p.traiteLot(ctx, workspaceID, tx, emails, segments); err != nil {
		return err
	}
	return tx.Commit()
}

// getPendingEmailsInTx gets pending emails within a transaction (with row locks)
// Applies a 15-second debounce to avoid processing contacts that are being updated rapidly
func (p *ContactSegmentQueueProcessor) getPendingEmailsInTx(ctx context.Context, tx *sql.Tx, limit int) ([]string, error) {
	query := `
		SELECT email
		FROM contact_segment_queue
		WHERE queued_at < NOW() - INTERVAL '15 seconds'
		ORDER BY queued_at ASC
		LIMIT $1
		FOR UPDATE SKIP LOCKED
	`

	rows, err := tx.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query pending emails: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	var emails []string
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, fmt.Errorf("failed to scan email: %w", err)
		}
		emails = append(emails, email)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating emails: %w", err)
	}

	return emails, nil
}

// removeBatchFromQueueInTx removes multiple emails from the queue within a transaction
func (p *ContactSegmentQueueProcessor) removeBatchFromQueueInTx(ctx context.Context, tx *sql.Tx, emails []string) error {
	if len(emails) == 0 {
		return nil
	}

	// Convert emails to a format compatible with pq.Array
	emailsArray := make([]interface{}, len(emails))
	for i, email := range emails {
		emailsArray[i] = email
	}

	// Use string concatenation to build a proper array literal
	placeholders := ""
	args := make([]interface{}, len(emails))
	for i, email := range emails {
		if i > 0 {
			placeholders += ","
		}
		placeholders += fmt.Sprintf("$%d", i+1)
		args[i] = email
	}

	query := fmt.Sprintf("DELETE FROM contact_segment_queue WHERE email IN (%s)", placeholders)

	_, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to remove emails from queue: %w", err)
	}

	return nil
}

// Écritures d'appartenance, par LOTS : quel que soit le nombre de contacts d'un paquet, une lecture, deux écritures et le retrait
// de la file. Aucun point de sauvegarde : un échec rend la transaction entière, et le paquet est rejoué (voir ProcessQueue).
const (
	sqlAjouteLot = `INSERT INTO contact_segments (email, segment_id, version, matched_at, computed_at)
		SELECT u.email, u.segment_id, u.version, $4::timestamptz, $4::timestamptz
		FROM unnest($1::text[], $2::text[], $3::bigint[]) AS u(email, segment_id, version)
		ORDER BY u.email, u.segment_id
		ON CONFLICT ON CONSTRAINT contact_segments_pkey
		DO UPDATE SET version = EXCLUDED.version, computed_at = EXCLUDED.computed_at`
	sqlRetireLot = `DELETE FROM contact_segments cs
		USING (SELECT u.email, u.segment_id FROM unnest($1::text[], $2::text[]) AS u(email, segment_id) ORDER BY 1, 2) u
		WHERE cs.email = u.email AND cs.segment_id = u.segment_id`
)

// traiteLot évalue un paquet de contacts contre tous les segments, écrit leurs appartenances et retire le paquet de la file,
// le tout dans la transaction donnée. Nombre de requêtes constant : correspondance, ajout, retrait, file.
func (p *ContactSegmentQueueProcessor) traiteLot(ctx context.Context, workspaceID string, tx *sql.Tx, emails []string, segments []*domain.Segment) error {
	if len(segments) == 0 || len(emails) == 0 {
		return nil
	}
	correspond, err := p.correspondances(ctx, tx, emails, segments)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	var ajEmails, ajSegs []string
	var ajVersions []int64
	var retEmails, retSegs []string
	for _, email := range emails {
		for _, segment := range segments {
			if correspond[email+"\x00"+segment.ID] {
				ajEmails = append(ajEmails, email)
				ajSegs = append(ajSegs, segment.ID)
				ajVersions = append(ajVersions, segment.Version)
			} else {
				retEmails = append(retEmails, email)
				retSegs = append(retSegs, segment.ID)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, sqlAjouteLot, pq.Array(ajEmails), pq.Array(ajSegs), pq.Array(ajVersions), now); err != nil {
		return fmt.Errorf("failed to add contacts to segments: %w", err)
	}
	if _, err := tx.ExecContext(ctx, sqlRetireLot, pq.Array(retEmails), pq.Array(retSegs)); err != nil {
		return fmt.Errorf("failed to remove contacts from segments: %w", err)
	}
	return p.removeBatchFromQueueInTx(ctx, tx, emails)
}

// correspondances rend, pour chaque couple contact|segment, s'il correspond. Une seule requête : les segments en UNION ALL, chacun
// limité aux contacts du paquet. Un segment sans SQL généré ne correspond à personne (comme avant).
// tailleMaxParametres : au-delà, PostgreSQL refuse la requête (65 535 paramètres au plus). Marge prise.
const tailleMaxParametres = 60000

// groupesDeSegments découpe les segments en groupes dont chaque requête reste sous le plafond de paramètres.
func groupesDeSegments(segments []*domain.Segment) [][]*domain.Segment {
	var groupes [][]*domain.Segment
	var courant []*domain.Segment
	total := 1 // le tableau des contacts
	for _, segment := range segments {
		besoin := len(segment.GeneratedArgs) + 1 // ses arguments, plus son identifiant
		if len(courant) > 0 && total+besoin > tailleMaxParametres {
			groupes = append(groupes, courant)
			courant, total = nil, 1
		}
		courant = append(courant, segment)
		total += besoin
	}
	if len(courant) > 0 {
		groupes = append(groupes, courant)
	}
	return groupes
}

// correspondances rend, pour chaque couple contact|segment, s'il correspond. UNE requête par groupe de segments, et un seul groupe
// dans la pratique : le nombre de requêtes ne dépend pas du nombre de contacts du paquet. Les contacts passent en tableau ; chaque
// segment se limite à eux par « AND email = ANY(...) », comme l'ancien code limitait chaque contact par « AND email = $n ».
// Un segment sans SQL généré ne correspond à personne (comme avant).
func (p *ContactSegmentQueueProcessor) correspondances(ctx context.Context, tx *sql.Tx, emails []string, segments []*domain.Segment) (map[string]bool, error) {
	correspond := map[string]bool{}
	var actifs []*domain.Segment
	for _, segment := range segments {
		if segment.GeneratedSQL == nil || *segment.GeneratedSQL == "" {
			p.logger.WithField("segment_id", segment.ID).Warn("Segment has no generated SQL, skipping")
			continue
		}
		actifs = append(actifs, segment)
	}
	if len(actifs) == 0 || len(emails) == 0 {
		return correspond, nil
	}
	for _, groupe := range groupesDeSegments(actifs) {
		if err := p.correspondancesGroupe(ctx, tx, emails, groupe, correspond); err != nil {
			return nil, err
		}
	}
	return correspond, nil
}

// correspondancesGroupe : une requête pour un groupe de segments, UNION ALL d'une partie par segment.
func (p *ContactSegmentQueueProcessor) correspondancesGroupe(ctx context.Context, tx *sql.Tx, emails []string, groupe []*domain.Segment, correspond map[string]bool) error {
	args := []interface{}{pq.Array(emails)} // $1 : les contacts du paquet
	var parties []string
	for _, segment := range groupe {
		segmentArgs := segment.GeneratedArgs
		if segmentArgs == nil {
			segmentArgs = make([]interface{}, 0)
		}
		sqlSegment := p.rebindPlaceholders(*segment.GeneratedSQL, len(args)+1)
		args = append(args, segmentArgs...)
		idIdx := len(args) + 1
		args = append(args, segment.ID)
		parties = append(parties, fmt.Sprintf("SELECT $%d::text AS segment_id, s.email FROM (%s AND email = ANY($1::text[])) s", idIdx, sqlSegment))
	}

	rows, err := tx.QueryContext(ctx, strings.Join(parties, " UNION ALL "), args...)
	if err != nil {
		return fmt.Errorf("failed to evaluate segments: %w", err)
	}
	for rows.Next() {
		var segmentID, email string
		if err := rows.Scan(&segmentID, &email); err != nil {
			_ = rows.Close()
			return fmt.Errorf("failed to scan segment ID: %w", err)
		}
		correspond[email+"\x00"+segmentID] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("error iterating segment matches: %w", err)
	}
	// Fermée AVANT toute écriture : une même connexion ne porte pas une lecture ouverte et une écriture.
	return rows.Close()
}

// rebindPlaceholders rebinds SQL placeholders starting from the given offset
// e.g., $1, $2, $3 becomes $5, $6, $7 if offset is 5
func (p *ContactSegmentQueueProcessor) rebindPlaceholders(sql string, offset int) string {
	result := ""
	placeholderNum := 1
	i := 0

	for i < len(sql) {
		if sql[i] == '$' && i+1 < len(sql) {
			// Found a placeholder, extract the number
			j := i + 1
			for j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
				j++
			}

			// Replace with new placeholder number
			result += fmt.Sprintf("$%d", offset+placeholderNum-1)
			placeholderNum++
			i = j
		} else {
			result += string(sql[i])
			i++
		}
	}

	return result
}

// GetQueueSize returns the number of contacts waiting to be processed
func (p *ContactSegmentQueueProcessor) GetQueueSize(ctx context.Context, workspaceID string) (int, error) {
	return p.queueRepo.GetQueueSize(ctx, workspaceID)
}

package service

import (
	"context"
	"database/sql"
	"fmt"
	"time"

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
	// Get workspace DB connection
	workspaceDB, err := p.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Les segments se lisent AVANT la transaction. Sur la base partagée, une transaction tient une connexion : une lecture faite
	// pendant qu'elle est ouverte en emprunte une seconde, et deux espaces dans ce cas se bloquent (fiche 119, voisins).
	segments, err := p.segmentRepo.GetSegments(ctx, workspaceID, false)
	if err != nil {
		return 0, fmt.Errorf("failed to get segments: %w", err)
	}

	// Filter for active segments only
	activeSegments := make([]*domain.Segment, 0)
	for _, segment := range segments {
		if segment.Status == string(domain.SegmentStatusActive) {
			activeSegments = append(activeSegments, segment)
		}
	}

	// Start a transaction to hold locks during processing. Tout ce qui suit passe par CETTE connexion.
	tx, err := workspaceDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}() // Rollback if not committed

	// Get pending emails (locks them with FOR UPDATE SKIP LOCKED)
	emails, err := p.getPendingEmailsInTx(ctx, tx, p.batchSize)
	if err != nil {
		return 0, fmt.Errorf("failed to get pending emails: %w", err)
	}

	if len(emails) == 0 {
		p.logger.WithField("workspace_id", workspaceID).Debug("No pending contacts to process")
		return 0, nil // Nothing to commit, just return
	}

	p.logger.WithFields(map[string]interface{}{
		"workspace_id": workspaceID,
		"count":        len(emails),
	}).Info("Processing contact segment queue")

	if len(activeSegments) == 0 {
		p.logger.WithField("workspace_id", workspaceID).Debug("No active segments found, clearing queue")
		// Remove from queue since there are no segments to update
		if err := p.removeBatchFromQueueInTx(ctx, tx, emails); err != nil {
			p.logger.WithField("error", err.Error()).Warn("Failed to clear queue")
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return len(emails), nil
	}

	processedEmails := make([]string, 0, len(emails))

	// Process each queued contact, dans la transaction
	for _, email := range emails {
		if err := p.processContactInTx(ctx, workspaceID, tx, email, activeSegments); err != nil {
			p.logger.WithFields(map[string]interface{}{
				"email": email,
				"error": err.Error(),
			}).Error("Failed to process contact")
			// Continue processing other contacts even if one fails
			continue
		}
		processedEmails = append(processedEmails, email)
	}

	// Remove processed emails from queue within the transaction
	if len(processedEmails) > 0 {
		if err := p.removeBatchFromQueueInTx(ctx, tx, processedEmails); err != nil {
			p.logger.WithField("error", err.Error()).Error("Failed to remove processed emails from queue")
			return 0, err
		}
	}

	// Commit the transaction (releases locks)
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("failed to commit transaction: %w", err)
	}

	p.logger.WithFields(map[string]interface{}{
		"workspace_id":    workspaceID,
		"processed_count": len(processedEmails),
		"failed_count":    len(emails) - len(processedEmails),
	}).Info("Completed processing contact segment queue")

	return len(processedEmails), nil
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

// Écritures d'appartenance : dans la transaction de la file, sous un point de sauvegarde chacune. Une écriture qui échoue est
// journalisée et n'abîme pas la suite, comme le faisait une connexion à part (une écriture réussit ou échoue seule).
const (
	sqlAjouteAuSegment = `INSERT INTO contact_segments (email, segment_id, version, matched_at, computed_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT ON CONSTRAINT contact_segments_pkey
		DO UPDATE SET version = $3, computed_at = $5`
	sqlRetireDuSegment = `DELETE FROM contact_segments WHERE email = $1 AND segment_id = $2`
)

// processContactInTx évalue un contact contre tous les segments et met ses appartenances à jour, dans la transaction donnée.
// Aucune connexion n'est empruntée en dehors d'elle.
func (p *ContactSegmentQueueProcessor) processContactInTx(ctx context.Context, workspaceID string, tx *sql.Tx, email string, segments []*domain.Segment) error {
	if len(segments) == 0 {
		return nil
	}

	fullQuery, allArgs, ok := p.buildMatchQuery(email, segments)
	if !ok {
		return nil
	}

	matching, err := p.matchingSegmentsInTx(ctx, tx, fullQuery, allArgs)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	for _, segment := range segments {
		if matching[segment.ID] {
			if err := sousPointDeSauvegarde(ctx, tx, sqlAjouteAuSegment, email, segment.ID, segment.Version, now, now); err != nil {
				p.logger.WithFields(map[string]interface{}{
					"segment_id": segment.ID,
					"email":      email,
					"workspace":  workspaceID,
					"error":      err.Error(),
				}).Warn("Failed to add contact to segment")
			}
		} else {
			if err := sousPointDeSauvegarde(ctx, tx, sqlRetireDuSegment, email, segment.ID); err != nil {
				// It's OK if the contact wasn't in the segment, ignore the error
				p.logger.WithFields(map[string]interface{}{
					"segment_id": segment.ID,
					"email":      email,
				}).Debug("Contact not in segment or already removed")
			}
		}
	}
	return nil
}

// buildMatchQuery assemble, pour un contact, la requête qui rend les segments auxquels il appartient. ok=false : aucun segment évaluable.
func (p *ContactSegmentQueueProcessor) buildMatchQuery(email string, segments []*domain.Segment) (string, []interface{}, bool) {
	var queryParts []string
	var allArgs []interface{}
	argOffset := 1

	for _, segment := range segments {
		// Use the pre-generated SQL stored in the segment
		segmentSQL := segment.GeneratedSQL
		if segmentSQL == nil || *segmentSQL == "" {
			p.logger.WithField("segment_id", segment.ID).Warn("Segment has no generated SQL, skipping")
			continue
		}

		// Use the stored args directly (already in correct order)
		segmentArgs := segment.GeneratedArgs
		if segmentArgs == nil {
			segmentArgs = make([]interface{}, 0)
		}

		// Add email filter to the segment's SQL and rebind placeholders
		emailFilteredSQL := *segmentSQL + " AND email = $" + fmt.Sprintf("%d", len(segmentArgs)+1)

		// Rebind placeholders to account for all previous args
		reboundSQL := p.rebindPlaceholders(emailFilteredSQL, argOffset)

		// Add to union query with segment ID
		queryParts = append(queryParts, fmt.Sprintf("SELECT '%s' as segment_id WHERE EXISTS (%s)", segment.ID, reboundSQL))

		// Add segment args and email to all args
		allArgs = append(allArgs, segmentArgs...)
		allArgs = append(allArgs, email)
		argOffset += len(segmentArgs) + 1
	}

	if len(queryParts) == 0 {
		return "", nil, false
	}

	// Combine all parts with UNION ALL
	fullQuery := "(" + queryParts[0] + ")"
	for i := 1; i < len(queryParts); i++ {
		fullQuery += " UNION ALL (" + queryParts[i] + ")"
	}
	return fullQuery, allArgs, true
}

// matchingSegmentsInTx rend les identifiants des segments qui correspondent. La lecture est sous un point de sauvegarde : son
// échec n'abîme pas la transaction, le contact reste en file et sera repris.
func (p *ContactSegmentQueueProcessor) matchingSegmentsInTx(ctx context.Context, tx *sql.Tx, query string, args []interface{}) (map[string]bool, error) {
	if _, err := tx.ExecContext(ctx, "SAVEPOINT segment_lecture"); err != nil {
		return nil, err
	}
	matching := make(map[string]bool)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err == nil {
		for rows.Next() {
			var segmentID string
			if err = rows.Scan(&segmentID); err != nil {
				break
			}
			matching[segmentID] = true
		}
		if err == nil {
			err = rows.Err()
		}
		// Fermée AVANT toute écriture : une même connexion ne porte pas une lecture ouverte et une écriture.
		if cerr := rows.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		if _, rerr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT segment_lecture"); rerr != nil {
			return nil, rerr
		}
		return nil, fmt.Errorf("failed to evaluate segments: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT segment_lecture"); err != nil {
		return nil, err
	}
	return matching, nil
}

// sousPointDeSauvegarde exécute une écriture sous un point de sauvegarde : en cas d'échec, la transaction revient à l'état d'avant.
func sousPointDeSauvegarde(ctx context.Context, tx *sql.Tx, query string, args ...interface{}) error {
	if _, err := tx.ExecContext(ctx, "SAVEPOINT segment_ecriture"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		if _, rerr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT segment_ecriture"); rerr != nil {
			return rerr
		}
		return err
	}
	_, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT segment_ecriture")
	return err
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

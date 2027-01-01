package repository

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/crypto"
	"github.com/Notifuse/notifuse/pkg/tracing"
	"github.com/lib/pq"
)

// MessageHistoryRepository implements domain.MessageHistoryRepository
type MessageHistoryRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewMessageHistoryRepository creates a new message history repository
func NewMessageHistoryRepository(workspaceRepo domain.WorkspaceRepository) *MessageHistoryRepository {
	return &MessageHistoryRepository{
		workspaceRepo: workspaceRepo,
	}
}

// encryptMessageData encrypts the Data field in MessageData
// Stores encrypted data as {"_encrypted": "hex_string"}
func encryptMessageData(data domain.MessageData, secretKey string) (domain.MessageData, error) {
	// If Data is empty or nil, return as-is
	if len(data.Data) == 0 {
		return data, nil
	}

	// Marshal the Data map to JSON
	jsonBytes, err := json.Marshal(data.Data)
	if err != nil {
		return data, fmt.Errorf("failed to marshal data for encryption: %w", err)
	}

	// Encrypt the JSON string
	encrypted, err := crypto.EncryptString(string(jsonBytes), secretKey)
	if err != nil {
		return data, fmt.Errorf("failed to encrypt data: %w", err)
	}

	// Create new MessageData with encrypted content
	encryptedData := domain.MessageData{
		Data:     map[string]interface{}{"_encrypted": encrypted},
		Metadata: data.Metadata, // Metadata is not encrypted
	}

	return encryptedData, nil
}

// decryptMessageData decrypts the Data field in MessageData
// Detects if data is encrypted by checking for "_encrypted" key
func decryptMessageData(data domain.MessageData, secretKey string) (domain.MessageData, error) {
	// Check if data is encrypted (contains "_encrypted" key)
	encryptedStr, isEncrypted := data.Data["_encrypted"]
	if !isEncrypted {
		// Data is not encrypted (legacy format), return as-is
		return data, nil
	}

	// Extract the encrypted string
	encryptedHex, ok := encryptedStr.(string)
	if !ok {
		return data, fmt.Errorf("encrypted data is not a string")
	}

	// Decrypt the hex string
	decrypted, err := crypto.DecryptFromHexString(encryptedHex, secretKey)
	if err != nil {
		// If decryption fails, return error (don't expose encrypted data)
		return data, fmt.Errorf("failed to decrypt data: %w", err)
	}

	// Unmarshal the decrypted JSON back to map
	var decryptedData map[string]interface{}
	if err := json.Unmarshal([]byte(decrypted), &decryptedData); err != nil {
		return data, fmt.Errorf("failed to unmarshal decrypted data: %w", err)
	}

	// Return MessageData with decrypted content
	return domain.MessageData{
		Data:     decryptedData,
		Metadata: data.Metadata,
	}, nil
}

// scanMessage scans a message history row including attachments and channel options
func scanMessage(scanner interface {
	Scan(dest ...interface{}) error
}, message *domain.MessageHistory, extra ...interface{}) error {
	var attachmentsJSON []byte
	dest := []interface{}{
		&message.ID,
		&message.ExternalID,
		&message.ContactEmail,
		&message.BroadcastID,
		&message.AutomationID,
		&message.TransactionalNotificationID,
		&message.ListID,
		&message.TemplateID,
		&message.TemplateVersion,
		&message.Channel,
		&message.StatusInfo,
		&message.MessageData,
		&message.ChannelOptions,
		&attachmentsJSON,
		&message.SentAt,
		&message.DeliveredAt,
		&message.FailedAt,
		&message.OpenedAt,
		&message.ClickedAt,
		&message.BouncedAt,
		&message.ComplainedAt,
		&message.UnsubscribedAt,
		&message.CreatedAt,
		&message.UpdatedAt,
	}
	err := scanner.Scan(append(dest, extra...)...)

	if err != nil {
		return err
	}

	// Unmarshal attachments if present
	if len(attachmentsJSON) > 0 {
		if err := json.Unmarshal(attachmentsJSON, &message.Attachments); err != nil {
			return fmt.Errorf("failed to unmarshal attachments: %w", err)
		}
	}

	return nil
}

// messageHistorySelectFields returns the common SELECT fields for message history queries
func messageHistorySelectFields() string {
	return `id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version,
			channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at,
			failed_at, opened_at, clicked_at, bounced_at, complained_at,
			unsubscribed_at, created_at, updated_at`
}

// messageHistorySelectFieldsWithVeridian ajoute les trois colonnes Veridian (nullables, donc
// COALESCE) a la liste commune : adresse emettrice, profil d'envoi, type de message, et le classement
// du rebond (bounce_type : HardBounce, SoftBounce, PolicyBounce).
//
// Constat du 12/10/2026 : GetByContact ne les lisait pas. Tout ce qui s'appuie sur elles pour
// un contact (l'ancre de sequence du pool, qui garde le meme expediteur pour une relance, et le
// fil des relances) voyait donc des chaines vides et ne trouvait JAMAIS le premier mail : 151
// relances sur 332 sont parties d'une autre adresse que J0 le 12/10. Les tests passaient parce
// qu'ils simulent le depot.
func messageHistorySelectFieldsWithVeridian() string {
	return messageHistorySelectFields() +
		`, COALESCE(veridian_sender_email, ''), COALESCE(veridian_profile_id, ''), COALESCE(veridian_message_type, ''), COALESCE(bounce_type, '')`
}

// scanMessageWithVeridian lit une ligne produite par messageHistorySelectFieldsWithVeridian.
func scanMessageWithVeridian(scanner interface {
	Scan(dest ...interface{}) error
}, message *domain.MessageHistory) error {
	return scanMessage(scanner, message,
		&message.VeridianSenderEmail, &message.VeridianProfileID, &message.VeridianMessageType, &message.BounceType)
}

// Create adds a new message history record
func (r *MessageHistoryRepository) Create(ctx context.Context, workspaceID string, secretKey string, message *domain.MessageHistory) error {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Encrypt message data before storage
	encryptedMessageData, err := encryptMessageData(message.MessageData, secretKey)
	if err != nil {
		return fmt.Errorf("failed to encrypt message data: %w", err)
	}

	// Serialize attachments to JSON for storage
	var attachmentsJSON interface{}
	if len(message.Attachments) > 0 {
		attachmentsJSON = message.Attachments
	}

	// Veridian fork — NULLIF($N,'') : un hash vide (envoi non-cold / anti-hash
	// désactivé) est stocké NULL pour rester HORS de l'index partiel
	// idx_message_history_content_hash_sent_at (WHERE veridian_content_hash IS NOT NULL).
	// Idem veridian_sender_email (adresse FROM) : vide → NULL (hors index partiel
	// idx_message_history_sender_email_sent_at). Stocké lowercase pour matcher le
	// COUNT case-insensitive du cap par sender.
	query := `
		INSERT INTO message_history (
			id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version,
			channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at,
			failed_at, opened_at, clicked_at, bounced_at, complained_at,
			unsubscribed_at, created_at, updated_at, veridian_content_hash, veridian_sender_email, veridian_provider_class, veridian_profile_id, veridian_message_type
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9,
			$10, LEFT($11, 255), $12, $13, $14, $15, $16,
			$17, $18, $19, $20, $21,
			$22, $23, $24, NULLIF($25, ''), NULLIF(lower($26), ''), NULLIF(lower($27), ''), NULLIF($28, ''), NULLIF($29, '')
		)
	`

	_, err = workspaceDB.ExecContext(
		ctx,
		query,
		message.ID,
		message.ExternalID,
		message.ContactEmail,
		message.BroadcastID,
		message.AutomationID,
		message.TransactionalNotificationID,
		message.ListID,
		message.TemplateID,
		message.TemplateVersion,
		message.Channel,
		message.StatusInfo,
		encryptedMessageData,
		message.ChannelOptions,
		attachmentsJSON,
		message.SentAt,
		message.DeliveredAt,
		message.FailedAt,
		message.OpenedAt,
		message.ClickedAt,
		message.BouncedAt,
		message.ComplainedAt,
		message.UnsubscribedAt,
		message.CreatedAt,
		message.UpdatedAt,
		message.VeridianContentHash,
		message.VeridianSenderEmail,
		message.VeridianProviderClass,
		message.VeridianProfileID,
		message.VeridianMessageType,
	)

	if err != nil {
		return fmt.Errorf("failed to create message history: %w", err)
	}

	return nil
}

// Upsert creates or updates a message history record (for retry handling)
// On conflict, updates failed_at, status_info, and updated_at fields
func (r *MessageHistoryRepository) Upsert(ctx context.Context, workspaceID string, secretKey string, message *domain.MessageHistory) error {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Encrypt message data before storage
	encryptedMessageData, err := encryptMessageData(message.MessageData, secretKey)
	if err != nil {
		return fmt.Errorf("failed to encrypt message data: %w", err)
	}

	// Serialize attachments to JSON for storage
	var attachmentsJSON interface{}
	if len(message.Attachments) > 0 {
		attachmentsJSON = message.Attachments
	}

	// Veridian fork — veridian_content_hash posé à l'INSERT (NULLIF vide → NULL,
	// hors index partiel). Le DO UPDATE ne le touche PAS : un retry réussi ne
	// change pas le rendu, le hash reste celui du 1er insert (la fenêtre anti-hash
	// raisonne sur l'envoi initial). COALESCE garde l'ancien hash si EXCLUDED est
	// NULL (cas d'une 1re tentative qui aurait échoué sans hash, suivie d'un
	// succès cold avec hash : on préserve le hash apparu).
	// veridian_sender_email posé à l'INSERT (NULLIF lower vide → NULL). Le DO UPDATE
	// le préserve via COALESCE (un retry réussi ne change pas l'adresse FROM ;
	// COALESCE garde celui apparu si l'INSERT initial était sans sender).
	query := `
		INSERT INTO message_history (
			id, external_id, contact_email, broadcast_id, automation_id, transactional_notification_id, list_id, template_id, template_version,
			channel, status_info, message_data, channel_options, attachments, sent_at, delivered_at,
			failed_at, opened_at, clicked_at, bounced_at, complained_at,
			unsubscribed_at, created_at, updated_at, veridian_content_hash, veridian_sender_email, veridian_provider_class, veridian_profile_id, veridian_message_type
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9,
			$10, LEFT($11, 255), $12, $13, $14, $15, $16,
			$17, $18, $19, $20, $21,
			$22, $23, $24, NULLIF($25, ''), NULLIF(lower($26), ''), NULLIF(lower($27), ''), NULLIF($28, ''), NULLIF($29, '')
		)
		ON CONFLICT ON CONSTRAINT message_history_pkey DO UPDATE SET
			sent_at = EXCLUDED.sent_at,
			failed_at = EXCLUDED.failed_at,
			status_info = EXCLUDED.status_info,
			updated_at = EXCLUDED.updated_at,
			veridian_content_hash = COALESCE(message_history.veridian_content_hash, EXCLUDED.veridian_content_hash),
			veridian_sender_email = COALESCE(message_history.veridian_sender_email, EXCLUDED.veridian_sender_email),
			veridian_provider_class = COALESCE(EXCLUDED.veridian_provider_class, message_history.veridian_provider_class),
			veridian_profile_id = COALESCE(EXCLUDED.veridian_profile_id, message_history.veridian_profile_id),
			veridian_message_type = COALESCE(EXCLUDED.veridian_message_type, message_history.veridian_message_type)
	`

	_, err = workspaceDB.ExecContext(
		ctx,
		query,
		message.ID,
		message.ExternalID,
		message.ContactEmail,
		message.BroadcastID,
		message.AutomationID,
		message.TransactionalNotificationID,
		message.ListID,
		message.TemplateID,
		message.TemplateVersion,
		message.Channel,
		message.StatusInfo,
		encryptedMessageData,
		message.ChannelOptions,
		attachmentsJSON,
		message.SentAt,
		message.DeliveredAt,
		message.FailedAt,
		message.OpenedAt,
		message.ClickedAt,
		message.BouncedAt,
		message.ComplainedAt,
		message.UnsubscribedAt,
		message.CreatedAt,
		message.UpdatedAt,
		message.VeridianContentHash,
		message.VeridianSenderEmail,
		message.VeridianProviderClass,
		message.VeridianProfileID,
		message.VeridianMessageType,
	)

	if err != nil {
		return fmt.Errorf("failed to upsert message history: %w", err)
	}

	return nil
}

// Update updates an existing message history record
func (r *MessageHistoryRepository) Update(ctx context.Context, workspaceID string, secretKey string, message *domain.MessageHistory) error {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Encrypt message data before storage, as Create and Upsert do. Without this,
	// the template variables (magic codes, tokens) were rewritten in clear text
	// after each send attempt.
	encryptedMessageData, err := encryptMessageData(message.MessageData, secretKey)
	if err != nil {
		return fmt.Errorf("failed to encrypt message data: %w", err)
	}

	// Serialize attachments to JSON for storage
	var attachmentsJSON interface{}
	if len(message.Attachments) > 0 {
		attachmentsJSON = message.Attachments
	}

	query := `
		UPDATE message_history SET
			external_id = $2,
			contact_email = $3,
			broadcast_id = $4,
			automation_id = $5,
			transactional_notification_id = $6,
			list_id = $7,
			template_id = $8,
			template_version = $9,
			channel = $10,
			status_info = LEFT($11, 255),
			message_data = $12,
			channel_options = $13,
			attachments = $14,
			sent_at = $15,
			delivered_at = $16,
			failed_at = $17,
			opened_at = $18,
			clicked_at = $19,
			bounced_at = $20,
			complained_at = $21,
			unsubscribed_at = $22,
			updated_at = $23
		WHERE id = $1
	`

	_, err = workspaceDB.ExecContext(
		ctx,
		query,
		message.ID,
		message.ExternalID,
		message.ContactEmail,
		message.BroadcastID,
		message.AutomationID,
		message.TransactionalNotificationID,
		message.ListID,
		message.TemplateID,
		message.TemplateVersion,
		message.Channel,
		message.StatusInfo,
		encryptedMessageData,
		message.ChannelOptions,
		attachmentsJSON,
		message.SentAt,
		message.DeliveredAt,
		message.FailedAt,
		message.OpenedAt,
		message.ClickedAt,
		message.BouncedAt,
		message.ComplainedAt,
		message.UnsubscribedAt,
		time.Now().UTC(),
	)

	if err != nil {
		return fmt.Errorf("failed to update message history: %w", err)
	}

	return nil
}

// Get retrieves a message history by ID
func (r *MessageHistoryRepository) Get(ctx context.Context, workspaceID string, secretKey string, id string) (*domain.MessageHistory, error) {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	query := fmt.Sprintf(`SELECT %s FROM message_history WHERE id = $1`, messageHistorySelectFields())

	var message domain.MessageHistory
	err = scanMessage(workspaceDB.QueryRowContext(ctx, query, id), &message)

	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("message history with id %s not found", id)
		}
		return nil, fmt.Errorf("failed to get message history: %w", err)
	}

	// Decrypt message data after reading from database
	decryptedMessageData, err := decryptMessageData(message.MessageData, secretKey)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt message data: %w", err)
	}
	message.MessageData = decryptedMessageData

	return &message, nil
}

// FindContactEmailByMessageID projette le contact_email de l'envoi dont l'id est
// `messageID`. Lookup PK (id) → O(1), aucun déchiffrement (un seul champ projeté).
// found=false (sans erreur) si l'id n'existe pas : un Message-ID cité par un
// prospect peut ne PAS venir de nous (autre expéditeur dans le thread). Sert le
// match fort du stop-on-reply (Lot 3). Cf. internal/domain/message_history.go.
// ResolveBounceTargetMessageID - cf. domain.MessageHistoryRepository.
// Correctif 2026-10-06 : le NDR cite `uuid@domaine`, message_history.id vaut
// `<workspace_id>_<uuid>` ; on retire le `@domaine` et on teste les formes nue et
// prefixee (meme motif que FindContactEmailByMessageID). Repli : dernier message
// envoye au destinataire dont bounced_at est vide.
func (r *MessageHistoryRepository) ResolveBounceTargetMessageID(ctx context.Context, workspaceID, rawMessageID, recipient string) (string, bool, error) {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return "", false, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	if parts := domain.VeridianExtractMessageIDLocalParts(rawMessageID, nil); len(parts) > 0 {
		bare := parts[0]
		reconstructed := domain.VeridianReconstructStoredMessageID(workspaceID, bare)
		var id string
		err := workspaceDB.QueryRowContext(ctx,
			`SELECT id FROM message_history WHERE id = $1 OR id = $2 LIMIT 1`,
			bare, reconstructed,
		).Scan(&id)
		if err == nil {
			return id, true, nil
		}
		if err != sql.ErrNoRows {
			return "", false, fmt.Errorf("failed to resolve bounce target by message id: %w", err)
		}
	}

	email := strings.ToLower(strings.TrimSpace(recipient))
	if email == "" {
		return "", false, nil
	}
	var id string
	err = workspaceDB.QueryRowContext(ctx,
		`SELECT id FROM message_history WHERE lower(contact_email) = $1 AND bounced_at IS NULL AND sent_at IS NOT NULL ORDER BY sent_at DESC LIMIT 1`,
		email,
	).Scan(&id)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", false, nil
		}
		return "", false, fmt.Errorf("failed to resolve bounce target by recipient: %w", err)
	}
	return id, true, nil
}

func (r *MessageHistoryRepository) FindContactEmailByMessageID(ctx context.Context, workspaceID, messageID string) (string, bool, error) {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return "", false, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Veridian fork (2026-09-28) : le Message-ID RFC822 qu'on envoie n'expose plus
	// que l'UUID nu (domain.VeridianBareMessageUUID, cf veridian_send_message_id.go)
	// — un client mail normal ne montre jamais le nom du workspace/tenant dans son
	// Message-ID. La réponse du prospect cite donc cet UUID nu dans In-Reply-
	// To/References.
	//
	// message_history.id N'A PAS un format unique : broadcast/automation
	// (queue_message_sender.go, message_sender.go, automation_node_executor.go)
	// le préfixent `<workspace_id>_<uuid>`, mais d'autres chemins l'écrivent en
	// UUID NU (broadcast_service.go:958, et le seeding de
	// veridian_cold_simulate_handler.go utilisé par l'E2E stop-on-reply). Un
	// premier essai (E2E cold-lifecycle, 2026-09-28) qui reconstruisait
	// aveuglément `<workspace_id>_<uuid>` cassait donc le match sur ces lignes
	// non préfixées. On tente les DEUX candidats dans la même requête — la
	// colonne `id` est la PK, `OR` ne peut matcher qu'une seule ligne au plus,
	// aucune ambiguïté possible :
	//   1. la valeur telle que citée (couvre un id déjà stocké nu, ou déjà
	//      pleinement qualifié) ;
	//   2. la forme reconstruite `<workspace_id>_<uuid>` (couvre les lignes
	//      préfixées par les générateurs broadcast/automation).
	asGiven := strings.TrimSpace(messageID)
	reconstructed := domain.VeridianReconstructStoredMessageID(workspaceID, asGiven)

	var contactEmail string
	err = workspaceDB.QueryRowContext(ctx,
		`SELECT contact_email FROM message_history WHERE id = $1 OR id = $2 LIMIT 1`,
		asGiven, reconstructed,
	).Scan(&contactEmail)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", false, nil
		}
		return "", false, fmt.Errorf("failed to find contact_email by message id: %w", err)
	}
	return contactEmail, true, nil
}

// GetByExternalID retrieves a message history by external ID for idempotency checks
func (r *MessageHistoryRepository) GetByExternalID(ctx context.Context, workspaceID string, secretKey string, externalID string) (*domain.MessageHistory, error) {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	query := fmt.Sprintf(`SELECT %s FROM message_history WHERE external_id = $1`, messageHistorySelectFields())

	var message domain.MessageHistory
	err = scanMessage(workspaceDB.QueryRowContext(ctx, query, externalID), &message)

	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("message history with external_id %s not found", externalID)
		}
		return nil, fmt.Errorf("failed to get message history by external_id: %w", err)
	}

	// Decrypt message data after reading from database
	decryptedMessageData, err := decryptMessageData(message.MessageData, secretKey)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt message data: %w", err)
	}
	message.MessageData = decryptedMessageData

	return &message, nil
}

// GetByContact retrieves message history for a specific contact
func (r *MessageHistoryRepository) GetByContact(ctx context.Context, workspaceID string, secretKey string, contactEmail string, limit, offset int) ([]*domain.MessageHistory, int, error) {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// First get total count
	countQuery := `SELECT COUNT(*) FROM message_history WHERE contact_email = $1`
	var totalCount int
	err = workspaceDB.QueryRowContext(ctx, countQuery, contactEmail).Scan(&totalCount)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to count message history: %w", err)
	}

	// Set default limit and offset if not provided
	if limit <= 0 {
		limit = 50 // Default limit
	}
	if offset < 0 {
		offset = 0
	}

	query := fmt.Sprintf(`
		SELECT %s
		FROM message_history
		WHERE contact_email = $1
		ORDER BY sent_at DESC
		LIMIT $2 OFFSET $3
	`, messageHistorySelectFieldsWithVeridian())

	rows, err := workspaceDB.QueryContext(ctx, query, contactEmail, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query message history: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var messages []*domain.MessageHistory
	for rows.Next() {
		var message domain.MessageHistory
		if err := scanMessageWithVeridian(rows, &message); err != nil {
			return nil, 0, fmt.Errorf("failed to scan message history: %w", err)
		}

		// Decrypt message data after reading from database
		decryptedMessageData, err := decryptMessageData(message.MessageData, secretKey)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to decrypt message data: %w", err)
		}
		message.MessageData = decryptedMessageData

		messages = append(messages, &message)
	}

	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("error iterating message history rows: %w", err)
	}

	return messages, totalCount, nil
}

// GetByBroadcast retrieves message history for a specific broadcast
func (r *MessageHistoryRepository) GetByBroadcast(ctx context.Context, workspaceID string, secretKey string, broadcastID string, limit, offset int) ([]*domain.MessageHistory, int, error) {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// First get total count
	countQuery := `SELECT COUNT(*) FROM message_history WHERE broadcast_id = $1`
	var totalCount int
	err = workspaceDB.QueryRowContext(ctx, countQuery, broadcastID).Scan(&totalCount)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to count message history: %w", err)
	}

	// Set default limit and offset if not provided
	if limit <= 0 {
		limit = 50 // Default limit
	}
	if offset < 0 {
		offset = 0
	}

	query := fmt.Sprintf(`
		SELECT %s
		FROM message_history
		WHERE broadcast_id = $1
		ORDER BY sent_at DESC
		LIMIT $2 OFFSET $3
	`, messageHistorySelectFields())

	rows, err := workspaceDB.QueryContext(ctx, query, broadcastID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query message history: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var messages []*domain.MessageHistory
	for rows.Next() {
		var message domain.MessageHistory
		if err := scanMessage(rows, &message); err != nil {
			return nil, 0, fmt.Errorf("failed to scan message history: %w", err)
		}

		// Decrypt message data after reading from database
		decryptedMessageData, err := decryptMessageData(message.MessageData, secretKey)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to decrypt message data: %w", err)
		}
		message.MessageData = decryptedMessageData

		messages = append(messages, &message)
	}

	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("error iterating message history rows: %w", err)
	}

	return messages, totalCount, nil
}

// SetStatusesIfNotSet updates multiple message statuses in a single batch operation
// but only if the corresponding status timestamp is not already set
func (r *MessageHistoryRepository) SetStatusesIfNotSet(ctx context.Context, workspaceID string, updates []domain.MessageEventUpdate) error {
	// codecov:ignore:start
	ctx, span := tracing.StartServiceSpan(ctx, "MessageHistoryRepository", "SetStatusesIfNotSet")
	defer tracing.EndSpan(span, nil)
	tracing.AddAttribute(ctx, "workspaceID", workspaceID)
	tracing.AddAttribute(ctx, "updateCount", len(updates))
	// codecov:ignore:end

	if len(updates) == 0 {
		return nil
	}

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Group updates by status type for more efficient processing
	messageEventGroups := make(map[domain.MessageEvent][]domain.MessageEventUpdate)
	for _, update := range updates {
		messageEventGroups[update.Event] = append(messageEventGroups[update.Event], update)
	}

	now := time.Now().UTC()

	// Process each status group with a single query
	for messageEvent, groupUpdates := range messageEventGroups {
		// Veridian fork (2026-10-06) : refus de politique (DSN 5.7.x). On pose
		// bounce_type='PolicyBounce' + status_info SANS toucher bounced_at, pour que le
		// trigger message_history ne supprime pas le contact. Une seule requete,
		// idempotente (WHERE bounced_at IS NULL AND bounce_type IS NULL).
		if messageEvent == domain.MessageEventPolicyRefused {
			policyParts := make([]string, len(groupUpdates))
			policyArgs := []interface{}{now}
			for i, update := range groupUpdates {
				policyParts[i] = fmt.Sprintf("($%d, $%d, $%d)", len(policyArgs)+1, len(policyArgs)+2, len(policyArgs)+3)
				policyArgs = append(policyArgs, update.ID, update.StatusInfo, update.BounceType)
			}
			policyQuery := fmt.Sprintf(`
				UPDATE message_history
				SET bounce_type = updates.bounce_type,
					status_info = COALESCE(LEFT(updates.status_info, 255), message_history.status_info),
					updated_at = $1::TIMESTAMP WITH TIME ZONE
				FROM (VALUES %s) AS updates(id, status_info, bounce_type)
				WHERE message_history.id = updates.id AND message_history.bounced_at IS NULL AND message_history.bounce_type IS NULL
			`, strings.Join(policyParts, ", "))
			if _, err = workspaceDB.ExecContext(ctx, policyQuery, policyArgs...); err != nil {
				tracing.MarkSpanError(ctx, err)
				return fmt.Errorf("failed to record policy refusals: %w", err)
			}
			continue
		}

		// Determine which field to check and update based on status
		var field string
		switch messageEvent {
		case domain.MessageEventDelivered:
			field = "delivered_at"
		case domain.MessageEventFailed:
			field = "failed_at"
		case domain.MessageEventOpened:
			field = "opened_at"
		case domain.MessageEventClicked:
			field = "clicked_at"
		case domain.MessageEventBounced:
			field = "bounced_at"
		case domain.MessageEventComplained:
			field = "complained_at"
		case domain.MessageEventUnsubscribed:
			field = "unsubscribed_at"
		default:
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, fmt.Errorf("invalid status: %s", messageEvent))
			// codecov:ignore:end
			return fmt.Errorf("invalid status: %s", messageEvent)
		}

		// Veridian fork — on the Bounced group, persist the typed hard/soft
		// classification into message_history.bounce_type (column exists since
		// v8 but was never written). The VALUES row carries a 4th column
		// bounce_type; COALESCE keeps any existing value (idempotent re-dispatch).
		// Other event groups keep the original 3-column shape (no bounce_type).
		isBounce := messageEvent == domain.MessageEventBounced

		// Build VALUES clause for batch update with explicit timestamp casting and status_info
		valuesParts := make([]string, len(groupUpdates))
		args := []interface{}{now}

		for i, update := range groupUpdates {
			if isBounce {
				valuesParts[i] = fmt.Sprintf("($%d, $%d::TIMESTAMP WITH TIME ZONE, $%d, $%d)", len(args)+1, len(args)+2, len(args)+3, len(args)+4)
				args = append(args, update.ID, update.Timestamp, update.StatusInfo, update.BounceType)
			} else {
				valuesParts[i] = fmt.Sprintf("($%d, $%d::TIMESTAMP WITH TIME ZONE, $%d)", len(args)+1, len(args)+2, len(args)+3)
				args = append(args, update.ID, update.Timestamp, update.StatusInfo)
			}
		}

		valuesClause := strings.Join(valuesParts, ", ")

		var query string
		if isBounce {
			query = fmt.Sprintf(`
				UPDATE message_history
				SET %s = updates.timestamp,
					status_info = COALESCE(LEFT(updates.status_info, 255), message_history.status_info),
					bounce_type = CASE WHEN message_history.bounce_type = 'PolicyBounce' THEN updates.bounce_type ELSE COALESCE(message_history.bounce_type, updates.bounce_type) END,
					updated_at = $1::TIMESTAMP WITH TIME ZONE
				FROM (VALUES %s) AS updates(id, timestamp, status_info, bounce_type)
				WHERE message_history.id = updates.id AND %s IS NULL
			`, field, valuesClause, field)
		} else {
			query = fmt.Sprintf(`
				UPDATE message_history
				SET %s = updates.timestamp,
					status_info = COALESCE(LEFT(updates.status_info, 255), message_history.status_info),
					updated_at = $1::TIMESTAMP WITH TIME ZONE
				FROM (VALUES %s) AS updates(id, timestamp, status_info)
				WHERE message_history.id = updates.id AND %s IS NULL
			`, field, valuesClause, field)
		}
		_, err = workspaceDB.ExecContext(ctx, query, args...)
		if err != nil {
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, err)
			// codecov:ignore:end
			return fmt.Errorf("failed to batch update message statuses for status %s: %w", messageEvent, err)
		}
	}

	return nil
}

func (r *MessageHistoryRepository) SetClicked(ctx context.Context, workspaceID, id string, timestamp time.Time) error {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// First query: Update clicked_at if it's null
	clickQuery := `
		UPDATE message_history 
		SET 
			clicked_at = $1,
			updated_at = NOW()
		WHERE id = $2 AND clicked_at IS NULL
	`

	_, err = workspaceDB.ExecContext(ctx, clickQuery, timestamp, id)
	if err != nil {
		return fmt.Errorf("failed to set clicked: %w", err)
	}

	// Second query: Update opened_at if it's null as a click means the message was opened
	openQuery := `
		UPDATE message_history 
		SET 
			opened_at = $1,
			updated_at = NOW()
		WHERE id = $2 AND opened_at IS NULL
	`

	_, err = workspaceDB.ExecContext(ctx, openQuery, timestamp, id)
	if err != nil {
		return fmt.Errorf("failed to set opened: %w", err)
	}

	return nil
}

func (r *MessageHistoryRepository) SetOpened(ctx context.Context, workspaceID, id string, timestamp time.Time) error {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// First query: Update opened_at if it's null
	query := `
		UPDATE message_history 
		SET 
			opened_at = $1,
			updated_at = NOW()
		WHERE id = $2 AND opened_at IS NULL
	`

	_, err = workspaceDB.ExecContext(ctx, query, timestamp, id)
	if err != nil {
		return fmt.Errorf("failed to set opened: %w", err)
	}

	return nil
}

// ListMessages retrieves message history with cursor-based pagination and filtering
func (r *MessageHistoryRepository) ListMessages(ctx context.Context, workspaceID string, secretKey string, params domain.MessageListParams) ([]*domain.MessageHistory, string, error) {
	// codecov:ignore:start
	ctx, span := tracing.StartServiceSpan(ctx, "MessageHistoryRepository", "ListMessages")
	defer tracing.EndSpan(span, nil)
	tracing.AddAttribute(ctx, "workspaceID", workspaceID)
	// codecov:ignore:end

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, "", fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Set a reasonable default limit if not provided
	limit := params.Limit
	if limit <= 0 {
		limit = 20
	}

	// Use squirrel to build the query with placeholders
	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)
	queryBuilder := psql.Select(
		"id", "external_id", "contact_email", "broadcast_id", "automation_id", "transactional_notification_id", "list_id", "template_id", "template_version",
		"channel", "status_info", "message_data", "channel_options", "attachments", "sent_at", "delivered_at",
		"failed_at", "opened_at", "clicked_at", "bounced_at", "complained_at",
		"unsubscribed_at", "created_at", "updated_at",
	).From("message_history")

	// Apply filters using squirrel
	if params.ID != "" {
		queryBuilder = queryBuilder.Where(sq.Eq{"id": params.ID})
	}

	if params.ExternalID != "" {
		queryBuilder = queryBuilder.Where(sq.Eq{"external_id": params.ExternalID})
	}

	if params.ListID != "" {
		// Check if the list_id matches the specified list ID
		queryBuilder = queryBuilder.Where(sq.Eq{"list_id": params.ListID})
	}

	if params.Channel != "" {
		queryBuilder = queryBuilder.Where(sq.Eq{"channel": params.Channel})
	}

	if params.ContactEmail != "" {
		queryBuilder = queryBuilder.Where(sq.Eq{"contact_email": params.ContactEmail})
	}

	if params.BroadcastID != "" {
		queryBuilder = queryBuilder.Where(sq.Eq{"broadcast_id": params.BroadcastID})
	}

	if params.TemplateID != "" {
		queryBuilder = queryBuilder.Where(sq.Eq{"template_id": params.TemplateID})
	}

	// Lot 4 : filtre par type de message (meme definition que les compteurs).
	switch params.MessageType {
	case domain.VeridianMessageTypeTransactional:
		queryBuilder = queryBuilder.Where("(veridian_message_type = 'transactional' OR transactional_notification_id IS NOT NULL)")
	case domain.VeridianMessageTypeCommercial:
		queryBuilder = queryBuilder.Where("(veridian_message_type IS DISTINCT FROM 'transactional' AND transactional_notification_id IS NULL)")
	}

	if params.IsSent != nil {
		if *params.IsSent {
			queryBuilder = queryBuilder.Where(sq.NotEq{"sent_at": nil})
		} else {
			queryBuilder = queryBuilder.Where(sq.Eq{"sent_at": nil})
		}
	}

	if params.IsDelivered != nil {
		if *params.IsDelivered {
			queryBuilder = queryBuilder.Where(sq.NotEq{"delivered_at": nil})
		} else {
			queryBuilder = queryBuilder.Where(sq.Eq{"delivered_at": nil})
		}
	}

	if params.IsFailed != nil {
		if *params.IsFailed {
			queryBuilder = queryBuilder.Where(sq.NotEq{"failed_at": nil})
		} else {
			queryBuilder = queryBuilder.Where(sq.Eq{"failed_at": nil})
		}
	}

	if params.IsOpened != nil {
		if *params.IsOpened {
			queryBuilder = queryBuilder.Where(sq.NotEq{"opened_at": nil})
		} else {
			queryBuilder = queryBuilder.Where(sq.Eq{"opened_at": nil})
		}
	}

	if params.IsClicked != nil {
		if *params.IsClicked {
			queryBuilder = queryBuilder.Where(sq.NotEq{"clicked_at": nil})
		} else {
			queryBuilder = queryBuilder.Where(sq.Eq{"clicked_at": nil})
		}
	}

	if params.IsBounced != nil {
		if *params.IsBounced {
			queryBuilder = queryBuilder.Where(sq.NotEq{"bounced_at": nil})
		} else {
			queryBuilder = queryBuilder.Where(sq.Eq{"bounced_at": nil})
		}
	}

	if params.IsComplained != nil {
		if *params.IsComplained {
			queryBuilder = queryBuilder.Where(sq.NotEq{"complained_at": nil})
		} else {
			queryBuilder = queryBuilder.Where(sq.Eq{"complained_at": nil})
		}
	}

	if params.IsUnsubscribed != nil {
		if *params.IsUnsubscribed {
			queryBuilder = queryBuilder.Where(sq.NotEq{"unsubscribed_at": nil})
		} else {
			queryBuilder = queryBuilder.Where(sq.Eq{"unsubscribed_at": nil})
		}
	}

	// Time range filters
	if params.SentAfter != nil {
		queryBuilder = queryBuilder.Where(sq.GtOrEq{"sent_at": params.SentAfter})
	}

	if params.SentBefore != nil {
		queryBuilder = queryBuilder.Where(sq.LtOrEq{"sent_at": params.SentBefore})
	}

	if params.UpdatedAfter != nil {
		queryBuilder = queryBuilder.Where(sq.GtOrEq{"updated_at": params.UpdatedAfter})
	}

	if params.UpdatedBefore != nil {
		queryBuilder = queryBuilder.Where(sq.LtOrEq{"updated_at": params.UpdatedBefore})
	}

	// Handle cursor-based pagination
	if params.Cursor != "" {
		// Decode the base64 cursor
		decodedCursor, err := base64.StdEncoding.DecodeString(params.Cursor)
		if err != nil {
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, err)
			// codecov:ignore:end
			return nil, "", fmt.Errorf("invalid cursor encoding: %w", err)
		}

		// Parse the compound cursor (timestamp~id)
		cursorStr := string(decodedCursor)
		cursorParts := strings.Split(cursorStr, "~")
		if len(cursorParts) != 2 {
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, fmt.Errorf("invalid cursor format"))
			// codecov:ignore:end
			return nil, "", fmt.Errorf("invalid cursor format: expected timestamp~id")
		}

		cursorTime, err := time.Parse(time.RFC3339, cursorParts[0])
		if err != nil {
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, err)
			// codecov:ignore:end
			return nil, "", fmt.Errorf("invalid cursor timestamp format: %w", err)
		}

		cursorID := cursorParts[1]

		// Query for messages before the cursor (newer messages first)
		// Either created_at is less than cursor time
		// OR created_at equals cursor time AND id is less than cursor id
		queryBuilder = queryBuilder.Where(
			sq.Or{
				sq.Lt{"created_at": cursorTime},
				sq.And{
					sq.Eq{"created_at": cursorTime},
					sq.Lt{"id": cursorID},
				},
			},
		)
		queryBuilder = queryBuilder.OrderBy("created_at DESC", "id DESC")
	} else {
		// Default ordering when no cursor is provided - most recent first
		queryBuilder = queryBuilder.OrderBy("created_at DESC", "id DESC")
	}

	// Add limit
	queryBuilder = queryBuilder.Limit(uint64(limit + 1)) // Fetch one extra to determine if there are more results

	// Execute the query
	query, args, err := queryBuilder.ToSql()
	if err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, "", fmt.Errorf("failed to build query: %w", err)
	}

	rows, err := workspaceDB.QueryContext(ctx, query, args...)
	if err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, "", fmt.Errorf("failed to query message history: %w", err)
	}
	defer func() { _ = rows.Close() }()

	messages := []*domain.MessageHistory{}
	for rows.Next() {
		message := &domain.MessageHistory{}
		var externalID sql.NullString
		var broadcastID sql.NullString
		var automationID sql.NullString
		var transactionalNotificationID sql.NullString
		var statusInfo sql.NullString
		var attachmentsJSON []byte
		var deliveredAt, failedAt, openedAt, clickedAt, bouncedAt, complainedAt, unsubscribedAt sql.NullTime

		err := rows.Scan(
			&message.ID, &externalID, &message.ContactEmail, &broadcastID, &automationID, &transactionalNotificationID, &message.ListID, &message.TemplateID, &message.TemplateVersion,
			&message.Channel, &statusInfo, &message.MessageData, &message.ChannelOptions, &attachmentsJSON,
			&message.SentAt, &deliveredAt, &failedAt, &openedAt,
			&clickedAt, &bouncedAt, &complainedAt, &unsubscribedAt,
			&message.CreatedAt, &message.UpdatedAt,
		)

		if err != nil {
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, err)
			// codecov:ignore:end
			return nil, "", fmt.Errorf("failed to scan message history row: %w", err)
		}

		// Convert nullable fields
		if externalID.Valid {
			message.ExternalID = &externalID.String
		}

		if broadcastID.Valid {
			message.BroadcastID = &broadcastID.String
		}

		if automationID.Valid {
			message.AutomationID = &automationID.String
		}

		if transactionalNotificationID.Valid {
			message.TransactionalNotificationID = &transactionalNotificationID.String
		}

		if statusInfo.Valid {
			message.StatusInfo = &statusInfo.String
		}

		if deliveredAt.Valid {
			message.DeliveredAt = &deliveredAt.Time
		}

		if failedAt.Valid {
			message.FailedAt = &failedAt.Time
		}

		if openedAt.Valid {
			message.OpenedAt = &openedAt.Time
		}

		if clickedAt.Valid {
			message.ClickedAt = &clickedAt.Time
		}

		if bouncedAt.Valid {
			message.BouncedAt = &bouncedAt.Time
		}

		if complainedAt.Valid {
			message.ComplainedAt = &complainedAt.Time
		}

		if unsubscribedAt.Valid {
			message.UnsubscribedAt = &unsubscribedAt.Time
		}

		// Unmarshal attachments if present
		if len(attachmentsJSON) > 0 {
			if err := json.Unmarshal(attachmentsJSON, &message.Attachments); err != nil {
				// codecov:ignore:start
				tracing.MarkSpanError(ctx, err)
				// codecov:ignore:end
				return nil, "", fmt.Errorf("failed to unmarshal attachments: %w", err)
			}
		}

		// Decrypt message data after reading from database
		decryptedMessageData, err := decryptMessageData(message.MessageData, secretKey)
		if err != nil {
			// codecov:ignore:start
			tracing.MarkSpanError(ctx, err)
			// codecov:ignore:end
			return nil, "", fmt.Errorf("failed to decrypt message data: %w", err)
		}
		message.MessageData = decryptedMessageData

		messages = append(messages, message)
	}

	if err = rows.Err(); err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, "", fmt.Errorf("error iterating message history rows: %w", err)
	}

	// Determine if we have more results and generate cursor
	var nextCursor string

	// Check if we got an extra result, which indicates there are more results
	hasMore := len(messages) > limit
	if hasMore {
		// Remove the extra item
		messages = messages[:limit]
	}

	// Generate the next cursor based on the last item if we have results
	if len(messages) > 0 && hasMore {
		lastMessage := messages[len(messages)-1]
		cursorStr := fmt.Sprintf("%s~%s", lastMessage.CreatedAt.Format(time.RFC3339), lastMessage.ID)
		nextCursor = base64.StdEncoding.EncodeToString([]byte(cursorStr))
	}

	return messages, nextCursor, nil
}

func (r *MessageHistoryRepository) GetBroadcastStats(ctx context.Context, workspaceID string, id string) (*domain.MessageHistoryStatusSum, error) {
	// codecov:ignore:start
	ctx, span := tracing.StartServiceSpan(ctx, "MessageHistoryRepository", "GetBroadcastStats")
	defer tracing.EndSpan(span, nil)
	tracing.AddAttribute(ctx, "workspaceID", workspaceID)
	tracing.AddAttribute(ctx, "broadcastID", id)
	// codecov:ignore:end

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// MessageEventSent         MessageEvent = "sent"
	// MessageEventDelivered    MessageEvent = "delivered"
	// MessageEventFailed       MessageEvent = "failed"
	// MessageEventOpened       MessageEvent = "opened"
	// MessageEventClicked      MessageEvent = "clicked"
	// MessageEventBounced      MessageEvent = "bounced"
	// MessageEventComplained   MessageEvent = "complained"
	// MessageEventUnsubscribed MessageEvent = "unsubscribed"

	query := `
		SELECT 
			SUM(CASE WHEN sent_at IS NOT NULL THEN 1 ELSE 0 END) as total_sent,
			SUM(CASE WHEN delivered_at IS NOT NULL THEN 1 ELSE 0 END) as total_delivered,
			SUM(CASE WHEN failed_at IS NOT NULL THEN 1 ELSE 0 END) as total_failed,
			SUM(CASE WHEN opened_at IS NOT NULL THEN 1 ELSE 0 END) as total_opened,
			SUM(CASE WHEN clicked_at IS NOT NULL THEN 1 ELSE 0 END) as total_clicked,
			SUM(CASE WHEN bounced_at IS NOT NULL THEN 1 ELSE 0 END) as total_bounced,
			SUM(CASE WHEN complained_at IS NOT NULL THEN 1 ELSE 0 END) as total_complained,
			SUM(CASE WHEN unsubscribed_at IS NOT NULL THEN 1 ELSE 0 END) as total_unsubscribed
		FROM message_history
		WHERE broadcast_id = $1
	`

	row := workspaceDB.QueryRowContext(ctx, query, id)
	stats := &domain.MessageHistoryStatusSum{}

	// Use NullInt64 to handle NULL values from database
	var totalSent, totalDelivered, totalFailed, totalOpened sql.NullInt64
	var totalClicked, totalBounced, totalComplained, totalUnsubscribed sql.NullInt64

	err = row.Scan(
		&totalSent,
		&totalDelivered,
		&totalFailed,
		&totalOpened,
		&totalClicked,
		&totalBounced,
		&totalComplained,
		&totalUnsubscribed,
	)

	if err != nil {
		if err == sql.ErrNoRows {
			return stats, nil // Return empty stats (all zeros)
		}
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, fmt.Errorf("failed to get broadcast stats: %w", err)
	}

	// Convert nullable values to integers (use 0 for NULL values)
	if totalSent.Valid {
		stats.TotalSent = int(totalSent.Int64)
	}
	if totalDelivered.Valid {
		stats.TotalDelivered = int(totalDelivered.Int64)
	}
	if totalFailed.Valid {
		stats.TotalFailed = int(totalFailed.Int64)
	}
	if totalOpened.Valid {
		stats.TotalOpened = int(totalOpened.Int64)
	}
	if totalClicked.Valid {
		stats.TotalClicked = int(totalClicked.Int64)
	}
	if totalBounced.Valid {
		stats.TotalBounced = int(totalBounced.Int64)
	}
	if totalComplained.Valid {
		stats.TotalComplained = int(totalComplained.Int64)
	}
	if totalUnsubscribed.Valid {
		stats.TotalUnsubscribed = int(totalUnsubscribed.Int64)
	}

	return stats, nil
}

// GetBroadcastVariationStats retrieves statistics for a specific variation of a broadcast
func (r *MessageHistoryRepository) GetBroadcastVariationStats(ctx context.Context, workspaceID string, broadcastID, templateID string) (*domain.MessageHistoryStatusSum, error) {
	// codecov:ignore:start
	ctx, span := tracing.StartServiceSpan(ctx, "MessageHistoryRepository", "GetBroadcastVariationStats")
	defer tracing.EndSpan(span, nil)
	tracing.AddAttribute(ctx, "workspaceID", workspaceID)
	tracing.AddAttribute(ctx, "broadcastID", broadcastID)
	tracing.AddAttribute(ctx, "templateID", templateID)
	// codecov:ignore:end

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	query := `
		SELECT 
			SUM(CASE WHEN sent_at IS NOT NULL THEN 1 ELSE 0 END) as total_sent,
			SUM(CASE WHEN delivered_at IS NOT NULL THEN 1 ELSE 0 END) as total_delivered,
			SUM(CASE WHEN failed_at IS NOT NULL THEN 1 ELSE 0 END) as total_failed,
			SUM(CASE WHEN opened_at IS NOT NULL THEN 1 ELSE 0 END) as total_opened,
			SUM(CASE WHEN clicked_at IS NOT NULL THEN 1 ELSE 0 END) as total_clicked,
			SUM(CASE WHEN bounced_at IS NOT NULL THEN 1 ELSE 0 END) as total_bounced,
			SUM(CASE WHEN complained_at IS NOT NULL THEN 1 ELSE 0 END) as total_complained,
			SUM(CASE WHEN unsubscribed_at IS NOT NULL THEN 1 ELSE 0 END) as total_unsubscribed
		FROM message_history
		WHERE broadcast_id = $1 AND template_id = $2
	`

	row := workspaceDB.QueryRowContext(ctx, query, broadcastID, templateID)
	stats := &domain.MessageHistoryStatusSum{}

	// Use NullInt64 to handle NULL values from database
	var totalSent, totalDelivered, totalFailed, totalOpened sql.NullInt64
	var totalClicked, totalBounced, totalComplained, totalUnsubscribed sql.NullInt64

	err = row.Scan(
		&totalSent,
		&totalDelivered,
		&totalFailed,
		&totalOpened,
		&totalClicked,
		&totalBounced,
		&totalComplained,
		&totalUnsubscribed,
	)

	if err != nil {
		if err == sql.ErrNoRows {
			return stats, nil // Return empty stats (all zeros)
		}
		// codecov:ignore:start
		tracing.MarkSpanError(ctx, err)
		// codecov:ignore:end
		return nil, fmt.Errorf("failed to get broadcast variation stats: %w", err)
	}

	// Convert nullable values to integers (use 0 for NULL values)
	if totalSent.Valid {
		stats.TotalSent = int(totalSent.Int64)
	}
	if totalDelivered.Valid {
		stats.TotalDelivered = int(totalDelivered.Int64)
	}
	if totalFailed.Valid {
		stats.TotalFailed = int(totalFailed.Int64)
	}
	if totalOpened.Valid {
		stats.TotalOpened = int(totalOpened.Int64)
	}
	if totalClicked.Valid {
		stats.TotalClicked = int(totalClicked.Int64)
	}
	if totalBounced.Valid {
		stats.TotalBounced = int(totalBounced.Int64)
	}
	if totalComplained.Valid {
		stats.TotalComplained = int(totalComplained.Int64)
	}
	if totalUnsubscribed.Valid {
		stats.TotalUnsubscribed = int(totalUnsubscribed.Int64)
	}

	return stats, nil
}

// DeleteForEmail redacts the email address in all message history records for a specific email
func (r *MessageHistoryRepository) DeleteForEmail(ctx context.Context, workspaceID, email string) error {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Redact the email address by replacing it with a generic redacted identifier
	redactedEmail := "DELETED_EMAIL"
	query := `UPDATE message_history SET contact_email = $1 WHERE contact_email = $2`

	result, err := workspaceDB.ExecContext(ctx, query, redactedEmail, email)
	if err != nil {
		return fmt.Errorf("failed to redact email in message history: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get affected rows: %w", err)
	}

	// Note: We don't return an error if no rows were affected since the contact might not have any message history
	_ = rows

	return nil
}

// CountSentSinceForContact compte les messages envoyés à un destinataire depuis
// `since`. Plafond journalier par destinataire (anti-harcèlement). S'appuie sur
// l'index (contact_email, sent_at) posé par V49 : le filtre email est ultra
// sélectif (peu de messages par destinataire), le COUNT est donc index-only.
func (r *MessageHistoryRepository) CountSentSinceForContact(ctx context.Context, workspaceID, contactEmail string, since time.Time) (int, error) {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	const query = `SELECT COUNT(*) FROM message_history WHERE contact_email = $1 AND sent_at >= $2 AND failed_at IS NULL` + veridianCommercialRowSQL
	var count int
	if err := workspaceDB.QueryRowContext(ctx, query, contactEmail, since).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count messages sent to contact since: %w", err)
	}
	return count, nil
}

// CountSentSinceForSender compte les messages envoyés DEPUIS une adresse émettrice
// (FROM) depuis `since`. Plafond journalier par sender (warmup IP : max N envois/
// jour par boîte d'envoi). S'appuie sur l'index (veridian_sender_email, sent_at)
// posé par V53 : le filtre sender est ultra sélectif (peu de boîtes d'envoi par
// infra), le COUNT est donc index-only. La colonne est stockée lowercase (NULLIF
// lower à l'insert) ; on lower l'argument pour matcher (case-insensitive).
func (r *MessageHistoryRepository) CountSentSinceForSender(ctx context.Context, workspaceID, senderEmail string, since time.Time) (int, error) {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	const query = `SELECT COUNT(*) FROM message_history WHERE veridian_sender_email = lower($1) AND sent_at >= $2 AND failed_at IS NULL` + veridianCommercialRowSQL
	var count int
	if err := workspaceDB.QueryRowContext(ctx, query, senderEmail, since).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count messages sent from sender since: %w", err)
	}
	return count, nil
}

// CountSentSinceForSenderDomain compte le TOTAL des messages envoyés DEPUIS un
// DOMAINE émetteur depuis `since`, TOUTES classes de provider destinataire
// confondues (AUCUN filtre sur le domaine destinataire). C'est le COUNT du plafond
// WARMUP holistique d'une infra (« J1 = N max, toutes classes ») — par construction
// robuste aux classes MX, puisque la classe du destinataire n'intervient jamais.
// Le domaine émetteur est dérivé via lower(split_part(veridian_sender_email,'@',2))
// (colonne V53 déjà lowercase ; argument lowercé côté SQL par robustesse).
//
// Perf : filtré par sent_at (index idx_message_history_sent_at, V49) ET par le
// préfixe veridian_sender_email (index partiel V53). Le split_part du domaine
// émetteur n'a pas d'index dédié (décision « COUNT live, pas d'agrégat », cf.
// v49.go/v53.go) ; volume cold quotidien négligeable. `senderDomain` vide = 0 sans
// requête (l'appelant gère le fallback « pas d'attribution infra »).
func (r *MessageHistoryRepository) CountSentSinceForSenderDomain(ctx context.Context, workspaceID, senderDomain string, since time.Time) (int, error) {
	if senderDomain == "" {
		// Sans domaine émetteur, aucun envoi n'est attribuable à une infra : pas de
		// COUNT (l'appelant retombe sur "pas de warmup enforçable").
		return 0, nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	scope, extra := veridianSenderScopeSQL(ctx, 2, 3)
	query := `SELECT COUNT(*) FROM message_history WHERE sent_at >= $1 AND failed_at IS NULL AND ` + scope + veridianCommercialRowSQL
	var count int
	if err := workspaceDB.QueryRowContext(ctx, query, append([]interface{}{since, senderDomain}, extra...)...).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count messages sent from sender domain since: %w", err)
	}
	return count, nil
}

// CountHardBouncedSinceForSenderDomain — cf. domain.MessageHistoryRepository.
// Correctif 2026-09-29 : fusible de réputation, numérateur du taux de bounce dur.
func (r *MessageHistoryRepository) CountHardBouncedSinceForSenderDomain(ctx context.Context, workspaceID, senderDomain string, since time.Time) (int, error) {
	if senderDomain == "" {
		return 0, nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	scope, extra := veridianSenderScopeSQL(ctx, 2, 3)
	query := `SELECT COUNT(*) FROM message_history WHERE sent_at >= $1 AND ((bounced_at IS NOT NULL AND bounce_type = 'HardBounce') OR bounce_type = 'PolicyBounce') AND ` + scope + veridianCommercialRowSQL
	var count int
	if err := workspaceDB.QueryRowContext(ctx, query, append([]interface{}{since, senderDomain}, extra...)...).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count hard-bounced messages from sender domain since: %w", err)
	}
	return count, nil
}

// CountComplainedSinceForSenderDomain — cf. domain.MessageHistoryRepository.
// Correctif 2026-09-29 : fusible de réputation, une seule plainte suffit à figer.
func (r *MessageHistoryRepository) CountComplainedSinceForSenderDomain(ctx context.Context, workspaceID, senderDomain string, since time.Time) (int, error) {
	if senderDomain == "" {
		return 0, nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	scope, extra := veridianSenderScopeSQL(ctx, 2, 3)
	query := `SELECT COUNT(*) FROM message_history WHERE sent_at >= $1 AND complained_at IS NOT NULL AND ` + scope + veridianCommercialRowSQL
	var count int
	if err := workspaceDB.QueryRowContext(ctx, query, append([]interface{}{since, senderDomain}, extra...)...).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count complained messages from sender domain since: %w", err)
	}
	return count, nil
}

// ReputationCountsByClassSinceForSenderDomain — cf. domain.MessageHistoryRepository.
// Gel par couple (domaine émetteur, classe destinataire) du fusible de réputation
// (2026-10-07) : UNE requête groupée par classe persistée (veridian_provider_class),
// rejets durs et refus de politique séparés. Même fenêtre/filtres que
// CountSentSinceForSenderDomain (failed_at IS NULL) pour le dénominateur.
func (r *MessageHistoryRepository) ReputationCountsByClassSinceForSenderDomain(ctx context.Context, workspaceID, senderDomain string, since time.Time) (map[string]domain.VeridianReputationCounts, error) {
	out := map[string]domain.VeridianReputationCounts{}
	if senderDomain == "" {
		return out, nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	scope, extra := veridianSenderScopeSQL(ctx, 2, 3)
	query := `SELECT COALESCE(veridian_provider_class, ''), COUNT(*), COUNT(*) FILTER (WHERE bounced_at IS NOT NULL AND bounce_type = 'HardBounce'), COUNT(*) FILTER (WHERE bounce_type = 'PolicyBounce') FROM message_history WHERE sent_at >= $1 AND failed_at IS NULL AND ` + scope + veridianCommercialRowSQL + ` GROUP BY 1`
	rows, err := workspaceDB.QueryContext(ctx, query, append([]interface{}{since, senderDomain}, extra...)...)
	if err != nil {
		return nil, fmt.Errorf("failed to count reputation by class for sender domain since: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var class string
		var c domain.VeridianReputationCounts
		if err := rows.Scan(&class, &c.Sent, &c.HardBounces, &c.PolicyRefusals); err != nil {
			return nil, fmt.Errorf("failed to scan reputation counts by class: %w", err)
		}
		out[class] = c
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate reputation counts by class: %w", err)
	}
	return out, nil
}

// RecentClassOutcomesForSenderDomain — cf. domain.MessageHistoryRepository.
// Refus en bloc d'un fournisseur (2026-10-07) : sur les `lastN` derniers envois
// du couple (domaine émetteur, classe persistée), combien portent un refus de
// politique 5.7.x.
func (r *MessageHistoryRepository) RecentClassOutcomesForSenderDomain(ctx context.Context, workspaceID, senderDomain, class string, lastN int, since time.Time) (int, int, error) {
	if senderDomain == "" || class == "" || lastN <= 0 {
		return 0, 0, nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	scope, extra := veridianSenderScopeSQL(ctx, 3, 5)
	query := `SELECT COUNT(*), COUNT(*) FILTER (WHERE bounce_type = 'PolicyBounce') FROM (SELECT bounce_type FROM message_history WHERE sent_at >= $1 AND failed_at IS NULL AND veridian_provider_class = $2 AND ` + scope + veridianCommercialRowSQL + ` ORDER BY sent_at DESC LIMIT $4) recent`
	var sent, policy int
	if err := workspaceDB.QueryRowContext(ctx, query, append([]interface{}{since, class, senderDomain, lastN}, extra...)...).Scan(&sent, &policy); err != nil {
		return 0, 0, fmt.Errorf("failed to read recent class outcomes for sender domain: %w", err)
	}
	return sent, policy, nil
}

// CountSentSinceForDomains compte les messages envoyés depuis `since` vers une
// classe de provider concrète, identifiée par sa liste de domaines. Le domaine
// destinataire est extrait à la lecture via split_part(contact_email,'@',2) :
// la classe n'étant pas matérialisée en DB (décision V1, cf. ticket R0), on la
// dérive ici par la même table de domaines qu'en Go. `exclude=true` inverse le
// prédicat (classe "corporate" = tout domaine HORS des classes connues).
//
// Perf : filtré par sent_at (index idx_message_history_sent_at posé par V49).
// Le volume cold quotidien (dizaines de k max) rend ce COUNT négligeable. Si un
// jour il devient un point chaud, on matérialisera la classe sur message_history
// (colonne + index additifs) — pas avant d'en mesurer le besoin.
func (r *MessageHistoryRepository) CountSentSinceForDomains(ctx context.Context, workspaceID string, domains []string, exclude bool, since time.Time) (int, error) {
	if len(domains) == 0 {
		// Aucune classe connue à filtrer : un cap sur un ensemble vide n'a pas
		// de sens (0 envoi matche), sauf en exclusion où "hors de rien" = tout.
		if !exclude {
			return 0, nil
		}
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// lower() pour matcher la normalisation Go (ClassifyProviderClass lowercase
	// le domaine). Les domaines passés sont déjà en minuscules.
	op := "= ANY"
	if exclude {
		op = "<> ALL"
	}
	query := fmt.Sprintf(
		`SELECT COUNT(*) FROM message_history WHERE sent_at >= $1 AND failed_at IS NULL AND lower(split_part(contact_email, '@', 2)) %s($2)`+veridianCommercialRowSQL,
		op,
	)

	var count int
	if err := workspaceDB.QueryRowContext(ctx, query, since, pq.Array(domains)).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count messages sent to domain class since: %w", err)
	}
	return count, nil
}

// CountSentSinceForDomainsAndSenderDomain compte les messages envoyés depuis
// `since` vers une classe destinataire (liste de domaines + exclude, comme
// CountSentSinceForDomains) ET depuis une infra émettrice donnée, identifiée par
// le DOMAINE de l'adresse FROM (`senderDomain`). C'est le COUNT du plafond
// journalier par classe keyé PAR INFRA (couple domaine-émetteur × classe-
// destinataire, warm-up multi-domaine). Le domaine émetteur est dérivé en DB via
// lower(split_part(veridian_sender_email,'@',2)) : la colonne V53 est déjà
// lowercase, on lower l'argument côté SQL par robustesse.
//
// Perf : filtré par sent_at (index idx_message_history_sent_at, V49) ET par le
// préfixe veridian_sender_email (index partiel V53). Volume cold quotidien
// négligeable ; pas d'index dédié sur split_part(veridian_sender_email) (décision
// "COUNT live, pas d'agrégat" cf. v49.go/v53.go — à matérialiser seulement si
// mesuré nécessaire). `senderDomain` vide = 0 (l'appelant retombe sinon sur le
// COUNT workspace-global). Même dégradation gracieuse MX que CountSentSinceForDomains.
func (r *MessageHistoryRepository) CountSentSinceForDomainsAndSenderDomain(ctx context.Context, workspaceID string, domains []string, exclude bool, senderDomain string, since time.Time) (int, error) {
	if senderDomain == "" {
		// Sans domaine émetteur, aucun envoi n'est attribuable à une infra : un
		// COUNT par infra sur "" ne matche rien par construction. L'appelant
		// (veridian_daily_cap.go) gère le fallback workspace-global en amont ; ce
		// garde-fou évite un COUNT inutile sur split_part(...) = '' si jamais on
		// est appelé avec "".
		return 0, nil
	}
	if len(domains) == 0 {
		// Aucune classe connue à filtrer (idem CountSentSinceForDomains) : un cap
		// sur un ensemble vide n'a pas de sens hors exclusion ("hors de rien" = tout).
		if !exclude {
			return 0, nil
		}
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// lower() pour matcher la normalisation Go des domaines destinataires ET du
	// domaine émetteur. Les domaines passés sont déjà en minuscules.
	op := "= ANY"
	if exclude {
		op = "<> ALL"
	}
	query := fmt.Sprintf(
		`SELECT COUNT(*) FROM message_history
		 WHERE sent_at >= $1
		   AND failed_at IS NULL
		   AND lower(split_part(contact_email, '@', 2)) %s($2)
		   AND lower(split_part(veridian_sender_email, '@', 2)) = lower($3)`+veridianCommercialRowSQL,
		op,
	)

	var count int
	if err := workspaceDB.QueryRowContext(ctx, query, since, pq.Array(domains), senderDomain).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count messages sent to domain class from sender domain since: %w", err)
	}
	return count, nil
}

// CountSentSinceForClass compte les messages envoyés depuis `since` dont la
// classe de provider destinataire PERSISTÉE (veridian_provider_class, V55) est
// EXACTEMENT `class`. Contrairement à CountSentSinceForDomains, aucune
// dérivation par liste de domaines : un match exact sur la colonne, posée par le
// worker AVANT l'envoi (worker.go:processEntry) pour CHAQUE message (suffixe
// connu ou classification MX, Lot 4). Fixe l'incident du 28/09 : les classes
// MX (ovh/ionos/apple_icloud/security_gateway/other_hoster/corporate_selfhost)
// n'ont pas de liste de domaines statique → CountSentSinceForDomains y renvoyait
// toujours 0. Indexé (idx_message_history_provider_class_sender_sent_at, V55,
// préfixe class). `class` vide = 0 sans requête (pas de classe = rien à
// compter).
func (r *MessageHistoryRepository) CountSentSinceForClass(ctx context.Context, workspaceID, class string, since time.Time) (int, error) {
	if class == "" {
		return 0, nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	const query = `SELECT COUNT(*) FROM message_history WHERE veridian_provider_class = $1 AND sent_at >= $2 AND failed_at IS NULL` + veridianCommercialRowSQL
	var count int
	if err := workspaceDB.QueryRowContext(ctx, query, class, since).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count messages sent to provider class since: %w", err)
	}
	return count, nil
}

// CountSentSinceForClassAndSenderDomain est le jumeau PAR INFRA ÉMETTRICE de
// CountSentSinceForClass : compte les messages envoyés depuis `since` vers la
// classe `class` (match exact, colonne persistée) ET depuis le domaine émetteur
// `senderDomain` (lower(split_part(veridian_sender_email,'@',2)), comme
// CountSentSinceForDomainsAndSenderDomain). C'est le COUNT du plafond journalier
// par classe keyé PAR INTÉGRATION : chaque domaine d'envoi monte son propre
// volume vers une classe indépendamment des autres intégrations du workspace.
// `senderDomain` vide = 0 sans requête (l'appelant retombe sur
// CountSentSinceForClass workspace-global).
func (r *MessageHistoryRepository) CountSentSinceForClassAndSenderDomain(ctx context.Context, workspaceID, class, senderDomain string, since time.Time) (int, error) {
	if class == "" || senderDomain == "" {
		return 0, nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	const query = `SELECT COUNT(*) FROM message_history
		 WHERE veridian_provider_class = $1
		   AND sent_at >= $2
		   AND failed_at IS NULL
		   AND lower(split_part(veridian_sender_email, '@', 2)) = lower($3)` + veridianCommercialRowSQL
	var count int
	if err := workspaceDB.QueryRowContext(ctx, query, class, since, senderDomain).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count messages sent to provider class from sender domain since: %w", err)
	}
	return count, nil
}

// ReserveDailyQuota atomically and idempotently reserves one unit before SMTP.
// The reservation row is inserted first, serializing concurrent attempts for
// the same logical message; the counter UPDATE serializes distinct messages
// sharing the same key and enforces used < cap in PostgreSQL.
func (r *MessageHistoryRepository) ReserveDailyQuota(ctx context.Context, workspaceID string, reservation domain.VeridianDailyQuotaReservation) (domain.VeridianDailyQuotaReservationResult, error) {
	result := domain.VeridianDailyQuotaReservationResult{}
	if reservation.Cap <= 0 || reservation.MessageID == "" {
		return result, fmt.Errorf("invalid daily quota reservation")
	}

	key := reservation.Key
	key.WorkspaceID = workspaceID
	key.Kind = strings.ToLower(strings.TrimSpace(key.Kind))
	key.SenderDomain = strings.ToLower(strings.TrimSpace(key.SenderDomain))
	key.ProfileID = strings.TrimSpace(key.ProfileID)
	key.ProviderClass = strings.ToLower(strings.TrimSpace(key.ProviderClass))
	if key.Kind != domain.VeridianDailyQuotaKindProfile && key.SenderDomain == "" {
		return result, fmt.Errorf("sender domain is required for daily quota")
	}
	if key.Kind != domain.VeridianDailyQuotaKindProviderClass && key.Kind != domain.VeridianDailyQuotaKindWarmup && key.Kind != domain.VeridianDailyQuotaKindProfile {
		return result, fmt.Errorf("invalid daily quota kind: %s", key.Kind)
	}
	if key.Kind == domain.VeridianDailyQuotaKindProfile && key.ProfileID == "" {
		return result, fmt.Errorf("profile ID is required for profile daily quota")
	}
	if key.Kind == domain.VeridianDailyQuotaKindProviderClass && key.ProviderClass == "" {
		return result, fmt.Errorf("provider class is required for provider-class quota")
	}
	// V55 named this generic counter dimension sender_domain. For the new profile
	// quota kind it stores the exact IntegrationID; quota_kind keeps namespaces
	// disjoint. No address/domain approximation is involved.
	counterScope := key.SenderDomain
	if key.Kind == domain.VeridianDailyQuotaKindProfile {
		counterScope = key.ProfileID
	}
	// Lot 4 (08/10/2026) : Day est le libelle (date civile locale du profil), DayStart
	// et DayEnd les bornes exactes du jour local (23 h / 25 h les jours d heure d ete).
	// Sans bornes (appelants anterieurs), jour UTC de 24 h comme avant.
	day := key.Day.UTC().Truncate(24 * time.Hour)
	dayStart, dayEnd := key.DayStart.UTC(), key.DayEnd.UTC()
	if key.DayStart.IsZero() || key.DayEnd.IsZero() || !dayEnd.After(dayStart) {
		dayStart, dayEnd = day, day.Add(24*time.Hour)
	}
	dayParam := day.Format("2006-01-02")

	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return result, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return result, fmt.Errorf("begin daily quota reservation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var inserted int
	err = tx.QueryRowContext(ctx, `
		INSERT INTO veridian_daily_quota_reservations
			(workspace_id, message_id, quota_kind, quota_day, sender_domain, provider_class)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (workspace_id, message_id, quota_kind) DO NOTHING
		RETURNING 1
	`, workspaceID, reservation.MessageID, key.Kind, dayParam, counterScope, key.ProviderClass).Scan(&inserted)
	if err != nil && err != sql.ErrNoRows {
		return result, fmt.Errorf("insert daily quota reservation: %w", err)
	}
	if err == sql.ErrNoRows {
		var existingDay time.Time
		var existingSender, existingClass string
		if err := tx.QueryRowContext(ctx, `
			SELECT quota_day, sender_domain, provider_class
			FROM veridian_daily_quota_reservations
			WHERE workspace_id=$1 AND message_id=$2 AND quota_kind=$3
		`, workspaceID, reservation.MessageID, key.Kind).Scan(&existingDay, &existingSender, &existingClass); err != nil {
			return result, fmt.Errorf("read existing daily quota reservation: %w", err)
		}
		if existingDay.Equal(day) && (existingSender != counterScope || existingClass != key.ProviderClass) {
			return result, fmt.Errorf("daily quota reservation key mismatch for message %s", reservation.MessageID)
		}
		if existingDay.Equal(day) {
			if err := tx.Commit(); err != nil {
				return result, fmt.Errorf("commit existing daily quota reservation: %w", err)
			}
			result.Reserved = true
			result.AlreadyReserved = true
			return result, nil
		}

		// The uniqueness key is message-scoped across days. Rotate a stale prior-day
		// reservation so a retry cannot remain blocked forever at midnight. The old
		// day's counter remains untouched as an audit of capacity consumed then.
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM veridian_daily_quota_reservations
			WHERE workspace_id=$1 AND message_id=$2 AND quota_kind=$3
		`, workspaceID, reservation.MessageID, key.Kind); err != nil {
			return result, fmt.Errorf("delete stale daily quota reservation: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO veridian_daily_quota_reservations
				(workspace_id, message_id, quota_kind, quota_day, sender_domain, provider_class)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, workspaceID, reservation.MessageID, key.Kind, dayParam, counterScope, key.ProviderClass); err != nil {
			return result, fmt.Errorf("rotate stale daily quota reservation: %w", err)
		}
	}

	// Seed a newly created counter from accepted historical sends only. Failed
	// pre-SMTP policy rows carry sent_at in legacy data and must not consume cap.
	// Le debut/fin du jour local bornent le comptage (lot 4) : un jour d heure d ete
	// dure 23 h, un jour d heure d hiver 25 h.
	initialCountSQL := `SELECT COUNT(*) FROM message_history WHERE sent_at >= $1 AND sent_at < $3 AND failed_at IS NULL` + veridianCommercialRowSQL
	args := []interface{}{dayStart, counterScope, dayEnd}
	if key.Kind == domain.VeridianDailyQuotaKindProfile {
		initialCountSQL += ` AND veridian_profile_id = $2`
	} else {
		initialCountSQL += ` AND lower(split_part(veridian_sender_email, '@', 2)) = $2`
	}
	if key.Kind == domain.VeridianDailyQuotaKindProviderClass {
		initialCountSQL += fmt.Sprintf(` AND veridian_provider_class = $%d`, len(args)+1)
		args = append(args, key.ProviderClass)
	}
	var initialUsed int
	if err := tx.QueryRowContext(ctx, initialCountSQL, args...).Scan(&initialUsed); err != nil {
		return result, fmt.Errorf("initialize daily quota from message history: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO veridian_daily_quota_counters
			(workspace_id, quota_day, quota_kind, sender_domain, provider_class, used)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (workspace_id, quota_day, quota_kind, sender_domain, provider_class) DO NOTHING
	`, workspaceID, dayParam, key.Kind, counterScope, key.ProviderClass, initialUsed); err != nil {
		return result, fmt.Errorf("initialize daily quota counter: %w", err)
	}

	err = tx.QueryRowContext(ctx, `
		UPDATE veridian_daily_quota_counters
		SET used = used + 1, updated_at = NOW()
		WHERE workspace_id=$1 AND quota_day=$2 AND quota_kind=$3
		  AND sender_domain=$4 AND provider_class=$5 AND used < $6
		RETURNING used
	`, workspaceID, dayParam, key.Kind, counterScope, key.ProviderClass, reservation.Cap).Scan(&result.Used)
	if err == sql.ErrNoRows {
		_ = tx.QueryRowContext(ctx, `
			SELECT used FROM veridian_daily_quota_counters
			WHERE workspace_id=$1 AND quota_day=$2 AND quota_kind=$3
			  AND sender_domain=$4 AND provider_class=$5
		`, workspaceID, dayParam, key.Kind, counterScope, key.ProviderClass).Scan(&result.Used)
		return result, nil // rollback removes the provisional reservation
	}
	if err != nil {
		return result, fmt.Errorf("increment daily quota counter: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("commit daily quota reservation: %w", err)
	}
	result.Reserved = true
	return result, nil
}

func (r *MessageHistoryRepository) ReleaseDailyQuota(ctx context.Context, workspaceID, messageID, quotaKind string) error {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin daily quota release: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var day time.Time
	var senderDomain, providerClass string
	err = tx.QueryRowContext(ctx, `
		DELETE FROM veridian_daily_quota_reservations
		WHERE workspace_id=$1 AND message_id=$2 AND quota_kind=$3
		RETURNING quota_day, sender_domain, provider_class
	`, workspaceID, messageID, quotaKind).Scan(&day, &senderDomain, &providerClass)
	if err == sql.ErrNoRows {
		return tx.Commit()
	}
	if err != nil {
		return fmt.Errorf("delete daily quota reservation: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE veridian_daily_quota_counters
		SET used=GREATEST(used-1, 0), updated_at=NOW()
		WHERE workspace_id=$1 AND quota_day=$2 AND quota_kind=$3
		  AND sender_domain=$4 AND provider_class=$5
	`, workspaceID, day.UTC().Format("2006-01-02"), quotaKind, senderDomain, providerClass); err != nil {
		return fmt.Errorf("decrement daily quota counter: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit daily quota release: %w", err)
	}
	return nil
}

func (r *MessageHistoryRepository) ListUnclassifiedSuccessfulMessagesSince(ctx context.Context, workspaceID string, since time.Time) ([]domain.VeridianUnclassifiedSuccessfulMessage, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	rows, err := db.QueryContext(ctx, `
		SELECT id, contact_email FROM message_history
		WHERE sent_at >= $1 AND failed_at IS NULL AND veridian_provider_class IS NULL
		ORDER BY sent_at ASC
	`, since)
	if err != nil {
		return nil, fmt.Errorf("list unclassified successful messages: %w", err)
	}
	defer rows.Close()
	var messages []domain.VeridianUnclassifiedSuccessfulMessage
	for rows.Next() {
		var message domain.VeridianUnclassifiedSuccessfulMessage
		if err := rows.Scan(&message.ID, &message.ContactEmail); err != nil {
			return nil, fmt.Errorf("scan unclassified successful message: %w", err)
		}
		messages = append(messages, message)
	}
	return messages, rows.Err()
}

func (r *MessageHistoryRepository) SetMessageProviderClassIfEmpty(ctx context.Context, workspaceID, messageID, providerClass string) error {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}
	_, err = db.ExecContext(ctx, `UPDATE message_history SET veridian_provider_class=lower($2) WHERE id=$1 AND veridian_provider_class IS NULL`, messageID, providerClass)
	if err != nil {
		return fmt.Errorf("backfill message provider class: %w", err)
	}
	return nil
}

// ExistsContentHashSince retourne true s'il existe déjà un envoi portant
// `contentHash` depuis `since` vers la même classe (dérivée par la liste de
// `domains`, cf. CountSentSinceForDomains). Anti-hash identique par classe (cold
// outbound). EXISTS index-only via idx_message_history_content_hash_sent_at
// (préfixe veridian_content_hash ultra sélectif + sent_at). Le filtre par classe
// réutilise le même prédicat domaine `= ANY` / `<> ALL` que le daily cap (même
// dégradation gracieuse MX : domaines vide non-exclude → false sans requête).
// Cf. internal/domain/message_history.go + veridian_content_hash.go.
func (r *MessageHistoryRepository) ExistsContentHashSince(ctx context.Context, workspaceID, contentHash string, domains []string, exclude bool, since time.Time) (bool, error) {
	if contentHash == "" {
		// Pas de hash = rien à dédupliquer (envoi non-cold / anti-hash off).
		return false, nil
	}
	if len(domains) == 0 && !exclude {
		// Classe à liste vide non-exclude (classe MX : domaine non matérialisé) :
		// aucun envoi ne matche par construction → dégradation gracieuse assumée
		// (cohérente avec CountSentSinceForDomains), pas de requête.
		return false, nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// lower() pour matcher la normalisation Go du domaine (cf. CountSentSinceForDomains).
	op := "= ANY"
	if exclude {
		op = "<> ALL"
	}
	query := fmt.Sprintf(
		`SELECT EXISTS(
			SELECT 1 FROM message_history
			WHERE veridian_content_hash = $1
			  AND sent_at >= $2
			  AND lower(split_part(contact_email, '@', 2)) %s($3)
		)`,
		op,
	)

	var exists bool
	if err := workspaceDB.QueryRowContext(ctx, query, contentHash, since, pq.Array(domains)).Scan(&exists); err != nil {
		return false, fmt.Errorf("failed to check content hash existence since: %w", err)
	}
	return exists, nil
}

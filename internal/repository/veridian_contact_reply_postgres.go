package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/refus"
)

// veridianContactReplyRepository implémente domain.VeridianContactReplyRepository :
// persistance du signal durable "ce contact a répondu" (stop-on-reply cold, Lot 3).
// Workspace-scoped : la table veridian_contact_reply vit dans la DB de chaque
// workspace (créée par la migration V51 / init.go), résolue via GetConnection.
type veridianContactReplyRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewVeridianContactReplyRepository crée le repo du signal stop-on-reply.
func NewVeridianContactReplyRepository(workspaceRepo domain.WorkspaceRepository) domain.VeridianContactReplyRepository {
	return &veridianContactReplyRepository{
		workspaceRepo: workspaceRepo,
	}
}

// MarkReplied pose (idempotemment) le signal 'replied'. ON CONFLICT ON CONSTRAINT veridian_contact_reply_pkey
// DO NOTHING : le PREMIER signal gagne, un re-dispatch IMAP ne double rien. L'email
// est normalisé lowercase pour cohérence avec HasReplied et les autres tables.
func (r *veridianContactReplyRepository) MarkReplied(ctx context.Context, workspaceID string, reply *domain.VeridianContactReply) error {
	if reply == nil {
		return fmt.Errorf("reply is nil")
	}
	email := strings.ToLower(strings.TrimSpace(reply.ContactEmail))
	if email == "" {
		return fmt.Errorf("contact_email is required")
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// matched_message_id nullable : NULL en fallback (pas d'envoi cité).
	var matchedMessageID sql.NullString
	if strings.TrimSpace(reply.MatchedMessageID) != "" {
		matchedMessageID = sql.NullString{String: reply.MatchedMessageID, Valid: true}
	}

	replyType := string(reply.ReplyType)
	if replyType == "" {
		replyType = string(domain.VeridianReplyTypeHuman)
	}

	// Premier signal gagne (ON CONFLICT), SAUF promotion : une ligne auto/challenge
	// existante est remplacee par une reponse humaine (sinon un auto-repondeur arrive
	// en premier masquerait pour toujours la vraie reponse).
	query := `
		INSERT INTO veridian_contact_reply (contact_email, replied_at, match_type, matched_message_id, reply_type)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT ON CONSTRAINT veridian_contact_reply_pkey DO UPDATE SET
			replied_at = EXCLUDED.replied_at,
			match_type = EXCLUDED.match_type,
			matched_message_id = EXCLUDED.matched_message_id,
			reply_type = EXCLUDED.reply_type
		WHERE veridian_contact_reply.reply_type <> 'human' AND EXCLUDED.reply_type = 'human'
	`
	if _, err := workspaceDB.ExecContext(ctx, query,
		email,
		reply.RepliedAt,
		string(reply.MatchType),
		matchedMessageID,
		replyType,
	); err != nil {
		return fmt.Errorf("failed to mark contact replied: %w", err)
	}
	return nil
}

// HasReplied retourne true si le contact a déjà un signal 'replied'. Lookup PK
// (contact_email) → O(1). L'email est normalisé lowercase (le caller le fait aussi,
// défense en profondeur ici).
func (r *veridianContactReplyRepository) HasReplied(ctx context.Context, workspaceID, email string) (bool, error) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return false, nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	var exists bool
	query := `SELECT EXISTS(SELECT 1 FROM veridian_contact_reply WHERE contact_email = $1 AND reply_type = 'human')`
	if err := workspaceDB.QueryRowContext(ctx, query, normalized).Scan(&exists); err != nil {
		return false, fmt.Errorf("failed to check contact replied: %w", err)
	}
	return exists, nil
}

// CountRepliedSince compte les contacts ayant répondu dans la fenêtre
// [since, until[. Bornes optionnelles : since.IsZero() = pas de borne basse,
// until.IsZero() = pas de borne haute. Sert le KPI reply rate du dashboard.
// COUNT(*) sur la table (1 ligne = 1 contact ayant répondu ≥1 fois) → renvoie
// donc le nombre de contacts uniques ayant répondu sur la période.
func (r *veridianContactReplyRepository) CountRepliedSince(
	ctx context.Context,
	workspaceID string,
	since, until time.Time,
) (int, error) {
	return r.countRepliedSince(ctx, workspaceID, since, until, false)
}

// CountHumanRepliedSince : meme fenetre, restreinte a reply_type = 'human'.
func (r *veridianContactReplyRepository) CountHumanRepliedSince(
	ctx context.Context,
	workspaceID string,
	since, until time.Time,
) (int, error) {
	return r.countRepliedSince(ctx, workspaceID, since, until, true)
}

func (r *veridianContactReplyRepository) countRepliedSince(
	ctx context.Context,
	workspaceID string,
	since, until time.Time,
	humanOnly bool,
) (int, error) {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)
	sb := psql.Select("COUNT(*)").From("veridian_contact_reply")
	if humanOnly {
		sb = sb.Where(sq.Eq{"reply_type": string(domain.VeridianReplyTypeHuman)})
	}
	if !since.IsZero() {
		sb = sb.Where(sq.GtOrEq{"replied_at": since})
	}
	if !until.IsZero() {
		sb = sb.Where(sq.Lt{"replied_at": until})
	}

	query, args, err := sb.ToSql()
	if err != nil {
		return 0, fmt.Errorf("failed to build reply count query: %w", err)
	}

	var count int
	if err := workspaceDB.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count replied contacts: %w", err)
	}
	return count, nil
}

// Bloque implémente le prédicat « bloqué » (voir domain.VeridianContactReplyRepository.Bloque). Tout en une requête,
// dans la base de l'espace. La réponse « reçue » est la plus récente des réponses humaines de confiance (même règle
// de provenance que replystop : message_id, ou expéditeur hors port 25 public) et de la réponse rangée. Une levée
// couvre la réponse si reponse_vue_le >= cette date. Une erreur remonte : l'appelant réessaie, il n'envoie pas.
func (r *veridianContactReplyRepository) Bloque(ctx context.Context, workspaceID, email string) (bool, error) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return false, nil
	}
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return true, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	var bloque bool
	// Sans opposition ni levée, la règle est EXACTEMENT celle de HasReplied (même filtre, même table) : le prédicat ne
	// change rien pour qui n'a pas été levé. La boîte n'est lue qu'avec une levée, pour voir une réponse plus récente.
	query := requeteBloque
	if err := workspaceDB.QueryRowContext(ctx, query, normalized).Scan(&bloque); err != nil {
		return true, fmt.Errorf("failed to check contact blocked: %w", err)
	}
	return bloque, nil
}

// requeteBloque : le SQL du prédicat « bloqué » (une seule requête, paramètre $1 = email normalisé). Exporté pour l'essai
// EXPLAIN, qui doit mesurer exactement la requête exécutée.
//
// « autre adresse » (fiche 136) : la personne a répondu à un de nos mails, reçu sur une AUTRE de ses adresses. Seul un message qui cite
// notre mail compte. Un refus gardé après l'effacement de la fiche bloque aussi, jusqu'à ce qu'une personne le lève.
var requeteBloque = `
		SELECT
			CASE
				WHEN EXISTS (SELECT 1 FROM veridian_contact_opposition o WHERE o.contact_email = $1 AND o.annulee_at IS NULL) THEN TRUE
				WHEN EXISTS (SELECT 1 FROM veridian_refus f WHERE f.empreinte = ` + refus.EmpreinteSQL("$1::text") + ` AND f.motif IN ('reponse', 'opposition')) THEN TRUE
				WHEN NOT EXISTS (SELECT 1 FROM veridian_contact_levee l WHERE l.contact_email = $1) THEN
					EXISTS (SELECT 1 FROM veridian_contact_reply r WHERE r.contact_email = $1 AND r.reply_type = 'human')
					OR EXISTS (SELECT 1 ` + refus.AutreAdresseSQL + `)
				ELSE COALESCE((
					SELECT GREATEST(
						(SELECT MAX(COALESCE(m.received_at, m.occurred_at)) FROM veridian_mail_message m
						  WHERE m.direction = 'in' AND m.kind = 'reply_human' AND m.contact_email = $1
						    AND (m.link->>'match_type' = 'message_id'
						         OR (m.link->>'match_type' = 'sender' AND NOT starts_with(COALESCE(m.mailbox_integration_id, ''), 'mx:')))),
						(SELECT MAX(COALESCE(m.received_at, m.occurred_at)) ` + refus.AutreAdresseSQL + `),
						(SELECT MAX(r.replied_at) FROM veridian_contact_reply r WHERE r.contact_email = $1 AND r.reply_type = 'human'))
					> (SELECT l.reponse_vue_le FROM veridian_contact_levee l WHERE l.contact_email = $1)
				), FALSE)
			END`

// RequeteBloque rend le SQL du prédicat « bloqué », tel qu'exécuté.
func RequeteBloque() string { return requeteBloque }

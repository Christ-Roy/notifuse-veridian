// Package replystop arrête la séquence d'une personne dès que sa réponse est RANGÉE dans la boîte unifiée, quel que soit le jour où
// la boîte a été lue (28/12/2026, fiche 123).
//
// Pourquoi : la détection de réponse travaille au passage du mail dans le relèveur IMAP, qui ne regarde qu'une fenêtre. Une réponse
// rangée autrement (boîte reconnectée après une panne, reprise d'historique) s'affichait sans rien arrêter : deux personnes de
// un espace client avaient répondu en novembre, l'une était encore dans sa séquence fin décembre.
//
// À chaque tour, le dû se recalcule depuis la base : une réponse humaine rangée, arrivée après notre premier envoi de prospection à
// cette personne, et sans signal « a répondu ». Rien n'est mis en file, donc rien ne se perd. Le signal est celui du relèveur
// (service.VeridianReplyService) : la garde finale de la file et le planificateur le lisent déjà avant chaque relance.
package replystop

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mxauth"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Connector ouvre la base d'un espace.
type Connector interface {
	GetConnection(ctx context.Context, workspaceID string) (*sql.DB, error)
}

// Recorder pose le signal « a répondu » et sort la personne de ses séquences (service.VeridianReplyService).
type Recorder interface {
	RecordStoredReply(ctx context.Context, workspaceID string, det domain.VeridianReplyDetection, at time.Time) error
}

// Reply : une réponse rangée que personne n'a encore signalée.
type Reply struct {
	Detection domain.VeridianReplyDetection
	At        time.Time
}

// dueSQL : la première réponse humaine de chaque personne sans signal. Un lien par le seul expéditeur ne vaut rien pour un mail reçu
// sur le port 25 public ($1 : son From se forge), sauf vérification faite à l'arrivée, qui a alors déjà posé le signal.
const dueSQL = `
	SELECT DISTINCT ON (lower(m.contact_email)) lower(m.contact_email), COALESCE(m.link->>'sent_message_id', ''),
	       m.link->>'match_type', COALESCE(m.received_at, m.occurred_at) AS recu
	  FROM veridian_mail_message m
	 WHERE m.direction = 'in' AND m.kind = 'reply_human' AND m.contact_email <> ''
	   AND (m.link->>'match_type' = 'message_id'
	        OR (m.link->>'match_type' = 'sender' AND NOT starts_with(COALESCE(m.mailbox_integration_id, ''), $1)))
	   AND NOT EXISTS (SELECT 1 FROM veridian_contact_reply r WHERE r.contact_email = lower(m.contact_email) AND r.reply_type = 'human')
	   AND EXISTS (SELECT 1 FROM message_history h WHERE h.contact_email IN (m.contact_email, lower(m.contact_email))
	                 AND (h.automation_id IS NOT NULL OR h.broadcast_id IS NOT NULL)
	                 AND h.sent_at < COALESCE(m.received_at, m.occurred_at))
	 ORDER BY lower(m.contact_email), COALESCE(m.received_at, m.occurred_at)
	 LIMIT 500`

// Due rend les réponses à signaler dans un espace.
func Due(ctx context.Context, db *sql.DB) ([]Reply, error) {
	rows, err := db.QueryContext(ctx, dueSQL, mxauth.SourceID+":")
	if err != nil {
		return nil, fmt.Errorf("réponses rangées : %w", err)
	}
	defer rows.Close()
	var out []Reply
	for rows.Next() {
		var email, sent, match string
		var at time.Time
		if err := rows.Scan(&email, &sent, &match, &at); err != nil {
			return nil, fmt.Errorf("réponses rangées : %w", err)
		}
		det := domain.VeridianReplyDetection{IsReply: true, ContactEmail: email, MatchedMessageID: sent,
			MatchType: domain.VeridianReplyMatchSenderFallback, ReplyType: domain.VeridianReplyTypeHuman}
		if match == "message_id" {
			det.MatchType = domain.VeridianReplyMatchMessageID
		}
		out = append(out, Reply{Detection: det, At: at.UTC()})
	}
	return out, rows.Err()
}

// Worker fait le tour des espaces.
type Worker struct {
	WS       Connector
	List     func(ctx context.Context) ([]*domain.Workspace, error)
	Recorder Recorder
	Leads    func() bool // deux copies : une seule signale (fiche 101)
	Log      logger.Logger
	Every    time.Duration
}

// Run tourne jusqu'à l'arrêt de l'application.
func (w *Worker) Run(ctx context.Context) {
	every := w.Every
	if every <= 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if w.Leads == nil || w.Leads() {
			w.Pass(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Pass fait un tour et rend le nombre de personnes signalées. Un espace en échec n'arrête pas les autres.
func (w *Worker) Pass(ctx context.Context) int {
	wss, err := w.List(ctx)
	if err != nil {
		w.Log.WithField("error", err.Error()).Error("Arrêt sur réponse rangée : lecture des espaces impossible")
		return 0
	}
	total := 0
	for _, ws := range wss {
		if ctx.Err() != nil {
			return total
		}
		if ws == nil || ws.ID == "" {
			continue
		}
		n, err := w.workspace(ctx, ws.ID)
		total += n
		log := w.Log.WithField("workspace_id", ws.ID)
		if err != nil {
			log.WithField("error", err.Error()).Error("Arrêt sur réponse rangée : non abouti, nouvel essai au prochain tour")
		}
		if n > 0 {
			log.WithField("count", n).Info("Arrêt sur réponse rangée : personnes sorties de leur séquence")
		}
	}
	return total
}

func (w *Worker) workspace(ctx context.Context, ws string) (int, error) {
	db, err := w.WS.GetConnection(ctx, ws)
	if err != nil {
		return 0, err
	}
	due, err := Due(ctx, db)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range due {
		if err := w.Recorder.RecordStoredReply(ctx, ws, r.Detection, r.At); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

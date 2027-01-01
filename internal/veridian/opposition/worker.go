package opposition

import (
	"context"
	"database/sql"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Connector ouvre la base d'un espace.
type Connector interface {
	GetConnection(ctx context.Context, workspaceID string) (*sql.DB, error)
}

// Pending : une réponse humaine à examiner (corps déchiffré par la boîte).
type Pending struct {
	ID           string
	ContactEmail string
	Body         string
	At           time.Time
}

// Reader lit les réponses à examiner et chiffre la phrase gardée (implémenté par la boîte, mailbox.Store).
type Reader interface {
	Pending(ctx context.Context, ws string, since time.Time, limit int) ([]Pending, error)
	MarkChecked(ctx context.Context, ws string, ids []string, at time.Time) error
	Seal(ws, plain string) (string, error)
}

// Worker examine les réponses humaines et pose les oppositions. Leader seulement (fiche 101).
type Worker struct {
	WS     Connector
	List   func(ctx context.Context) ([]*domain.Workspace, error)
	Reader Reader
	Config Config
	Leads  func() bool
	Log    logger.Logger
	Every  time.Duration
	Now    func() time.Time

	lastErase time.Time // dernier balayage d'effacement (une fois par heure)
}

const batch = 200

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

// Pass fait un tour et rend le nombre d'oppositions posées. Un espace en échec n'arrête pas les autres.
// Journal : identifiants et motifs seulement, jamais le texte ni la phrase.
func (w *Worker) Pass(ctx context.Context) int {
	wss, err := w.List(ctx)
	if err != nil {
		w.Log.WithField("error", err.Error()).Error("Opposition : lecture des espaces impossible")
		return 0
	}
	total := 0
	erase := w.erasureDue()
	for _, ws := range wss {
		if ctx.Err() != nil {
			return total
		}
		if ws == nil || ws.ID == "" {
			continue
		}
		if erase {
			w.effacer(ctx, ws.ID)
		}
		if !w.Config.Covers(ws.ID) {
			continue
		}
		n, err := w.workspace(ctx, ws.ID)
		total += n
		if err != nil {
			w.Log.WithField("workspace_id", ws.ID).WithField("error", err.Error()).Error("Opposition : non abouti, nouvel essai au prochain tour")
		}
		if n > 0 {
			w.Log.WithField("workspace_id", ws.ID).WithField("count", n).Info("Opposition : contacts posés en opposition")
		}
	}
	return total
}

// erasureDue dit si le balayage d'effacement doit tourner à ce tour : une fois par heure, pas à chaque minute
// (il ouvre une connexion par espace, y compris là où rien n'est allumé).
func (w *Worker) erasureDue() bool {
	now := w.now()
	if !w.lastErase.IsZero() && now.Sub(w.lastErase) < time.Hour {
		return false
	}
	w.lastErase = now
	return true
}

// effacer vide les phrases des contacts disparus (toujours, détection allumée ou non). Un échec se journalise et se reprend au tour suivant.
func (w *Worker) effacer(ctx context.Context, ws string) {
	db, err := w.WS.GetConnection(ctx, ws)
	if err != nil {
		w.Log.WithField("workspace_id", ws).WithField("error", err.Error()).Error("Opposition : effacement non abouti")
		return
	}
	if _, err := EffacerPhrasesOrphelines(ctx, db); err != nil {
		w.Log.WithField("workspace_id", ws).WithField("error", err.Error()).Error("Opposition : effacement non abouti")
	}
}

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now().UTC()
}

func (w *Worker) workspace(ctx context.Context, ws string) (int, error) {
	db, err := w.WS.GetConnection(ctx, ws)
	if err != nil {
		return 0, err
	}
	items, err := w.Reader.Pending(ctx, ws, w.Config.Since, batch)
	if err != nil {
		return 0, err
	}
	n := 0
	var done []string
	flush := func() error {
		return w.Reader.MarkChecked(ctx, ws, done, w.now())
	}
	for _, it := range items {
		v := Detect(it.Body)
		if v.Oppose {
			sealed, err := w.Reader.Seal(ws, v.Phrase)
			if err != nil {
				_ = flush()
				return n, err
			}
			posee, err := Record(ctx, db, it.ContactEmail, it.ID, v.Motif, sealed, it.At)
			if err != nil {
				_ = flush()
				return n, err
			}
			if posee {
				n++
				w.Log.WithField("workspace_id", ws).WithField("message_id", it.ID).WithField("motif", v.Motif).Info("Opposition : réponse retenue")
			}
		}
		done = append(done, it.ID)
	}
	if err := flush(); err != nil {
		return n, err
	}
	return n, nil
}

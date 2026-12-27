package seqcap

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Sender poste un événement signé au Hub, une fois, et rend son statut (service.EmitNow).
type Sender interface {
	EmitNow(ctx context.Context, payload domain.VeridianEventPayload) (int, error)
}

// Queue : ce que le worker lit et note.
type Queue interface {
	Free(ctx context.Context, ws string) (bool, error)
	Due(ctx context.Context, ws string) ([]Due, error)
	Accepted(ctx context.Context, ws, automationID string, compte int) error
}

// Worker annonce au Hub chaque nouvelle personne intéressée (reponse.interessee). Rien n'est mis en file : le dû se recalcule à
// chaque tour depuis les réponses classées, donc une panne, un redémarrage ou un Hub muet ne perdent rien.
type Worker struct {
	Store      Queue
	Workspaces func(ctx context.Context) ([]string, error)
	Hub        Sender
	Leads      func() bool // deux copies : une seule annonce (fiche 101)
	Log        logger.Logger
	Every      time.Duration
}

// eventNS : espace de noms des identifiants d'événement, pour qu'un même total porte toujours le même.
var eventNS = uuid.NewSHA1(uuid.NameSpaceURL, []byte("https://notifuse.app.veridian.site/evenements/reponse.interessee"))

// Payload construit l'événement. Ni adresse, ni objet, ni texte : le Hub n'en a pas besoin et ne doit pas les garder.
func Payload(ws string, d Due) domain.VeridianEventPayload {
	return domain.VeridianEventPayload{
		EventID:    uuid.NewSHA1(eventNS, []byte(fmt.Sprintf("%s|%s|%d", ws, d.AutomationID, d.Compte))).String(),
		EventType:  domain.EventReplyInterested,
		TenantID:   ws,
		OccurredAt: d.At.UTC(),
		Data:       map[string]interface{}{"automation_id": d.AutomationID, "compte": d.Compte},
	}
}

// Run tourne jusqu'à l'arrêt de l'application.
func (w *Worker) Run(ctx context.Context) {
	every := w.Every
	if every <= 0 {
		every = 30 * time.Second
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

// Pass fait un tour. Un espace en échec n'arrête pas les autres ; ce que le Hub n'a pas accepté repart au tour suivant.
func (w *Worker) Pass(ctx context.Context) {
	wss, err := w.Workspaces(ctx)
	if err != nil {
		w.Log.WithField("error", err.Error()).Error("reponse.interessee : lecture des espaces impossible")
		return
	}
	for _, ws := range wss {
		if ctx.Err() != nil {
			return
		}
		if err := w.workspace(ctx, ws); err != nil {
			w.Log.WithFields(map[string]interface{}{"workspace_id": ws, "error": err.Error()}).Error("reponse.interessee : non annoncée au Hub, nouvel essai au prochain tour")
		}
	}
}

func (w *Worker) workspace(ctx context.Context, ws string) error {
	due, err := w.Store.Due(ctx, ws)
	if err != nil || len(due) == 0 {
		return err
	}
	if free, err := w.Store.Free(ctx, ws); err != nil || !free {
		return err // compte payant : le parcours gratuit ne le regarde plus
	}
	for _, d := range due {
		status, err := w.Hub.EmitNow(ctx, Payload(ws, d))
		if err != nil {
			return fmt.Errorf("séquence %s, total %d, statut %d : %w", d.AutomationID, d.Compte, status, err)
		}
		if err := w.Store.Accepted(ctx, ws, d.AutomationID, d.Compte); err != nil {
			return fmt.Errorf("séquence %s : accepté par le Hub, non noté : %w", d.AutomationID, err)
		}
		w.Log.WithFields(map[string]interface{}{"workspace_id": ws, "automation_id": d.AutomationID, "compte": d.Compte}).Info("reponse.interessee : acceptée par le Hub")
	}
	return nil
}

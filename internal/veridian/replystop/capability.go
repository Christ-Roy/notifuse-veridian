package replystop

import (
	"context"

	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
)

type host interface {
	ReplyService() *service.VeridianReplyService
}

func init() {
	platform.Register(platform.Capability{
		Name: "replystop",
		Wire: func(platform.Host) error { return nil },
		Start: func(ctx context.Context, h platform.Host) error {
			if w := worker(h); w != nil {
				w.Run(ctx)
			}
			return nil
		},
	})
}

// worker rend nil si l'application est assemblée sans base ou sans détection de réponse (tests, démo).
func worker(h platform.Host) *Worker {
	rh, ok := h.(host)
	if !ok || rh.ReplyService() == nil || h.WorkspaceRepository() == nil {
		h.Logger().Warn("Arrêt sur réponse rangée : éteint, dépendances absentes")
		return nil
	}
	return &Worker{WS: h.WorkspaceRepository(), List: h.WorkspaceRepository().List, Recorder: rh.ReplyService(), Leads: h.IsLeader, Log: h.Logger()}
}

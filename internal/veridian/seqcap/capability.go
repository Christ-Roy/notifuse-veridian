package seqcap

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service/queue"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
)

func init() {
	var w *Worker
	platform.Register(platform.Capability{
		Name: "seqcap",
		Wire: func(h platform.Host) error {
			var err error
			w, err = wire(h)
			return err
		},
		Start: func(ctx context.Context, h platform.Host) error {
			if w != nil {
				w.Leads = h.IsLeader
				w.Run(ctx)
			}
			return nil
		},
	})
}

// wire branche la porte et les routes ; rend le worker, ou nil si le canal du Hub est éteint.
func wire(h platform.Host) (*Worker, error) {
	repo := h.WorkspaceRepository()
	if h.DB() == nil || repo == nil {
		h.Logger().Warn("seqcap: capacité inactive, application assemblée sans base")
		return nil, nil
	}
	if h.Mux() == nil || h.AuthService() == nil {
		return nil, fmt.Errorf("seqcap: mux ou authentification absent")
	}
	store := &Store{WS: repo, Plans: repository.NewVeridianPlanRepository(h.DB())}
	queue.SetVeridianSequenceCapChecker(store)
	(&Handler{Auth: h.AuthService(), Store: store, Log: h.Logger()}).RegisterRoutes(h.Mux(), h.RequireAuth())

	hub, ok := h.WebhookEmitter().(Sender)
	if !ok {
		h.Logger().Info("seqcap: canal du Hub non configuré, reponse.interessee éteinte")
		return nil, nil
	}
	return &Worker{Store: store, Hub: hub, Log: h.Logger(), Workspaces: func(ctx context.Context) ([]string, error) { return ids(ctx, repo) }}, nil
}

func ids(ctx context.Context, repo domain.WorkspaceRepository) ([]string, error) {
	l, err := repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(l))
	for _, ws := range l {
		if ws != nil && ws.ID != "" {
			out = append(out, ws.ID)
		}
	}
	return out, nil
}

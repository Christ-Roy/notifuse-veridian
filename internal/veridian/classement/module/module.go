// Package module branche le classement du fournisseur (fiche 106) : le worker qui résout le MX des domaines d'entreprise
// en attente. Importé à blanc par internal/app/veridian_mod_classement.go.
package module

import (
	"context"
	"database/sql"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/classement"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
)

type workspaces struct{ repo domain.WorkspaceRepository }

func (w workspaces) IDs(ctx context.Context) ([]string, error) {
	l, err := w.repo.List(ctx)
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

func (w workspaces) DB(ctx context.Context, id string) (*sql.DB, error) {
	return w.repo.GetConnection(ctx, id)
}

var worker *classement.Worker

func init() {
	platform.Register(platform.Capability{Name: "classement", Wire: wire, Start: start, Stop: stop})
}

func wire(h platform.Host) error {
	if h.WorkspaceRepository() == nil || h.Config() == nil {
		return nil // assemblage de test
	}
	worker = &classement.Worker{WS: workspaces{repo: h.WorkspaceRepository()}, Classifier: domain.NewVeridianMXClassifier(nil), Log: h.Logger()}
	return nil
}

func start(ctx context.Context, h platform.Host) error {
	if worker == nil {
		return nil
	}
	worker.Leads = h.IsLeader
	worker.Run(ctx)
	return nil
}

func stop(context.Context) error { return nil }

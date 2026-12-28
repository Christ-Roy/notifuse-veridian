package adressesmortes

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"

	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/internal/veridian/contactimport"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/internal/veridian/suppression"
)

// Empreintes SHA-256 des jetons d'ODH (jamais les jetons). Absente : le geste correspondant répond 404.
const (
	EnvLecture = "VERIDIAN_ADRESSES_MORTES_LECTURE_SHA256"
	EnvPieges  = "VERIDIAN_ADRESSES_MORTES_PIEGES_SHA256"
)

func init() {
	var w *Worker
	platform.Register(platform.Capability{
		Name: "adressesmortes",
		Wire: func(h platform.Host) error {
			if h.DB() == nil || h.WorkspaceRepository() == nil || h.Mux() == nil {
				h.Logger().Warn("Adresses mortes : éteint, application assemblée sans base")
				return nil
			}
			store := &Store{DB: h.DB()}
			suppression.SetCommon(store)
			contactimport.SetFermeture(func(ctx context.Context, ws string, adresses []string) (map[string]int, error) {
				db, err := h.WorkspaceRepository().GetConnection(ctx, ws)
				if err != nil {
					return nil, err
				}
				return store.Fermer(ctx, db, adresses)
			})
			hd := &Handler{Store: store, JetonLecture: os.Getenv(EnvLecture), JetonPieges: os.Getenv(EnvPieges), Present: presents(h), Log: h.Logger()}
			h.Mux().Handle("/api/veridian/adresses-mortes", hd) // GET et POST ; toute autre méthode : 404, comme le reste
			secret := ""
			if h.Config() != nil {
				secret = h.Config().HubAPISecret
			}
			h.Mux().Handle("POST /api/veridian/admin/adresses-mortes", middleware.VeridianHMACMiddleware(secret)(http.HandlerFunc(hd.Admin)))
			w = &Worker{Store: store, WS: h.WorkspaceRepository(), List: h.WorkspaceRepository().List, Leads: h.IsLeader, Log: h.Logger()}
			return nil
		},
		Start: func(ctx context.Context, _ platform.Host) error {
			if w != nil {
				w.Run(ctx)
			}
			return nil
		},
	})
}

// presents ouvre toutes les bases d'espace pour compter les contacts par domaine.
func presents(h platform.Host) Presence {
	return func(ctx context.Context) (map[string]int, error) {
		wss, err := h.WorkspaceRepository().List(ctx)
		if err != nil {
			return nil, err
		}
		bases := make([]*sql.DB, 0, len(wss))
		for _, ws := range wss {
			db, err := h.WorkspaceRepository().GetConnection(ctx, ws.ID)
			if err != nil {
				return nil, fmt.Errorf("espace %s : %w", ws.ID, err)
			}
			bases = append(bases, db)
		}
		return CompterPresents(ctx, bases)
	}
}

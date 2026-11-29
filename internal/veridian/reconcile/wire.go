package reconcile

import (
	"context"

	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/veridian/bounces"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
)

// Câblage : une capacité enregistrée auprès de la plateforme (L0). Elle pose les trois routes
// /api/veridian/reconcile.{run,report,resolve} (passage à la demande : API, CLI, console) et une
// boucle de fond (102) : un passage horaire par espace, mené par le SEUL exemplaire leader, qui
// applique les seuls écarts à réparation déterministe (auto.go). VERIDIAN_RECONCILE_AUTO=off
// coupe la boucle ; les routes restent.
func init() {
	// svc : construit par Wire, lu par Start. Un seul Service, donc un seul verrou par espace :
	// un passage automatique et un clic « Appliquer » ne se marchent pas dessus.
	var svc *Service
	platform.Register(platform.Capability{
		Name: "reconcile",
		Wire: func(h platform.Host) error {
			// Assemblage de test ou sans base : ce dont dépend la capacité manque, on ne
			// pose aucune route (jamais de panne au démarrage pour un hôte incomplet).
			if h.Mux() == nil || h.AuthService() == nil || h.WorkspaceRepository() == nil {
				return nil
			}
			svc = &Service{
				Auth:  h.AuthService(),
				Conn:  h.WorkspaceRepository(),
				Stats: repository.NewVeridianProspectionStatsRepository(h.WorkspaceRepository()),
				Log:   h.Logger(),
				Pause: confirmPause,
			}
			if ap := bounces.FromHost(h); ap != nil { // jamais un pointeur nil dans l'interface
				svc.Bounces = ap
			}
			(&Handler{Svc: svc, RequireAuth: h.RequireAuth(), Log: h.Logger()}).RegisterRoutes(h.Mux())
			return nil
		},
		Start: func(ctx context.Context, h platform.Host) error {
			if svc == nil || !AutoEnabled() {
				return nil
			}
			plan := AutoPlan{
				Leads: h.IsLeader,
				Spaces: func(ctx context.Context) ([]string, error) {
					list, err := h.WorkspaceRepository().List(ctx)
					if err != nil {
						return nil, err
					}
					ids := make([]string, 0, len(list))
					for _, w := range list {
						if w != nil {
							ids = append(ids, w.ID)
						}
					}
					return ids, nil
				},
				Repair: svc.AutoRepair,
				Log:    h.Logger(),
			}
			plan.Run(ctx)
			return nil
		},
	})
}

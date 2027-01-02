package hubusers

import (
	"fmt"
	"net/http"

	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/internal/veridian/effacement"
	"github.com/Notifuse/notifuse/internal/veridian/hubapi"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
)

func init() {
	platform.Register(platform.Capability{
		Name: "hubusers",
		Wire: func(h platform.Host) error {
			if h.DB() == nil {
				// Assemblage sans base système (tests d'assemblage de l'application) : rien à servir.
				h.Logger().Warn("hubusers: capacité inactive, application assemblée sans base")
				return nil
			}
			if h.Mux() == nil {
				return fmt.Errorf("hubusers: mux absent")
			}
			store := &SQLStore{DB: h.DB()}
			log := h.Logger()
			Mount(h.Mux(), &Handler{Store: store, Local: store, Effaceur: &effacement.Registre{DB: h.DB()}, Audit: func(email string, enabled, changed bool, reason string) {
				log.WithFields(map[string]interface{}{"audit": "acces_local", "email": email, "enabled": enabled,
					"changed": changed, "reason": reason}).Info("hubusers : accès local d'un compte non relié")
			}}, h.Config().HubAPISecret)
			return nil
		},
	})
}

// Mount pose les quatre routes sous HMAC Hub. Sans secret configuré le middleware répond 503.
func Mount(mux *http.ServeMux, h *Handler, hubSecret string) {
	hmac := hubapi.NewGate(nil, nil, middleware.VeridianHMACMiddleware(hubSecret)).AdminOrHMAC()
	mux.Handle("GET /api/hub/users", hmac(http.HandlerFunc(h.List)))
	mux.Handle("POST /api/hub/users/sync", hmac(http.HandlerFunc(h.Sync)))
	mux.Handle("POST /api/hub/users/local-access", hmac(http.HandlerFunc(h.LocalAccess)))
	mux.Handle("GET /api/veridian/membres", hmac(http.HandlerFunc(h.Members)))
}

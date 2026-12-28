// Package module branche la réparation d'une boîte de retour refusée (capacité « boxpassword », fiche 123).
package module

import (
	"github.com/Notifuse/notifuse/internal/veridian/boxpassword"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailapi"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/internal/veridian/standing"
)

func init() {
	platform.Register(platform.Capability{Name: "boxpassword", Wire: wire})
}

func wire(h platform.Host) error {
	if h.DB() == nil || h.Mux() == nil || h.AuthService() == nil || h.WorkspaceRepository() == nil {
		return nil // assemblage de test
	}
	(&boxpassword.Handler{Workspaces: h.WorkspaceRepository(), Dialer: mailbox.NewDialer(), RequireAuth: h.RequireAuth(), Log: h.Logger(),
		Auth: mailapi.DomainAuthorizer{Auth: h.AuthService(), Standing: &standing.Store{DB: h.DB()}}}).RegisterRoutes(h.Mux())
	return nil
}

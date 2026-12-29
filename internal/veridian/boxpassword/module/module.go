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
	if h.DB() == nil || h.Mux() == nil || h.AuthService() == nil || h.WorkspaceRepository() == nil || h.Config() == nil {
		return nil // assemblage de test
	}
	handler := &boxpassword.Handler{Workspaces: h.WorkspaceRepository(), Dialer: mailbox.NewDialer(), RequireAuth: h.RequireAuth(), Log: h.Logger(),
		Trials: boxpassword.Store{DB: h.WorkspaceRepository().GetConnection}, Secret: h.Config().Security.SecretKey,
		Auth: mailapi.DomainAuthorizer{Auth: h.AuthService(), Standing: &standing.Store{DB: h.DB()}}}
	handler.RegisterRoutes(h.Mux())
	mailbox.SetRefusedHandler(handler.OnRefused)
	if poller := h.IMAPPoller(); poller != nil {
		poller.RegisterBoxGate(boxpassword.Pace{DB: h.WorkspaceRepository().GetConnection, Secret: h.Config().Security.SecretKey, Log: h.Logger()})
	}
	return nil
}

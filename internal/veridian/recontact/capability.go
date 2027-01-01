package recontact

import (
	"net/http"

	"github.com/Notifuse/notifuse/internal/veridian/platform"
)

// Capacité « Recontacter » (fiche 132) : la route de levée. Aucun worker : rien ne part sans une personne.
func init() {
	platform.Register(platform.Capability{Name: "recontact", Wire: wire})
}

func wire(h platform.Host) error {
	repo := h.WorkspaceRepository()
	if repo == nil || h.Logger() == nil || h.Mux() == nil {
		return nil // assemblage de test
	}
	a := &api{repo: repo, auth: h.AuthService(), logger: h.Logger()}
	h.Mux().Handle("POST /api/veridian/contacts.lever", h.RequireAuth()(http.HandlerFunc(a.lever)))
	return nil
}

package recontact

import (
	"net/http"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailapi"
	mailboxmodule "github.com/Notifuse/notifuse/internal/veridian/mailbox/module"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/internal/veridian/standing"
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
	requireAuth := h.RequireAuth()
	h.Mux().Handle("POST /api/veridian/contacts.lever", requireAuth(http.HandlerFunc(a.lever)))

	box := mailboxmodule.NewStore(repo)
	l := &listeAPI{api: a, box: box,
		authz: mailapi.DomainAuthorizer{Auth: h.AuthService(), Standing: &standing.Store{DB: h.DB()}}}
	h.Mux().Handle("GET /api/veridian/contacts.aRecontacter", requireAuth(http.HandlerFunc(l.liste)))
	h.Mux().Handle("GET /api/veridian/contacts.aRecontacter.compte", requireAuth(http.HandlerFunc(l.compte)))
	h.Mux().Handle("POST /api/veridian/contacts.recontacter", requireAuth(http.HandlerFunc(l.poser)))
	return nil
}

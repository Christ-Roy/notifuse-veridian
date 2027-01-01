package recontact

import (
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailapi"
	mailboxmodule "github.com/Notifuse/notifuse/internal/veridian/mailbox/module"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/internal/veridian/standing"
)

// Capacité « Recontacter » (fiche 132) : les routes. Aucun worker : rien ne part sans une personne.
func init() {
	platform.Register(platform.Capability{Name: "recontact", Wire: wire})
}

func wire(h platform.Host) error {
	repo := h.WorkspaceRepository()
	if repo == nil || h.Logger() == nil || h.Mux() == nil {
		return nil // assemblage de test
	}
	Enregistrer(h.Mux(), Deps{
		Repo:   repo,
		Membre: h.AuthService(),
		Authz:  mailapi.DomainAuthorizer{Auth: h.AuthService(), Standing: &standing.Store{DB: h.DB()}},
		Box:    mailboxmodule.NewStore(repo),
		Log:    h.Logger(),
		Garde:  h.RequireAuth(),
	})
	return nil
}

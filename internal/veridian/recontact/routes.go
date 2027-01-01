package recontact

import (
	"context"
	"net/http"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailapi"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// membre : l'identité d'un appelant dans un espace (service.AuthService la satisfait).
type membre interface {
	AuthenticateUserForWorkspace(ctx context.Context, workspaceID string) (context.Context, *domain.User, *domain.UserWorkspace, error)
}

// Deps : ce que les routes « Recontacter » consomment. Garde : le middleware d'authentification (RequireAuth en
// production ; un passe-plat dans les essais, qui fournissent l'identité par Membre).
type Deps struct {
	Repo    domain.WorkspaceRepository
	Membre  membre
	Authz   mailapi.Authorizer
	Box     Ouvreur
	Log     logger.Logger
	Garde   func(http.Handler) http.Handler
	Horloge func() time.Time
}

// Enregistrer pose les routes « Recontacter » sur le mux. Les méthodes sont explicites : une méthode fausse reçoit 405.
func Enregistrer(mux *http.ServeMux, d Deps) {
	horloge := d.Horloge
	if horloge == nil {
		horloge = func() time.Time { return time.Now().UTC() }
	}
	a := &api{repo: d.Repo, auth: d.Membre, authz: d.Authz, logger: d.Log, horloge: horloge}
	l := &listeAPI{api: a, box: d.Box}
	garde := d.Garde
	if garde == nil {
		garde = func(h http.Handler) http.Handler { return h }
	}
	mux.Handle("POST /api/veridian/contacts.lever", garde(http.HandlerFunc(a.lever)))
	mux.Handle("GET /api/veridian/contacts.aRecontacter", garde(http.HandlerFunc(l.liste)))
	mux.Handle("GET /api/veridian/contacts.aRecontacter.compte", garde(http.HandlerFunc(l.compte)))
	mux.Handle("POST /api/veridian/contacts.recontacter", garde(http.HandlerFunc(l.poser)))
}

// JourDeLEspace : le jour calendaire courant dans le fuseau de l'espace (UTC si le fuseau est vide ou invalide), rendu
// comme date UTC à minuit, pour la comparaison avec les dates posées.
func JourDeLEspace(maintenant time.Time, fuseau string) time.Time {
	loc, err := time.LoadLocation(fuseau)
	if fuseau == "" || err != nil {
		loc = time.UTC
	}
	local := maintenant.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

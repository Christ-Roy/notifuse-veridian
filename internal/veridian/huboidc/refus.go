package huboidc

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Une connexion par le Hub qui n'aboutit pas (02/01/2027). Trois semaines d'échecs n'ont été vues par personne : la seule trace était une ligne sans
// nom. Chaque échec écrit maintenant UNE ligne de même forme, avec la raison, les espaces gênés et la personne par son identifiant du Hub, jamais
// une adresse. all-cron/notifuse/connexions-hub la lit et alerte.

// EventFailed : le repère de cette ligne. La tâche planifiée le cherche tel quel.
const EventFailed = "connexion_hub_echec"

// Raisons d'un échec.
const (
	ReasonNoAccount    = "sans_compte"    // personne du Hub sans compte Mail : normal, pas une panne
	ReasonUnproven     = "non_prouvee"    // le Hub n'atteste pas l'adresse : jamais de rattachement
	ReasonDeleted      = "supprime"       // le compte de cette adresse est supprimé
	ReasonOtherPerson  = "autre_personne" // le compte de cette adresse est relié à une autre personne du Hub
	ReasonAmbiguous    = "ambigu"         // deux comptes ne diffèrent que par la casse de l'adresse
	ReasonTechnicalErr = "panne"          // base, session ou échange avec le Hub
)

var refusalPages = map[string]string{
	ReasonNoAccount:   "Aucun compte Mail n'est relié à ce compte Veridian. Contactez l'administrateur de votre espace.",
	ReasonUnproven:    "Votre adresse n'est pas encore confirmée dans votre compte Veridian. Ouvrez votre tableau de bord Veridian, cliquez sur « Recevoir le lien », puis revenez ici.",
	ReasonDeleted:     "Le compte Mail de cette adresse a été supprimé. Contactez l'administrateur de votre espace.",
	ReasonOtherPerson: "Le compte Mail de cette adresse est relié à un autre compte Veridian. Contactez l'administrateur de votre espace.",
	ReasonAmbiguous:   "Plusieurs comptes Mail portent cette adresse. Contactez l'administrateur de votre espace : rien n'a été modifié.",
}

// Refusal : connexion refusée en connaissance de cause. Rien n'a été écrit.
type Refusal struct {
	Reason  string
	UserIDs []string // comptes Mail concernés
}

func (r *Refusal) Error() string { return "huboidc: connexion refusée : " + r.Reason }

// failed répond à la personne et écrit la ligne de l'échec. hubUserID vide : la personne n'est pas encore connue.
func (h *Handlers) failed(w http.ResponseWriter, r *http.Request, hubUserID string, err error) {
	var refusal *Refusal
	if errors.As(err, &refusal) {
		link := ""
		if refusal.Reason == ReasonUnproven {
			link = h.hubDashboard()
		}
		writePageWithLink(w, http.StatusForbidden, refusalPages[refusal.Reason], link)
	} else {
		refusal = &Refusal{Reason: ReasonTechnicalErr}
		writePage(w, http.StatusInternalServerError, "La connexion a échoué côté Mail. Réessayez dans un instant.")
	}
	h.logFailed(r.Context(), hubUserID, refusal, err)
}

// hubDashboard : le tableau de bord du Hub, où se confirme une adresse. Vide si l'émetteur n'est pas lisible.
func (h *Handlers) hubDashboard() string {
	u, err := url.Parse(h.P.cfg.Issuer)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + "/dashboard"
}

func (h *Handlers) logFailed(ctx context.Context, hubUserID string, refusal *Refusal, err error) {
	if h.Log == nil {
		return
	}
	spaces := ""
	if len(refusal.UserIDs) > 0 {
		lire, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second) // la personne peut déjà être partie
		defer stop()
		if l, e := h.Accounts.Workspaces(lire, refusal.UserIDs); e != nil {
			spaces = "illisible"
		} else {
			spaces = strings.Join(l, ",")
		}
	}
	l := h.Log.WithField("event", EventFailed).WithField("raison", refusal.Reason).WithField("espaces", spaces).WithField("hub_user_id", hubUserID)
	if refusal.Reason == ReasonTechnicalErr {
		l = l.WithField("error", err.Error())
	}
	l.Warn("huboidc: connexion par le Hub non aboutie")
}

package organisation

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/activite/activitesql"
	"github.com/Notifuse/notifuse/internal/veridian/evenementshub"
)

const (
	hubSubscriptionID   = activitesql.SubscriptionID // son secret signe aussi les lots d'activité (§5.25)
	hubSubscriptionName = "Veridian Hub"
	hubEventsPath       = "/api/evenements/notifuse"
	defaultHubURL       = "https://app.veridian.site"
	eventMessage        = "message.received"
)

// subscriptionURL : l'adresse du Hub, jamais celle d'un appelant.
func (h *Handler) subscriptionURL() string { return HubEventsURL(h.HubURL) }

// HubEventsURL : l'adresse du canal d'événements du Hub pour une base configurée (HUB_BASE_URL, défaut app.veridian.site). Les lots
// d'activité partent à cette adresse + "/lot" (internal/veridian/activite), et seulement si l'abonnement pointe cette adresse.
func HubEventsURL(hubBase string) string {
	base := strings.TrimRight(strings.TrimSpace(hubBase), "/")
	if base == "" {
		base = defaultHubURL
	}
	return base + hubEventsPath
}

func (h *Handler) findSubscription(ctx context.Context, ws string) (*domain.WebhookSubscription, error) {
	subs, err := h.Subs.List(ctx, ws)
	if err != nil {
		return nil, err
	}
	for _, s := range subs {
		if s.ID == hubSubscriptionID {
			return s, nil
		}
	}
	return nil, nil
}

// Subscription : POST /api/hub/evenements/abonnement { hub_tenant_id, actif }. Rejouable. Allumé : l'abonnement message.received vers le Hub
// existe, actif, à son adresse ; le secret Standard Webhooks n'est rendu qu'au Hub (signé, no-store). Éteint : il est retiré, rien n'est rejoué.
func (h *Handler) Subscription(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HubTenantID string   `json:"hub_tenant_id"`
		Active      *bool    `json:"actif"`
		Events      []string `json:"evenements"` // facultatif ; absent = message.received seul (fiche 129)
	}
	if !decode(w, r, &req) {
		return
	}
	if req.HubTenantID == "" || req.Active == nil {
		refuse(w, http.StatusBadRequest, "invalid_payload", "hub_tenant_id et actif requis")
		return
	}
	ctx := r.Context()
	ws, err := h.Store.WorkspaceOf(ctx, req.HubTenantID)
	if err != nil {
		h.fail(w, err, "abonnement")
		return
	}
	sub, err := h.findSubscription(ctx, ws)
	if err != nil {
		h.fail(w, err, "abonnement")
		return
	}
	if !*req.Active {
		if sub != nil {
			if err := h.Subs.Delete(ctx, ws, sub.ID); err != nil {
				h.fail(w, err, "abonnement")
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"workspace_id": ws, "actif": false})
		return
	}
	if !validEvents(req.Events) {
		refuse(w, http.StatusBadRequest, "invalid_payload", "evenements : message.received requis, message.classified facultatif, rien d'autre")
		return
	}
	var actuels []string
	if sub != nil {
		actuels = sub.Settings.EventTypes
	}
	want := domain.WebhookSubscriptionSettings{EventTypes: eventsVoulus(req.Events, sub != nil, actuels)}
	if sub == nil {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			h.fail(w, err, "secret")
			return
		}
		sub = &domain.WebhookSubscription{ID: hubSubscriptionID, Name: hubSubscriptionName, URL: h.subscriptionURL(),
			Secret: "whsec_" + base64.StdEncoding.EncodeToString(key), Settings: want, Enabled: true}
		err = h.Subs.Create(ctx, ws, sub)
	} else if !sub.Enabled || sub.URL != h.subscriptionURL() || !sameEvents(sub.Settings.EventTypes, want.EventTypes) {
		sub.Enabled, sub.URL, sub.Settings = true, h.subscriptionURL(), want // un propriétaire a pu le modifier à l'écran
		err = h.Subs.Update(ctx, ws, sub)
	}
	if err != nil {
		h.fail(w, err, "abonnement")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspace_id": ws, "actif": true, "subscription_id": sub.ID, "url": sub.URL, "events": sub.Settings.EventTypes, "secret": sub.Secret})
}

// validEvents : nil (champ absent) ou une liste qui contient message.received, et rien d'autre que les deux événements connus.
func validEvents(ev []string) bool {
	if ev == nil {
		return true
	}
	seen := map[string]bool{}
	for _, e := range ev {
		if e != eventMessage && e != evenementshub.EventClassified {
			return false
		}
		seen[e] = true
	}
	return seen[eventMessage]
}

// eventsVoulus : la liste que l'abonnement doit porter après l'appel (fiche 129). Champ présent : la liste demandée (validée).
// Champ absent : un abonnement EXISTANT garde sa liste (le Hub rejoue l'appel sans le champ : ne rien éteindre en silence) ;
// à la création seulement, message.received seul. Éteindre message.classified = envoyer explicitement ["message.received"].
func eventsVoulus(demande []string, existe bool, actuels []string) []string {
	if demande != nil {
		return demande
	}
	if existe && len(actuels) > 0 && validEvents(actuels) { // une liste modifiée à l'écran avec un événement inconnu repart de message.received
		return actuels
	}
	return []string{eventMessage}
}

// sameEvents compare deux listes d'événements sans tenir compte de l'ordre ni des doublons.
func sameEvents(a, b []string) bool {
	sa, sb := map[string]bool{}, map[string]bool{}
	for _, e := range a {
		sa[e] = true
	}
	for _, e := range b {
		sb[e] = true
	}
	if len(sa) != len(sb) {
		return false
	}
	for e := range sa {
		if !sb[e] {
			return false
		}
	}
	return true
}

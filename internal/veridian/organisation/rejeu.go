package organisation

import (
	"errors"
	"net/http"

	"github.com/Notifuse/notifuse/internal/veridian/evenementshub"
)

// Replay : POST /api/veridian/admin/evenements/rejeu { hub_tenant_id, message_id } (AdminOrHMAC). Rejoue UN message reçu vers
// l'abonnement du Hub seulement : une livraison neuve de message.received, construite par la même fonction que le déclencheur
// (fiche 129). Refus nommés : message_inconnu (404), message_sortant, copie, abonnement_hub_eteint (409).
func (h *Handler) Replay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HubTenantID string `json:"hub_tenant_id"`
		MessageID   string `json:"message_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.HubTenantID == "" || req.MessageID == "" {
		refuse(w, http.StatusBadRequest, "invalid_payload", "hub_tenant_id et message_id requis")
		return
	}
	ctx := r.Context()
	ws, err := h.Store.WorkspaceOf(ctx, req.HubTenantID)
	if err != nil {
		h.fail(w, err, "rejeu")
		return
	}
	db, err := h.DBOf(ctx, ws)
	if err != nil {
		h.fail(w, err, "rejeu")
		return
	}
	id, err := evenementshub.Replay(ctx, db, hubSubscriptionID, req.MessageID)
	switch {
	case errors.Is(err, evenementshub.ErrUnknownMessage):
		refuse(w, http.StatusNotFound, "message_inconnu", "aucun message de cet identifiant dans l'espace")
	case errors.Is(err, evenementshub.ErrNotIncoming):
		refuse(w, http.StatusConflict, "message_sortant", "seul un message reçu se rejoue")
	case errors.Is(err, evenementshub.ErrCopy):
		refuse(w, http.StatusConflict, "copie", "une copie ne se rejoue pas : rejouer l'original")
	case errors.Is(err, evenementshub.ErrHubOff):
		refuse(w, http.StatusConflict, "abonnement_hub_eteint", "l'abonnement du Hub n'existe pas, est éteint ou ne demande pas message.received")
	case err != nil:
		h.fail(w, err, "rejeu")
	default:
		writeJSON(w, http.StatusOK, map[string]any{"workspace_id": ws, "message_id": req.MessageID, "event": evenementshub.EventReceived, "delivery_id": id})
	}
}

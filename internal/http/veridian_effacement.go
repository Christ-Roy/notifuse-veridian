package http

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/effacement"
)

// veridianEffaceur : ce que le service sait faire du signal d'effacement du Hub (fiche 139).
type veridianEffaceur interface {
	EffacerEspace(ctx context.Context, ws string, s effacement.Signal) error
	SupprimerDiffere(ctx context.Context, ws string, s effacement.Signal) (*domain.SoftDeleteResponse, error)
}

// signalEffacement sert DELETE /api/tenants/<espace> quand le corps porte un signal (contrat §5.8.7). false : corps vide, la suite d'avant s'applique.
// `deleted: true` n'est écrit que pour ce qui est fait. Un effacement inachevé ne rend jamais 200 : le Hub garde le retrait et rappelle.
func (h *VeridianHandler) signalEffacement(w http.ResponseWriter, r *http.Request, ws string) (servi bool) {
	corps, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<14))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "corps_illisible"})
		return true
	}
	s, present, err := effacement.Lire(corps)
	if !present {
		return false
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cause_effacement_inconnu"})
		return true
	}
	e, ok := h.service.(veridianEffaceur)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "effacement_indisponible"})
		return true
	}
	champs := map[string]interface{}{"event": "signal_effacement", "tenant_id": ws, "cause": s.Cause, "hub_user_id": s.HubUserID}
	refus := func(code int, motif string) {
		champs["refus"] = motif
		h.logger.WithFields(champs).Warn("Effacement refusé")
		writeJSON(w, code, map[string]string{"error": motif})
	}
	if !s.Immediat() {
		resp, err := e.SupprimerDiffere(r.Context(), ws, s)
		if err != nil {
			if isNotFoundErr(err) {
				refus(http.StatusNotFound, ErrCodeTenantNotFound)
				return true
			}
			h.logError("suppression_differee", err, champs)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": ErrCodeInternalError})
			return true
		}
		h.oublierPlan(ws)
		writeJSON(w, http.StatusOK, map[string]interface{}{"tenant_id": ws, "deleted": true, "deleted_at": resp.DeletedAt, "purge_eligible_at": resp.PurgeEligibleAt})
		return true
	}
	// L'effacement va à son terme même si l'appelant raccroche : à moitié fait, il faudrait le rejouer.
	ctx, fin := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
	defer fin()
	err = e.EffacerEspace(ctx, ws, s)
	h.oublierPlan(ws)
	switch {
	case err == nil:
		h.logger.WithFields(champs).Info("Espace effacé à la demande du Hub")
		writeJSON(w, http.StatusOK, map[string]interface{}{"tenant_id": ws, "deleted": true, "efface_le": time.Now().UTC().Truncate(time.Second)})
	case errors.Is(err, effacement.ErrAbsent):
		refus(http.StatusNotFound, ErrCodeTenantNotFound)
	case errors.Is(err, effacement.ErrEnCours):
		w.Header().Set("Retry-After", "120")
		writeJSON(w, http.StatusAccepted, map[string]interface{}{"tenant_id": ws, "deleted": false, "etat": "effacement_en_cours"})
	case errors.Is(err, effacement.ErrCouple):
		refus(http.StatusBadRequest, "cause_effacement_inconnu")
	case errors.Is(err, effacement.ErrPartage):
		refus(http.StatusConflict, "espace_partage")
	case errors.Is(err, effacement.ErrCompteReel):
		refus(http.StatusConflict, "compte_reel")
	case errors.Is(err, effacement.ErrProtege):
		refus(http.StatusConflict, "espace_protege")
	default:
		h.logError("effacement_immediat", err, champs)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "effacement_incomplet"})
	}
	return true
}

func (h *VeridianHandler) oublierPlan(ws string) {
	if h.paywallCache != nil {
		h.paywallCache.Invalidate(ws)
	}
}

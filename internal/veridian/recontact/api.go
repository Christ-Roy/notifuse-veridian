package recontact

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Route de levée : POST /api/veridian/contacts.lever. Administrateur de l'espace, confirmation obligatoire, jamais une
// clé d'API. Refus stables : 409 avec code opposition_active ou pas_de_reponse.
type api struct {
	repo   domain.WorkspaceRepository
	auth   *service.AuthService
	logger logger.Logger
}

type leverRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Email       string `json:"email"`
	Confirme    bool   `json:"confirme"`
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "error": msg})
}

func (a *api) lever(w http.ResponseWriter, r *http.Request) {
	var req leverRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "corps_invalide", "corps invalide")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if req.WorkspaceID == "" || email == "" {
		writeErr(w, http.StatusBadRequest, "parametres", "workspace_id et email requis")
		return
	}
	if !req.Confirme {
		writeErr(w, http.StatusBadRequest, "confirmation", "confirmation requise : confirme=true")
		return
	}
	ctx, user, uw, err := a.auth.AuthenticateUserForWorkspace(r.Context(), req.WorkspaceID)
	if err != nil {
		writeErr(w, http.StatusForbidden, "acces", "Forbidden: not a member of this workspace")
		return
	}
	if user.Type == domain.UserTypeAPIKey {
		writeErr(w, http.StatusForbidden, "cle_api", "une clé d'API ne lève pas un blocage")
		return
	}
	if !uw.VeridianAdministers() {
		writeErr(w, http.StatusForbidden, "droit", "seul un administrateur de l'espace lève un blocage")
		return
	}
	db, err := a.repo.GetConnection(ctx, req.WorkspaceID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "espace", "espace indisponible")
		return
	}
	err = Lever(ctx, db, email, user.Email, time.Now().UTC())
	switch {
	case errors.Is(err, ErrOpposee):
		writeErr(w, http.StatusConflict, "opposition_active", "cette personne a demandé à ne plus être contactée : la levée est refusée")
		return
	case errors.Is(err, ErrPasDeReponse):
		writeErr(w, http.StatusConflict, "pas_de_reponse", "aucune réponse enregistrée pour cette personne")
		return
	case err != nil:
		a.logger.WithField("error", err.Error()).Error("Levée : écriture impossible")
		writeErr(w, http.StatusInternalServerError, "ecriture", "levée impossible")
		return
	}
	a.logger.WithField("workspace_id", req.WorkspaceID).Info("Levée : blocage levé pour la réponse vue")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"levee": true, "par": user.Email})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

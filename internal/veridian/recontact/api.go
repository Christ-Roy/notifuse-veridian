package recontact

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailapi"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Levée (fiche 132) : POST /api/veridian/contacts.lever. Le droit seul compte : automations:write, pour une personne,
// une IA ou une clé d'API (décision du 01/01/2027 : Mail se pilote d'abord par IA). Lever permet à une séquence d'écrire,
// d'où ce droit et non l'administration. Le refus 409 opposition_active reste absolu.
type api struct {
	repo    domain.WorkspaceRepository
	auth    membre
	authz   mailapi.Authorizer
	logger  logger.Logger
	horloge func() time.Time
}

type leverRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Email       string `json:"email"`
	Confirme    bool   `json:"confirme"` // facultatif, ignoré
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "error": msg})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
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
	ctx, user, _, err := a.auth.AuthenticateUserForWorkspace(r.Context(), req.WorkspaceID)
	if err != nil || user == nil {
		writeErr(w, http.StatusForbidden, "acces", "Forbidden: not a member of this workspace")
		return
	}
	if _, _, err := a.authz.Authorize(ctx, req.WorkspaceID, domain.PermissionResourceAutomations, domain.PermissionTypeWrite); err != nil {
		writeErr(w, http.StatusForbidden, "droit", "droit d'écriture sur les automations requis")
		return
	}
	db, err := a.repo.GetConnection(ctx, req.WorkspaceID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "espace", "espace indisponible")
		return
	}
	genre := GenreDe(user)
	err = Lever(ctx, db, email, user.Email, genre, a.horloge())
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
	writeJSON(w, map[string]any{"levee": true, "par": user.Email, "par_genre": genre})
}

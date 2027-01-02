// Package espacesuppr : supprimer un espace depuis Mail fait exactement ce que fait une suppression au Hub (02/01/2027, fiche 135). L'espace est
// marqué, ses envois s'arrêtent, ses données restent, et il se restaure. L'effacement définitif est à la purge (motif obligatoire, échéance).
//
// « POST /chemin » est plus précis que « /chemin » pour ServeMux : ce gestionnaire gagne, le fichier amont n'est pas touché. Les effacements internes
// (purge, ménage des essais) appellent le service, pas la route : ils ne changent pas.
package espacesuppr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Route : la route amont remplacée pour POST.
const Route = "/api/workspaces.delete"

// ErrSansPlan : l'espace n'a pas de ligne de plan, rien ne peut porter la marque. Refus, jamais un repli sur l'effacement.
var ErrSansPlan = errors.New("espace sans plan : suppression impossible")

// Auth dit qui appelle, et sa place dans l'espace.
type Auth interface {
	AuthenticateUserForWorkspace(ctx context.Context, workspaceID string) (context.Context, *domain.User, *domain.UserWorkspace, error)
}

// Suppression marque l'espace supprimé et rend la date avant laquelle rien ne s'efface. Déjà supprimé : la date d'origine.
type Suppression interface {
	SoftDeleteByOwner(ctx context.Context, workspaceID, hubUserID string) (time.Time, error)
}

// Handler : POST /api/workspaces.delete.
type Handler struct {
	Auth Auth
	Svc  Suppression
	Log  logger.Logger
	// Oublier vide ce que cette copie garde en mémoire de l'espace (60 s) : il se ferme tout de suite ici, au plus une minute ailleurs.
	Oublier func(workspaceID string)
}

// Mount branche le gestionnaire derrière l'authentification ordinaire.
func (h *Handler) Mount(mux *http.ServeMux, requireAuth func(http.Handler) http.Handler) {
	mux.Handle("POST "+Route, requireAuth(h))
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req domain.DeleteWorkspaceRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		answer(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
		return
	}
	if err := req.Validate(); err != nil {
		answer(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	ctx, user, uw, err := h.Auth.AuthenticateUserForWorkspace(r.Context(), req.ID)
	if err != nil || user == nil || uw == nil {
		answer(w, http.StatusForbidden, map[string]any{"error": "access to this workspace is refused"})
		return
	}
	if uw.Role != "owner" || user.Type == domain.UserTypeAPIKey {
		answer(w, http.StatusForbidden, map[string]any{"error": "user is not an owner of the workspace"})
		return
	}
	hubUserID := ""
	if user.HubUserID != nil {
		hubUserID = *user.HubUserID
	}
	until, err := h.Svc.SoftDeleteByOwner(ctx, req.ID, hubUserID)
	if err != nil {
		if h.Log != nil {
			h.Log.WithField("workspace_id", req.ID).WithField("error", err.Error()).Error("espacesuppr: suppression non faite")
		}
		if errors.Is(err, ErrSansPlan) {
			answer(w, http.StatusConflict, map[string]any{"error": "this workspace cannot be deleted from here; nothing was changed"})
			return
		}
		answer(w, http.StatusInternalServerError, map[string]any{"error": "Failed to delete workspace"})
		return
	}
	if h.Oublier != nil {
		h.Oublier(req.ID)
	}
	if h.Log != nil {
		h.Log.WithFields(map[string]interface{}{"audit": "espace_supprime", "workspace_id": req.ID, "user_id": user.ID}).Info("espace supprimé depuis Mail, restaurable")
	}
	answer(w, http.StatusOK, map[string]any{"status": "success", "restorable": true, "kept_until_at_least": until.UTC().Format(time.RFC3339)})
}

func answer(w http.ResponseWriter, status int, body map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

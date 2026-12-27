package seqcap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
	httpHandler "github.com/Notifuse/notifuse/internal/http"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Authenticator est la part de domain.AuthService dont le module a besoin.
type Authenticator interface {
	AuthenticateUserForWorkspace(ctx context.Context, workspaceID string) (context.Context, *domain.User, *domain.UserWorkspace, error)
}

// Settings : lecture et écriture du réglage.
type Settings interface {
	Get(ctx context.Context, ws, automationID string) (*Setting, error)
	Set(ctx context.Context, ws, automationID string, n int, by string) error
}

// Handler sert les deux routes du réglage.
type Handler struct {
	Auth  Authenticator
	Store Settings
	Log   logger.Logger
}

// RegisterRoutes monte les routes, authentifiées, sur le mux.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, auth func(http.Handler) http.Handler) {
	mux.Handle("GET /api/veridian/automations.dailyCap", auth(http.HandlerFunc(h.get)))
	mux.Handle("POST /api/veridian/automations.setDailyCap", auth(http.HandlerFunc(h.set)))
}

// authorize : membre de l'espace, avec le droit voulu sur les séquences. false : réponse déjà écrite.
func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, ws, automationID string, kind domain.PermissionType) (context.Context, *domain.User, bool) {
	if ws == "" || automationID == "" {
		httpHandler.WriteJSONError(w, "workspace_id et automation_id sont requis", http.StatusBadRequest)
		return nil, nil, false
	}
	ctx, user, member, err := h.Auth.AuthenticateUserForWorkspace(r.Context(), ws)
	if err == nil && !member.HasPermission(domain.PermissionResourceAutomations, kind) {
		err = domain.NewPermissionError(domain.PermissionResourceAutomations, kind, fmt.Sprintf("Insufficient permissions: %s access to automations required", kind))
	}
	if err != nil {
		h.fail(w, err)
		return nil, nil, false
	}
	return ctx, user, true
}

func (h *Handler) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		httpHandler.WriteJSONError(w, err.Error(), http.StatusNotFound)
		return
	}
	h.Log.WithField("error", err.Error()).Warn("Plafond de séquence : requête refusée ou en échec")
	httpHandler.WriteAuthAwareError(w, err, "plafond de la séquence : échec", http.StatusInternalServerError)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	ws, id := strings.TrimSpace(r.URL.Query().Get("workspace_id")), strings.TrimSpace(r.URL.Query().Get("automation_id"))
	ctx, _, ok := h.authorize(w, r, ws, id, domain.PermissionTypeRead)
	if !ok {
		return
	}
	h.reply(ctx, w, ws, id)
}

func (h *Handler) set(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID  string          `json:"workspace_id"`
		AutomationID string          `json:"automation_id"`
		DailyCap     json.RawMessage `json:"daily_cap"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		httpHandler.WriteJSONError(w, "corps JSON invalide", http.StatusBadRequest)
		return
	}
	ws, id := strings.TrimSpace(in.WorkspaceID), strings.TrimSpace(in.AutomationID)
	ctx, user, ok := h.authorize(w, r, ws, id, domain.PermissionTypeWrite)
	if !ok {
		return
	}
	n, err := parseCap(in.DailyCap)
	if err != nil {
		httpHandler.WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	by := ""
	if user != nil {
		by = user.Email
	}
	if err := h.Store.Set(ctx, ws, id, n, by); err != nil {
		h.fail(w, err)
		return
	}
	h.reply(ctx, w, ws, id)
}

// parseCap : 1 à MaxCap ; null ou 0 retire. Un champ oublié est une erreur, jamais un retrait.
func parseCap(raw json.RawMessage) (int, error) {
	if len(raw) == 0 {
		return 0, fmt.Errorf("daily_cap est requis (1 à %d, ou null pour le retirer)", MaxCap)
	}
	if string(raw) == "null" {
		return 0, nil
	}
	var n int
	if err := json.Unmarshal(raw, &n); err != nil || n < 0 || n > MaxCap {
		return 0, fmt.Errorf("daily_cap doit être un entier de 1 à %d, ou null pour le retirer", MaxCap)
	}
	return n, nil
}

func (h *Handler) reply(ctx context.Context, w http.ResponseWriter, ws, id string) {
	s, err := h.Store.Get(ctx, ws, id)
	if err != nil {
		h.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(s)
}

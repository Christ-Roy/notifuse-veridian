// Package boxpassword répare en un geste une boîte de retour que son serveur refuse alors que l'envoi marche sur le même compte : il
// essaie UNE fois de la lire avec le mot de passe d'envoi déjà enregistré et ne l'enregistre que si le serveur l'accepte (fiche 123).
//
// Réservé à l'administrateur de l'espace : c'est un secret enregistré pour un usage qui sert à un autre. L'hôte de lecture doit être
// celui du même fournisseur, sinon l'essai enverrait le mot de passe d'envoi à un serveur choisi par quelqu'un d'autre. Jamais
// automatique : la décision reste au client (question posée à Robert le 28/12/2026).
package boxpassword

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailapi"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Route : POST {workspace_id, integration_id} où integration_id est la BOÎTE (intégration IMAP).
const Route = "/api/veridian/emailProfiles.useSendingPassword"

const (
	dialBudget = 25 * time.Second
	cooldown   = time.Minute // un essai par boîte et par minute : Google bloque un compte trop souvent refusé
)

// Workspaces : ce que le module demande au dépôt des espaces.
type Workspaces interface {
	GetByID(ctx context.Context, id string) (*domain.Workspace, error)
	Update(ctx context.Context, workspace *domain.Workspace) error
}

// Handler sert la route.
type Handler struct {
	Workspaces  Workspaces
	Dialer      mailbox.Dialer
	Auth        mailapi.Authorizer
	RequireAuth func(http.Handler) http.Handler
	Log         logger.Logger
	Now         func() time.Time

	mu    sync.Mutex
	tried map[string]time.Time
}

// RegisterRoutes branche la route.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/veridian/emailProfiles.useSendingPassword", h.RequireAuth(http.HandlerFunc(h.handle)))
}

type refusal struct {
	status    int
	code, msg string
}

func (r *refusal) Error() string { return r.code }

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now().UTC()
}

func (h *Handler) allow(key string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	if h.tried == nil {
		h.tried = map[string]time.Time{}
	}
	for k, at := range h.tried {
		if now.Sub(at) >= cooldown {
			delete(h.tried, k)
		}
	}
	if _, busy := h.tried[key]; busy {
		return false
	}
	h.tried[key] = now
	return true
}

func find(w *domain.Workspace, boxID string) (box, twin *domain.Integration, err error) {
	box = w.GetIntegrationByID(boxID)
	if box == nil || box.Type != domain.IntegrationTypeIMAP || box.IMAPSettings == nil {
		return nil, nil, &refusal{http.StatusNotFound, "not_found", "return inbox not found"}
	}
	twin, differs := w.VeridianSendingTwin(box)
	if twin == nil {
		return nil, nil, &refusal{http.StatusConflict, "no_sending_twin", "no sending profile uses the same account at the same provider"}
	}
	if !differs {
		return nil, nil, &refusal{http.StatusConflict, "same_password", "this inbox already uses the sending password"}
	}
	return box, twin, nil
}

// Repair essaie, puis enregistre. Rien n'est écrit si le serveur refuse ou ne répond pas.
func (h *Handler) Repair(ctx context.Context, ws, boxID string) error {
	w, err := h.Workspaces.GetByID(ctx, ws)
	if err != nil {
		return err
	}
	box, twin, err := find(w, boxID)
	if err != nil {
		return err
	}
	if !h.allow(ws + "|" + boxID) {
		return &refusal{http.StatusTooManyRequests, "too_soon", "one attempt per minute for this inbox"}
	}
	password := twin.EmailProvider.SMTP.Password
	trial := *box.IMAPSettings
	trial.Password = password
	dialCtx, stop := context.WithTimeout(ctx, dialBudget)
	defer stop()
	sess, err := h.Dialer.Dial(dialCtx, &trial)
	if err != nil {
		if domain.VeridianIMAPAuthRefused(err.Error()) {
			return &refusal{http.StatusUnprocessableEntity, "refused", "the mail server refuses the sending password for reading: nothing was changed"}
		}
		h.Log.WithFields(map[string]interface{}{"workspace_id": ws, "integration_id": boxID, "error": err.Error()}).Warn("Return inbox: trial with the sending password not conclusive")
		return &refusal{http.StatusBadGateway, "unreachable", "the mail server did not answer: nothing was changed"}
	}
	_ = sess.Close()

	// L'essai a pu durer : on relit l'espace, et on n'écrit que si la boîte et le profil sont encore ceux qu'on a essayés.
	if w, err = h.Workspaces.GetByID(ctx, ws); err != nil {
		return err
	}
	fresh, freshTwin, err := find(w, boxID)
	if err != nil {
		return err
	}
	if s := fresh.IMAPSettings; s.Host != trial.Host || s.Port != trial.Port || s.Username != trial.Username || freshTwin.EmailProvider.SMTP.Password != password {
		return &refusal{http.StatusConflict, "changed", "the settings changed during the trial: try again"}
	}
	fresh.IMAPSettings.Password = password
	fresh.UpdatedAt = h.now()
	return h.Workspaces.Update(ctx, w)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) fail(w http.ResponseWriter, err error) {
	var r *refusal
	var pe *domain.PermissionError
	switch {
	case errors.As(err, &r):
	case errors.As(err, &pe):
		r = &refusal{http.StatusForbidden, "forbidden", "only a workspace administrator can do this"}
	default:
		h.Log.WithField("error", err.Error()).Error("Return inbox: sending password not applied")
		r = &refusal{http.StatusInternalServerError, "internal", "internal error"}
	}
	writeJSON(w, r.status, map[string]string{"error": r.msg, "code": r.code})
}

func (h *Handler) handle(w http.ResponseWriter, r *http.Request) {
	var q struct {
		WorkspaceID   string `json:"workspace_id"`
		IntegrationID string `json:"integration_id"`
	}
	d := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(&q); err != nil || strings.TrimSpace(q.WorkspaceID) == "" || strings.TrimSpace(q.IntegrationID) == "" {
		h.fail(w, &refusal{http.StatusBadRequest, "invalid", "workspace_id and integration_id are required"})
		return
	}
	ctx, actor, err := h.Auth.Authorize(r.Context(), q.WorkspaceID, domain.PermissionResourceWorkspace, domain.PermissionTypeWrite)
	if err != nil {
		var pe *domain.PermissionError
		if !errors.As(err, &pe) {
			err = &refusal{http.StatusUnauthorized, "unauthorized", "authentication refused for this workspace"}
		}
		h.fail(w, err)
		return
	}
	if !actor.Owner {
		h.fail(w, &refusal{http.StatusForbidden, "forbidden", "only a workspace administrator can do this"})
		return
	}
	if err := h.Repair(ctx, q.WorkspaceID, q.IntegrationID); err != nil {
		h.fail(w, err)
		return
	}
	h.Log.WithFields(map[string]interface{}{"workspace_id": q.WorkspaceID, "integration_id": q.IntegrationID, "actor": actor.Kind + ":" + actor.ID}).
		Info("Return inbox: now read with the sending password")
	writeJSON(w, http.StatusOK, map[string]any{"applied": true, "integration_id": q.IntegrationID})
}

// Package boxpassword répare en un geste une boîte de retour que son serveur refuse alors que l'envoi marche sur le même compte : il
// essaie UNE fois de la lire avec le mot de passe d'envoi déjà enregistré et ne l'enregistre que si le serveur l'accepte (fiche 123).
//
// Deux portes. Seul, dès que la relève voit le refus (OnRefused) : Robert, 28/12/2026, « il faut traiter ça comme un bug, ça doit
// évidemment lire tant que possible pour classer les mails ». Et par un clic de l'administrateur de l'espace. Le mot de passe d'envoi ne part
// seul que vers un serveur sûr (domain.VeridianMayReadWithSendingPassword) ; le clic accepte tout serveur du même fournisseur.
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
	"github.com/Notifuse/notifuse/pkg/crypto"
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
	Trials      Trials
	Secret      string // clé de l'instance : empreinte des mots de passe essayés, chiffrement de l'ancien
	Now         func() time.Time

	mu    sync.Mutex
	tried map[string]time.Time
}

// RegisterRoutes branche la route.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/veridian/emailProfiles.useSendingPassword", h.RequireAuth(http.HandlerFunc(h.handle)))
	mux.Handle("POST /api/veridian/emailProfiles.readGmail", h.RequireAuth(http.HandlerFunc(h.handleReadGmail)))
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

// allow réserve un essai ; tried garde l'heure à laquelle le suivant est permis.
func (h *Handler) allow(key string, every time.Duration) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	if h.tried == nil {
		h.tried = map[string]time.Time{}
	}
	for k, next := range h.tried {
		if !now.Before(next) {
			delete(h.tried, k)
		}
	}
	if _, busy := h.tried[key]; busy {
		return false
	}
	h.tried[key] = now.Add(every)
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
	if !h.allow(ws+"|"+boxID, cooldown) {
		return &refusal{http.StatusTooManyRequests, "too_soon", "one attempt per minute for this inbox"}
	}
	return h.apply(ctx, ws, box, twin, nil)
}

// OnRefused répare seul une boîte que son serveur vient de refuser. Appelé par la relève (mailbox.SetRefusedHandler), chez le chef seulement.
func (h *Handler) OnRefused(ctx context.Context, ws, boxID string) {
	log := h.Log.WithFields(map[string]interface{}{"workspace_id": ws, "integration_id": boxID})
	w, err := h.Workspaces.GetByID(ctx, ws)
	if err != nil {
		log.WithField("error", err.Error()).Warn("Return inbox: refused, workspace unreadable, no repair attempted")
		return
	}
	box, twin, err := find(w, boxID)
	if err != nil || !domain.VeridianMayReadWithSendingPassword(twin.EmailProvider.SMTP, box.IMAPSettings) {
		return // rien à essayer : l'écran et l'alerte disent quoi faire
	}
	mine, err := h.Trials.Claim(ctx, ws, boxID, fingerprint(h.Secret, twin.EmailProvider.SMTP.Password))
	if err != nil {
		log.WithField("error", err.Error()).Warn("Return inbox: refused, past trials unreadable, no repair attempted")
		return
	}
	if !mine {
		return // ce mot de passe a déjà été essayé ici : un refus ne se rejoue jamais
	}
	now := h.now()
	err = h.apply(ctx, ws, box, twin, &now)
	var r *refusal
	switch {
	case err == nil:
		log.Info("Return inbox: repaired, now read with the sending password")
	case errors.As(err, &r) && r.code == "refused":
		log.Warn("Return inbox: the sending password is refused for reading too, the client must enter a new one")
	default:
		log.WithField("error", err.Error()).Warn("Return inbox: repair not conclusive, will retry")
	}
}

// record écrit l'issue même si la relève a épuisé son temps : un refus non retenu serait rejoué.
func (h *Handler) record(ctx context.Context, ws, boxID, fp, outcome, previous string) error {
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	return h.Trials.Record(ctx, ws, boxID, fp, outcome, previous)
}

// apply essaie le mot de passe d'envoi, puis l'enregistre. since : date à montrer au client quand personne n'a cliqué.
func (h *Handler) apply(ctx context.Context, ws string, box, twin *domain.Integration, since *time.Time) error {
	boxID := box.ID
	password := twin.EmailProvider.SMTP.Password
	fp := fingerprint(h.Secret, password)
	trial := *box.IMAPSettings
	trial.Password = password
	dialCtx, stop := context.WithTimeout(ctx, dialBudget)
	defer stop()
	sess, err := h.Dialer.Dial(dialCtx, &trial)
	if err != nil {
		if domain.VeridianIMAPAuthRefused(err.Error()) {
			if e := h.record(ctx, ws, boxID, fp, outcomeRefused, ""); e != nil {
				return e
			}
			return &refusal{http.StatusUnprocessableEntity, "refused", "the mail server refuses the sending password for reading: nothing was changed"}
		}
		h.Log.WithFields(map[string]interface{}{"workspace_id": ws, "integration_id": boxID, "error": err.Error()}).Warn("Return inbox: trial with the sending password not conclusive")
		if e := h.record(ctx, ws, boxID, fp, outcomeUnclear, ""); e != nil {
			return e
		}
		return &refusal{http.StatusBadGateway, "unreachable", "the mail server did not answer: nothing was changed"}
	}
	_ = sess.Close()

	// L'essai a pu durer : on relit l'espace, et on n'écrit que si la boîte et le profil sont encore ceux qu'on a essayés.
	w, err := h.Workspaces.GetByID(ctx, ws)
	if err != nil {
		return err
	}
	fresh, freshTwin, err := find(w, boxID)
	if err != nil {
		return err
	}
	if s := fresh.IMAPSettings; s.Host != trial.Host || s.Port != trial.Port || s.Username != trial.Username || freshTwin.EmailProvider.SMTP.Password != password {
		if e := h.record(ctx, ws, boxID, fp, outcomeUnclear, ""); e != nil {
			return e
		}
		return &refusal{http.StatusConflict, "changed", "the settings changed during the trial: try again"}
	}
	// L'ancienne valeur d'abord : si elle ne peut pas être gardée, rien n'est remplacé.
	previous, err := crypto.EncryptString(fresh.IMAPSettings.Password, h.Secret)
	if err != nil {
		return err
	}
	if err := h.record(ctx, ws, boxID, fp, outcomeAccepted, previous); err != nil {
		return err
	}
	fresh.IMAPSettings.Password = password
	fresh.IMAPSettings.VeridianReadWithSendingSince = since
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

// administrator : la personne authentifiée, si elle administre l'espace.
func (h *Handler) administrator(ctx context.Context, ws string) (context.Context, mailapi.Actor, error) {
	ctx, actor, err := h.Auth.Authorize(ctx, ws, domain.PermissionResourceWorkspace, domain.PermissionTypeWrite)
	if err != nil {
		var pe *domain.PermissionError
		if !errors.As(err, &pe) {
			err = &refusal{http.StatusUnauthorized, "unauthorized", "authentication refused for this workspace"}
		}
		return ctx, actor, err
	}
	if !actor.Owner {
		return ctx, actor, &refusal{http.StatusForbidden, "forbidden", "only a workspace administrator can do this"}
	}
	return ctx, actor, nil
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
	ctx, actor, err := h.administrator(r.Context(), q.WorkspaceID)
	if err != nil {
		h.fail(w, err)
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

package boxpassword

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Notifuse/notifuse/internal/domain"
)

// « Lire aussi les réponses dans cette boîte » (30/12/2026, fiche 112). Un Gmail relié par « Connecter Gmail » envoie sans être lu : la
// permission Google ne porte que sur l'envoi. La personne peut y ajouter la lecture par un mot de passe d'application. Il est essayé une
// fois ; accepté, la boîte de lecture et son lien au MÊME profil s'écrivent ensemble. Refusé ou muet : rien ne change.

// ReadGmailRoute : POST {workspace_id, integration_id, app_password} où integration_id est le PROFIL Gmail (Hub). app_password est
// facultatif quand l'espace lit déjà cette adresse : la boîte existante est alors rattachée, jamais doublée.
const ReadGmailRoute = "/api/veridian/emailProfiles.readGmail"

const (
	gmailAppPasswordLen = 16
	typedCooldown       = 10 * time.Second // une personne corrige une faute de frappe : dix secondes suffisent
)

// hubGmail rend le profil Gmail (Hub) et son adresse.
func hubGmail(w *domain.Workspace, profileID string) (*domain.Integration, string, error) {
	p := w.GetIntegrationByID(profileID)
	if p == nil || p.Type != domain.IntegrationTypeEmail {
		return nil, "", &refusal{http.StatusNotFound, "not_found", "sending profile not found"}
	}
	if !p.EmailProvider.VeridianIsHubGmailProfile() || strings.TrimSpace(p.EmailProvider.SMTP.Username) == "" {
		return nil, "", &refusal{http.StatusConflict, "not_hub_gmail", "this profile is not a Gmail connected with « Connect Gmail »"}
	}
	return p, strings.ToLower(strings.TrimSpace(p.EmailProvider.SMTP.Username)), nil
}

// gmailBox rend la boîte de lecture Gmail de cette adresse, s'il y en a déjà une dans l'espace (celle du profil d'abord).
func gmailBox(w *domain.Workspace, profile *domain.Integration, address string) *domain.Integration {
	var found *domain.Integration
	for i := range w.Integrations {
		b := &w.Integrations[i]
		if b.Type != domain.IntegrationTypeIMAP || b.IMAPSettings == nil || !strings.EqualFold(strings.TrimSpace(b.IMAPSettings.Username), address) ||
			!strings.EqualFold(strings.TrimSpace(b.IMAPSettings.Host), domain.VeridianGmailIMAPHost) {
			continue
		}
		if b.ID == profile.EmailProvider.VeridianReturnIMAPIntegrationID {
			return b
		}
		if found == nil {
			found = b
		}
	}
	return found
}

// ReadGmail essaie le mot de passe, puis enregistre la boîte et son lien en une écriture. Rend l'id de la boîte de lecture.
func (h *Handler) ReadGmail(ctx context.Context, ws, profileID, appPassword string) (string, error) {
	password := strings.Join(strings.Fields(appPassword), "") // Google l'affiche en quatre groupes
	w, err := h.Workspaces.GetByID(ctx, ws)
	if err != nil {
		return "", err
	}
	profile, address, err := hubGmail(w, profileID)
	if err != nil {
		return "", err
	}
	if password == "" && gmailBox(w, profile, address) == nil {
		return "", &refusal{http.StatusBadRequest, "password_required", "app_password is required"}
	}
	if password != "" {
		if len(password) != gmailAppPasswordLen {
			return "", &refusal{http.StatusBadRequest, "bad_format", "a Google app password has exactly 16 characters"}
		}
		if !h.allow(ws+"|"+profileID, typedCooldown) {
			return "", &refusal{http.StatusTooManyRequests, "too_soon", "one attempt every ten seconds for this profile"}
		}
		if err := h.tryGmail(ctx, ws, profileID, address, password); err != nil {
			return "", err
		}
		// L'essai a pu durer : on relit l'espace avant d'écrire.
		if w, err = h.Workspaces.GetByID(ctx, ws); err != nil {
			return "", err
		}
		fresh, freshAddress, err := hubGmail(w, profileID)
		if err != nil {
			return "", err
		}
		if freshAddress != address {
			return "", &refusal{http.StatusConflict, "changed", "the settings changed during the trial: try again"}
		}
		profile = fresh
	}

	now := h.now()
	box := gmailBox(w, profile, address)
	if box == nil {
		if password == "" {
			return "", &refusal{http.StatusConflict, "changed", "the settings changed during the trial: try again"}
		}
		created := domain.Integration{ID: uuid.New().String(), Name: "Gmail " + address + " (IMAP)", Type: domain.IntegrationTypeIMAP,
			IMAPSettings: gmailSettings(address, password), CreatedAt: now, UpdatedAt: now}
		if err := created.Validate(h.Secret); err != nil {
			return "", err
		}
		profile.EmailProvider.VeridianReturnIMAPIntegrationID = created.ID
		profile.UpdatedAt = now
		w.AddIntegration(created) // après le lien : l'ajout peut déplacer les intégrations en mémoire
		return created.ID, h.Workspaces.Update(ctx, w)
	}
	if password != "" {
		box.IMAPSettings.Password = password
		box.IMAPSettings.VeridianReadWithSendingSince = nil
		box.UpdatedAt = now
	}
	profile.EmailProvider.VeridianReturnIMAPIntegrationID = box.ID
	profile.UpdatedAt = now
	return box.ID, h.Workspaces.Update(ctx, w)
}

func gmailSettings(address, password string) *domain.IMAPSettings {
	return &domain.IMAPSettings{Host: domain.VeridianGmailIMAPHost, Port: domain.VeridianGmailIMAPPort, UseTLS: true,
		Username: address, Password: password, Folder: domain.DefaultIMAPFolder}
}

// tryGmail ouvre la boîte une fois. L'erreur dit si Google refuse ou s'il ne répond pas ; le mot de passe n'est jamais journalisé.
func (h *Handler) tryGmail(ctx context.Context, ws, profileID, address, password string) error {
	ctx, stop := context.WithTimeout(ctx, dialBudget)
	defer stop()
	sess, err := h.Dialer.Dial(ctx, gmailSettings(address, password))
	if err == nil {
		_ = sess.Close()
		return nil
	}
	if domain.VeridianIMAPAuthRefused(err.Error()) {
		return &refusal{http.StatusUnprocessableEntity, "refused", "Google refuses this app password: nothing was changed"}
	}
	h.Log.WithFields(map[string]interface{}{"workspace_id": ws, "integration_id": profileID, "error": err.Error()}).Warn("Gmail reading: trial not conclusive")
	return &refusal{http.StatusBadGateway, "unreachable", "Google did not answer: nothing was changed"}
}

func (h *Handler) handleReadGmail(w http.ResponseWriter, r *http.Request) {
	var q struct {
		WorkspaceID   string `json:"workspace_id"`
		IntegrationID string `json:"integration_id"`
		AppPassword   string `json:"app_password"`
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
	boxID, err := h.ReadGmail(ctx, q.WorkspaceID, q.IntegrationID, q.AppPassword)
	if err != nil {
		h.fail(w, err)
		return
	}
	h.Log.WithFields(map[string]interface{}{"workspace_id": q.WorkspaceID, "integration_id": q.IntegrationID, "actor": actor.Kind + ":" + actor.ID}).
		Info("Gmail reading: replies are now read in this mailbox too")
	writeJSON(w, http.StatusOK, map[string]any{"applied": true, "integration_id": q.IntegrationID, "imap_integration_id": boxID})
}

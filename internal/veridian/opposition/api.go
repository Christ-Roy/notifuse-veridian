package opposition

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailapi"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// api : lecture d'une opposition (tout membre de l'espace) et annulation (administrateur de l'espace, avec confirmation).
// Le serveur refuse l'annulation sans « confirme: true » et sans droit d'administration, quoi que fasse la console.
type api struct {
	repo   domain.WorkspaceRepository
	box    *mailbox.Store
	auth   *service.AuthService
	authz  mailapi.Authorizer
	logger logger.Logger
}

// oppositionJSON : ce qu'un membre voit. Phrase et identifiant du message ne sortent que pour qui peut lire ce message.
type oppositionJSON struct {
	Email      string     `json:"email"`
	Active     bool       `json:"active"`
	OpposedAt  time.Time  `json:"opposed_at"`
	Motif      string     `json:"motif"`
	MessageID  string     `json:"message_id,omitempty"`
	Phrase     string     `json:"phrase,omitempty"`
	AnnuleeAt  *time.Time `json:"annulee_at,omitempty"`
	AnnuleePar string     `json:"annulee_par,omitempty"`
}

// projeter rend la vue d'une opposition. peutLire : la personne peut lire le message source (message_history:read) et
// ce n'est pas une clé d'API. Sans cela : statut, date et motif seulement.
func projeter(r *Row, phrase string, peutLire bool) oppositionJSON {
	v := oppositionJSON{
		Email: r.Email, Active: r.AnnuleeAt == nil, OpposedAt: r.OpposedAt, Motif: r.Motif,
		AnnuleeAt: r.AnnuleeAt, AnnuleePar: r.AnnuleePar,
	}
	if peutLire {
		v.MessageID = r.SourceMessageID
		v.Phrase = phrase
	}
	return v
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// lire : GET /api/veridian/contacts.opposition?workspace_id=&email= → {"opposition": null | {...}}
func (a *api) lire(w http.ResponseWriter, r *http.Request) {
	ws := r.URL.Query().Get("workspace_id")
	email := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("email")))
	if ws == "" || email == "" {
		writeErr(w, http.StatusBadRequest, "workspace_id et email requis")
		return
	}
	ctx, user, _, err := a.auth.AuthenticateUserForWorkspace(r.Context(), ws)
	if err != nil {
		writeErr(w, http.StatusForbidden, "Forbidden: not a member of this workspace")
		return
	}
	// Lecture du message source : le même contrôle que messages.get. Un refus ne retire que la phrase et l'identifiant.
	_, actor, errLecture := a.authz.Authorize(ctx, ws, domain.PermissionResourceMessageHistory, domain.PermissionTypeRead)
	peutLire := errLecture == nil && actor.Kind == "humain" && (user == nil || user.Type != domain.UserTypeAPIKey)
	db, err := a.repo.GetConnection(ctx, ws)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "espace indisponible")
		return
	}
	row, err := Get(ctx, db, email)
	if err != nil {
		a.logger.WithField("error", err.Error()).Error("Opposition : lecture impossible")
		writeErr(w, http.StatusInternalServerError, "lecture impossible")
		return
	}
	if row == nil {
		writeJSON(w, map[string]any{"opposition": nil})
		return
	}
	phrase := ""
	if peutLire {
		if phrase, err = a.box.OpenText(ws, row.PhraseChiffree); err != nil {
			writeErr(w, http.StatusInternalServerError, "phrase illisible")
			return
		}
	}
	writeJSON(w, map[string]any{"opposition": projeter(row, phrase, peutLire)})
}

type annulerRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Email       string `json:"email"`
	Confirme    bool   `json:"confirme"`
}

// annuler : POST /api/veridian/contacts.annulerOpposition. Lève une opposition active ; ne relance aucun envoi.
func (a *api) annuler(w http.ResponseWriter, r *http.Request) {
	var req annulerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "corps invalide")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if req.WorkspaceID == "" || email == "" {
		writeErr(w, http.StatusBadRequest, "workspace_id et email requis")
		return
	}
	if !req.Confirme {
		writeErr(w, http.StatusBadRequest, "confirmation requise : confirme=true")
		return
	}
	ctx, user, uw, err := a.auth.AuthenticateUserForWorkspace(r.Context(), req.WorkspaceID)
	if err != nil {
		writeErr(w, http.StatusForbidden, "Forbidden: not a member of this workspace")
		return
	}
	if user.Type == domain.UserTypeAPIKey {
		writeErr(w, http.StatusForbidden, "une clé d'API ne lève pas une opposition")
		return
	}
	if !uw.VeridianAdministers() {
		writeErr(w, http.StatusForbidden, "Forbidden: seul un administrateur de l'espace lève une opposition")
		return
	}
	db, err := a.repo.GetConnection(ctx, req.WorkspaceID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "espace indisponible")
		return
	}
	ok, err := Annuler(ctx, db, email, user.Email, time.Now().UTC())
	if err != nil {
		a.logger.WithField("error", err.Error()).Error("Opposition : annulation impossible")
		writeErr(w, http.StatusInternalServerError, "annulation impossible")
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "aucune opposition active pour ce contact")
		return
	}
	a.logger.WithField("workspace_id", req.WorkspaceID).Info("Opposition : annulée par un administrateur")
	writeJSON(w, map[string]any{"annulee": true, "par": user.Email})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

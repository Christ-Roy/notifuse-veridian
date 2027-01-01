package recontact

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailapi"
)

// Routes de la liste, du comptage et de la date posée (fiche 132). Contrat pour la console :
//   GET  /api/veridian/contacts.aRecontacter?workspace_id=&jour=AAAA-MM-JJ
//        → 200 {"jour", "dues":[Item], "sans_date":[Item], "compte":{"dues","sans_date"}}
//   GET  /api/veridian/contacts.aRecontacter.compte?workspace_id=&jour=AAAA-MM-JJ
//        → 200 {"jour", "dues", "sans_date"}
//   POST /api/veridian/contacts.recontacter {workspace_id, email, date:"AAAA-MM-JJ"} → 200 {"date_posee"}
//        POST ... {workspace_id, email, retirer:true} → 200 {"date_posee": null}
//   Refus : 400 (paramètres), 403 (droit), 409 opposition_active, 409 pas_de_reponse. Codes stables.
// Texte (« reponse », « reponse_message_id », « suggestion ») : seulement si la personne peut lire les messages
// (message_history:read), et jamais pour une clé d'API. Rien dans ces routes n'envoie un mail.

// listeAPI : dépendances des routes de liste.
type listeAPI struct {
	api   *api
	authz mailapi.Authorizer
	box   Ouvreur
}

// lectureCtx : identité d'abord (non membre : 403 acces), puis droit de lecture des messages, comme messages.get
// (sans ce droit : 403 droit). Rend le contexte authentifié, le fuseau de l'espace, et si la personne peut voir le texte
// (humain, pas une clé d'API).
func (l *listeAPI) lectureCtx(r *http.Request, ws string) (context.Context, bool, error) {
	ctx, user, _, err := l.api.auth.AuthenticateUserForWorkspace(r.Context(), ws)
	if err != nil || user == nil {
		return nil, false, errAcces
	}
	ctx, actor, err := l.authz.Authorize(ctx, ws, domain.PermissionResourceMessageHistory, domain.PermissionTypeRead)
	if err != nil {
		return nil, false, errDroit
	}
	return ctx, actor.Kind == "humain" && user.Type != domain.UserTypeAPIKey, nil
}

var (
	errAcces = errors.New("acces")
	errDroit = errors.New("droit")
)

// refusLecture écrit le refus de lecture avec son code stable.
func refusLecture(w http.ResponseWriter, err error) {
	if errors.Is(err, errDroit) {
		writeErr(w, http.StatusForbidden, "droit", "droit de lecture des messages requis")
		return
	}
	writeErr(w, http.StatusForbidden, "acces", "Forbidden: not a member of this workspace")
}

// jourEspace : le jour demandé, sinon le jour courant dans le fuseau de l'espace (UTC si vide ou invalide).
func (l *listeAPI) jourEspace(ctx context.Context, ws, demande string) (time.Time, error) {
	if strings.TrimSpace(demande) != "" {
		return time.Parse("2006-01-02", strings.TrimSpace(demande))
	}
	fuseau := ""
	if w, err := l.api.repo.GetByID(ctx, ws); err == nil && w != nil {
		fuseau = w.Settings.Timezone
	}
	return JourDeLEspace(l.api.horloge(), fuseau), nil
}

// liste : GET /api/veridian/contacts.aRecontacter
func (l *listeAPI) liste(w http.ResponseWriter, r *http.Request) {
	ws := r.URL.Query().Get("workspace_id")
	if ws == "" {
		writeErr(w, http.StatusBadRequest, "parametres", "workspace_id requis")
		return
	}
	ctx, peut, err := l.lectureCtx(r, ws)
	if err != nil {
		refusLecture(w, err)
		return
	}
	jour, err := l.jourEspace(ctx, ws, r.URL.Query().Get("jour"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "parametres", "jour au format AAAA-MM-JJ")
		return
	}
	db, err := l.api.repo.GetConnection(ctx, ws)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "espace", "espace indisponible")
		return
	}
	dues, sans, err := Candidats(ctx, db, ws, l.box, jour, peut)
	if err != nil {
		l.api.logger.WithField("error", err.Error()).Error("Recontacter : liste impossible")
		writeErr(w, http.StatusInternalServerError, "lecture", "liste impossible")
		return
	}
	writeJSON(w, map[string]any{
		"jour": jour.Format("2006-01-02"), "dues": dues, "sans_date": sans,
		"compte": Compte{Dues: len(dues), SansDate: len(sans)},
	})
}

// compte : GET /api/veridian/contacts.aRecontacter.compte
func (l *listeAPI) compte(w http.ResponseWriter, r *http.Request) {
	ws := r.URL.Query().Get("workspace_id")
	if ws == "" {
		writeErr(w, http.StatusBadRequest, "parametres", "workspace_id requis")
		return
	}
	ctx, _, err := l.lectureCtx(r, ws)
	if err != nil {
		refusLecture(w, err)
		return
	}
	jour, err := l.jourEspace(ctx, ws, r.URL.Query().Get("jour"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "parametres", "jour au format AAAA-MM-JJ")
		return
	}
	db, err := l.api.repo.GetConnection(ctx, ws)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "espace", "espace indisponible")
		return
	}
	c, err := Comptage(ctx, db, ws, l.box, jour)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "lecture", "comptage impossible")
		return
	}
	writeJSON(w, map[string]any{"jour": jour.Format("2006-01-02"), "dues": c.Dues, "sans_date": c.SansDate})
}

// poser : POST /api/veridian/contacts.recontacter
func (l *listeAPI) poser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WorkspaceID string `json:"workspace_id"`
		Email       string `json:"email"`
		Date        string `json:"date"`
		Retirer     bool   `json:"retirer"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "corps_invalide", "corps invalide")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if req.WorkspaceID == "" || email == "" {
		writeErr(w, http.StatusBadRequest, "parametres", "workspace_id et email requis")
		return
	}
	ctx, user, uw, err := l.api.auth.AuthenticateUserForWorkspace(r.Context(), req.WorkspaceID)
	if err != nil || user == nil {
		writeErr(w, http.StatusForbidden, "acces", "Forbidden: not a member of this workspace")
		return
	}
	if user.Type == domain.UserTypeAPIKey || uw == nil {
		writeErr(w, http.StatusForbidden, "cle_api", "une clé d'API ne pose pas de date de recontact")
		return
	}
	// Poser ou retirer une date demande le droit d'écrire sur les messages (même contrôle que les envois manuels).
	if _, _, err := l.authz.Authorize(ctx, req.WorkspaceID, domain.PermissionResourceMessageHistory, domain.PermissionTypeWrite); err != nil {
		writeErr(w, http.StatusForbidden, "droit", "droit d'écriture sur les messages requis")
		return
	}
	db, err := l.api.repo.GetConnection(ctx, req.WorkspaceID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "espace", "espace indisponible")
		return
	}
	if req.Retirer {
		if err := RetirePoseDate(ctx, db, email); err != nil {
			writeErr(w, http.StatusInternalServerError, "ecriture", "retrait impossible")
			return
		}
		writeJSON(w, map[string]any{"date_posee": nil})
		return
	}
	jour, err := time.Parse("2006-01-02", strings.TrimSpace(req.Date))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "date", "date au format AAAA-MM-JJ")
		return
	}
	err = PoseDate(ctx, db, email, jour, user.Email, l.api.horloge())
	switch {
	case errors.Is(err, ErrOpposee):
		writeErr(w, http.StatusConflict, "opposition_active", "cette personne a demandé à ne plus être contactée : aucune date ne se pose")
		return
	case errors.Is(err, ErrPasDeReponse):
		writeErr(w, http.StatusConflict, "pas_de_reponse", "aucune réponse enregistrée pour cette personne")
		return
	case err != nil:
		l.api.logger.WithField("error", err.Error()).Error("Recontacter : pose impossible")
		writeErr(w, http.StatusInternalServerError, "ecriture", "pose impossible")
		return
	}
	writeJSON(w, map[string]any{"date_posee": jour.Format("2006-01-02")})
}

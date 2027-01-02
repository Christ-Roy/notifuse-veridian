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
)

// Routes de la liste, du comptage et de la date posée (fiche 132). Contrat pour la console :
//   GET  /api/veridian/contacts.aRecontacter?workspace_id=&jour=AAAA-MM-JJ
//        → 200 {"jour","dues":[Item],"sans_date":[Item],"compte":{"dues","sans_date"}}   (liste bornée à 200)
//   GET  /api/veridian/contacts.aRecontacter.compte?workspace_id=&jour=AAAA-MM-JJ
//        → 200 {"jour","dues","sans_date"}   (totaux exacts, aucun texte)
//   POST /api/veridian/contacts.recontacter {workspace_id, email, date:"AAAA-MM-JJ"} → 200 {"date_posee"}
//        POST ... {workspace_id, email, retirer:true} → 200 {"date_posee": null}
// Droit : lire = message_history:read (liste, comptage, et texte : même règle que messages.get) ; poser ou retirer =
// message_history:write. Une personne, une IA ou une clé d'API ont les mêmes droits. Refus : 400, 403 (acces, droit),
// 409 opposition_active, 409 pas_de_reponse. Rien dans ces routes n'envoie un mail.

// listeAPI : routes de liste. Les droits passent par api.authz.
type listeAPI struct {
	api *api
	box Ouvreur
}

// lectureCtx : identité d'abord (non membre : acces), puis droit de lecture des messages (sans lui : droit). Le texte
// est lisible par quiconque a ce droit, comme messages.get, clé d'API comprise.
func (l *listeAPI) lectureCtx(r *http.Request, ws string) (context.Context, error) {
	ctx, user, _, err := l.api.auth.AuthenticateUserForWorkspace(r.Context(), ws)
	if err != nil || user == nil {
		return nil, errAcces
	}
	ctx, _, err = l.api.authz.Authorize(ctx, ws, domain.PermissionResourceMessageHistory, domain.PermissionTypeRead)
	if err != nil {
		return nil, errDroit
	}
	return ctx, nil
}

var (
	errAcces = errors.New("acces")
	errDroit = errors.New("droit")
)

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
	ctx, err := l.lectureCtx(r, ws)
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
	// ?email= : l'état de cette seule personne, date future comprise (le fil d'un message).
	if email := strings.TrimSpace(r.URL.Query().Get("email")); email != "" {
		p, err := Personne(ctx, db, ws, l.box, email)
		if err != nil {
			l.api.logger.WithField("error", err.Error()).Error("Recontacter : personne illisible")
			writeErr(w, http.StatusInternalServerError, "lecture", "personne illisible")
			return
		}
		arret, err := ArretDe(ctx, db, email)
		if err != nil {
			l.api.logger.WithField("error", err.Error()).Error("Recontacter : arrêt illisible")
			writeErr(w, http.StatusInternalServerError, "lecture", "personne illisible")
			return
		}
		writeJSON(w, map[string]any{"jour": jour.Format("2006-01-02"), "personne": p, "arret": arret})
		return
	}
	res, err := Candidats(ctx, db, ws, l.box, jour, true, LimiteListe)
	if err != nil {
		l.api.logger.WithField("error", err.Error()).Error("Recontacter : liste impossible")
		writeErr(w, http.StatusInternalServerError, "lecture", "liste impossible")
		return
	}
	dues, sans := res.Dues, res.SansDate
	if dues == nil {
		dues = []Item{}
	}
	if sans == nil {
		sans = []Item{}
	}
	writeJSON(w, map[string]any{"jour": jour.Format("2006-01-02"), "dues": dues, "sans_date": sans, "compte": res.Compte})
}

// compte : GET /api/veridian/contacts.aRecontacter.compte
func (l *listeAPI) compte(w http.ResponseWriter, r *http.Request) {
	ws := r.URL.Query().Get("workspace_id")
	if ws == "" {
		writeErr(w, http.StatusBadRequest, "parametres", "workspace_id requis")
		return
	}
	ctx, err := l.lectureCtx(r, ws)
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
	c, err := Comptage(ctx, db, jour)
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
	ctx, user, _, err := l.api.auth.AuthenticateUserForWorkspace(r.Context(), req.WorkspaceID)
	if err != nil || user == nil {
		writeErr(w, http.StatusForbidden, "acces", "Forbidden: not a member of this workspace")
		return
	}
	if _, _, err := l.api.authz.Authorize(ctx, req.WorkspaceID, domain.PermissionResourceMessageHistory, domain.PermissionTypeWrite); err != nil {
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
	err = PoseDate(ctx, db, email, jour, user.Email, GenreDe(user), l.api.horloge())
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

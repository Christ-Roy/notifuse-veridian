package corbeille

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/refus"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Connector : la base d'un espace.
type Connector = refus.Connector

// Gardien branche la corbeille sur la suppression d'un contact ou d'une campagne (service.VeridianGardienRefus, VeridianCorbeilleCampagne).
type Gardien struct{ refus.Gardien }

func auteur(ctx context.Context, ws string) string {
	if u, ok := ctx.Value(domain.WorkspaceUserKey(ws)).(*domain.User); ok && u != nil {
		return u.Email
	}
	return ""
}

func (g Gardien) Retenir(ctx context.Context, ws, email string) error {
	db, err := g.WS.GetConnection(ctx, ws)
	if err != nil {
		return err
	}
	return JeterContact(ctx, db, email, auteur(ctx, ws))
}

func (g Gardien) Campagne(ctx context.Context, ws, id string) error {
	db, err := g.WS.GetConnection(ctx, ws)
	if err != nil {
		return err
	}
	return JeterCampagne(ctx, db, id, auteur(ctx, ws))
}

// Membre : l'identité d'un appelant dans un espace (service.AuthService la satisfait).
type Membre interface {
	AuthenticateUserForWorkspace(ctx context.Context, workspaceID string) (context.Context, *domain.User, *domain.UserWorkspace, error)
}

type Handler struct {
	WS   Connector
	Auth Membre
	Log  logger.Logger
}

// Mount pose les trois routes. Une méthode fausse reçoit 405.
func (h *Handler) Mount(mux *http.ServeMux, garde func(http.Handler) http.Handler) {
	mux.Handle("GET /api/veridian/corbeille.list", garde(http.HandlerFunc(h.liste)))
	mux.Handle("POST /api/veridian/corbeille.restaurer", garde(http.HandlerFunc(h.restaurer)))
	mux.Handle("POST /api/veridian/corbeille.vider", garde(http.HandlerFunc(h.vider)))
}

func ecrire(w http.ResponseWriter, statut int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(statut)
	_ = json.NewEncoder(w).Encode(v)
}

func refuser(w http.ResponseWriter, statut int, code, msg string) {
	ecrire(w, statut, map[string]string{"code": code, "error": msg})
}

func ressource(genre string) (domain.PermissionResource, bool) {
	switch genre {
	case Contact:
		return domain.PermissionResourceContacts, true
	case Campagne:
		return domain.PermissionResourceBroadcasts, true
	}
	return "", false
}

// droit : le même droit que pour supprimer (écriture) ou lire ce genre d'objet.
func (h *Handler) droit(w http.ResponseWriter, r *http.Request, ws, genre string, acte domain.PermissionType) (context.Context, bool) {
	res, ok := ressource(genre)
	if !ok {
		refuser(w, http.StatusBadRequest, "parametres", "genre : contact ou campagne")
		return nil, false
	}
	ctx, _, uw, err := h.Auth.AuthenticateUserForWorkspace(r.Context(), ws)
	if err != nil || uw == nil || !uw.HasPermission(res, acte) {
		refuser(w, http.StatusForbidden, "droit", "droit insuffisant sur cet espace")
		return nil, false
	}
	return ctx, true
}

func (h *Handler) panne(w http.ResponseWriter, quoi string, err error) {
	h.Log.WithField("error", err.Error()).Error("Corbeille : " + quoi)
	refuser(w, http.StatusInternalServerError, "panne", "corbeille indisponible")
}

func (h *Handler) liste(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ws, genre := q.Get("workspace_id"), q.Get("genre")
	if ws == "" {
		refuser(w, http.StatusBadRequest, "parametres", "workspace_id requis")
		return
	}
	ctx, ok := h.droit(w, r, ws, genre, domain.PermissionTypeRead)
	if !ok {
		return
	}
	db, err := h.WS.GetConnection(ctx, ws)
	if err != nil {
		h.panne(w, "espace", err)
		return
	}
	entrees, err := Liste(ctx, db, genre, q.Get("recherche"), 0)
	if err != nil {
		h.panne(w, "lecture", err)
		return
	}
	ecrire(w, http.StatusOK, map[string]any{"entrees": entrees})
}

type demande struct {
	WorkspaceID string `json:"workspace_id"`
	ID          string `json:"id"`
	Confirme    bool   `json:"confirme"`
}

// agir lit la demande, trouve le genre, vérifie le droit d'écriture, puis joue f.
func (h *Handler) agir(w http.ResponseWriter, r *http.Request, f func(ctx context.Context, d demande) (any, error), confirmer bool) {
	var d demande
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&d); err != nil || d.WorkspaceID == "" || strings.TrimSpace(d.ID) == "" {
		refuser(w, http.StatusBadRequest, "parametres", "workspace_id et id requis")
		return
	}
	// Membre d'abord : sans cela, la réponse dirait à un inconnu si une entrée existe.
	if _, _, _, err := h.Auth.AuthenticateUserForWorkspace(r.Context(), d.WorkspaceID); err != nil {
		refuser(w, http.StatusForbidden, "droit", "droit insuffisant sur cet espace")
		return
	}
	db, err := h.WS.GetConnection(r.Context(), d.WorkspaceID)
	if err != nil {
		h.panne(w, "espace", err)
		return
	}
	genre, err := Genre(r.Context(), db, d.ID)
	if errors.Is(err, ErrIntrouvable) {
		refuser(w, http.StatusNotFound, "introuvable", "cette entrée n'est pas dans la corbeille")
		return
	}
	if err != nil {
		h.panne(w, "lecture", err)
		return
	}
	ctx, ok := h.droit(w, r, d.WorkspaceID, genre, domain.PermissionTypeWrite)
	if !ok {
		return
	}
	if confirmer && !d.Confirme {
		refuser(w, http.StatusBadRequest, "confirmation", "effacement définitif : confirme=true requis")
		return
	}
	v, err := f(ctx, d)
	switch {
	case errors.Is(err, ErrIntrouvable):
		refuser(w, http.StatusNotFound, "introuvable", "cette entrée n'est pas dans la corbeille")
	case errors.Is(err, ErrDejaRestauree):
		refuser(w, http.StatusConflict, "deja_restauree", "cette entrée a déjà été restaurée")
	case err != nil:
		h.panne(w, "écriture", err)
	default:
		ecrire(w, http.StatusOK, v)
	}
}

func (h *Handler) restaurer(w http.ResponseWriter, r *http.Request) {
	h.agir(w, r, func(ctx context.Context, d demande) (any, error) {
		db, err := h.WS.GetConnection(ctx, d.WorkspaceID)
		if err != nil {
			return nil, err
		}
		e, err := Restaurer(ctx, db, d.ID, auteur(ctx, d.WorkspaceID))
		return map[string]any{"restaure": true, "genre": e.Genre, "cle": e.Cle}, err
	}, false)
}

func (h *Handler) vider(w http.ResponseWriter, r *http.Request) {
	h.agir(w, r, func(ctx context.Context, d demande) (any, error) {
		db, err := h.WS.GetConnection(ctx, d.WorkspaceID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"efface": true}, Vider(ctx, db, d.ID)
	}, true)
}

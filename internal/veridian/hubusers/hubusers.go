// Package hubusers expose au Hub les routes d'identité du CONTRAT-HUB §3.8 et l'appartenance (INTEGRATIONS-NATIVES §2.7) :
//
//	GET  /api/hub/users        {users:[{hub_user_id,email,name}]}  humains seulement
//	POST /api/hub/users/sync   {hub_user_id,name?,email?,deleted?} 200 | 404 user_not_in_app
//	GET  /api/veridian/membres {members:[{workspace_id,hub_tenant_id,hub_user_id,email,role}]}  (members.go)
//
// HMAC Hub obligatoire (une route sans signature valide ne répond pas). Le compte visé est retrouvé
// par hub_user_id uniquement, jamais par email ; seuls les champs présents sont appliqués. Fiche 80.
package hubusers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/accountgate"
	"github.com/Notifuse/notifuse/internal/veridian/effacement"
	"github.com/google/uuid"
)

var (
	// ErrNotFound : aucun compte local ne porte ce hub_user_id.
	ErrNotFound = errors.New("hubusers: user not in app")
	// ErrEmailTaken : l'adresse appartient déjà à un autre compte local.
	ErrEmailTaken = errors.New("hubusers: email already used by another account")
)

// Account : un humain local, vu par le Hub.
type Account struct {
	ID        string // users.id, interne, jamais exposé
	HubUserID string
	Email     string
	Name      string
	Deleted   bool // users.hub_deleted_at posé
}

// Store : accès aux comptes locaux (base système).
type Store interface {
	ListHumans(ctx context.Context) ([]Account, error)
	// CountDeletedStillOpen : comptes supprimés au Hub avant la date de la garde, encore ouverts (accountgate).
	CountDeletedStillOpen(ctx context.Context) (int, error)
	FindByHubUserID(ctx context.Context, hubUserID string) (*Account, error)
	// UpdateIdentity n'applique que ce qui est demandé : setName avec name nil efface le nom, email nil
	// laisse l'adresse. ErrEmailTaken si l'adresse est prise.
	UpdateIdentity(ctx context.Context, userID string, setName bool, name *string, email *string) error
	// RevokeSessions coupe les sessions du compte sans le toucher. Rend le nombre de sessions coupees.
	RevokeSessions(ctx context.Context, userID string) (int64, error)
	// Revoke coupe toutes les sessions du compte et le marque supprimé côté Hub. Aucune donnée supprimée.
	Revoke(ctx context.Context, userID string) error
	// ListMembers : les humains membres des espaces vivants, d'un seul si workspaceID est donné.
	ListMembers(ctx context.Context, workspaceID string) ([]Member, error)
	// WorkspaceLive : l'espace existe et n'est pas supprimé.
	WorkspaceLive(ctx context.Context, workspaceID string) (bool, error)
}

// SQLStore : Store sur la base système.
type SQLStore struct{ DB *sql.DB }

func (s *SQLStore) CountDeletedStillOpen(ctx context.Context) (int, error) {
	return accountgate.CountOpen(ctx, s.DB)
}

func (s *SQLStore) ListHumans(ctx context.Context) ([]Account, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT hub_user_id, email, COALESCE(name, '')
		FROM users WHERE type = 'user' AND hub_deleted_at IS NULL ORDER BY email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		var hub sql.NullString
		var a Account
		if err := rows.Scan(&hub, &a.Email, &a.Name); err != nil {
			return nil, err
		}
		a.HubUserID = hub.String
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *SQLStore) FindByHubUserID(ctx context.Context, hubUserID string) (*Account, error) {
	var a Account
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, email, COALESCE(name, ''), hub_deleted_at IS NOT NULL FROM users
		WHERE hub_user_id = $1 AND type = 'user'`, hubUserID).Scan(&a.ID, &a.Email, &a.Name, &a.Deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.HubUserID = hubUserID
	return &a, nil
}

func (s *SQLStore) UpdateIdentity(ctx context.Context, userID string, setName bool, name *string, email *string) error {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE users SET
			name = CASE WHEN $2::boolean THEN $3 ELSE name END,
			email = COALESCE($4, email),
			updated_at = NOW()
		WHERE id = $1`, userID, setName, name, email)
	if err != nil && strings.Contains(err.Error(), "users_email_key") {
		return ErrEmailTaken
	}
	return err
}

func (s *SQLStore) RevokeSessions(ctx context.Context, userID string) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id = $1`, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *SQLStore) Revoke(ctx context.Context, userID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET hub_deleted_at = NOW(), updated_at = NOW() WHERE id = $1`, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// Handler : les trois routes. Le middleware HMAC est posé par l'appelant (wire.go).
type Handler struct {
	Store Store
	// Local : accès local d'un compte non relié (local.go). Nil : la route répond 503.
	Local LocalStore
	// Effaceur : suppression de compte par la personne. Nil : 503, jamais un faux « effacé ».
	Effaceur Effaceur
	// Audit : une ligne par décision d'accès local (adresse, état demandé, changement effectif, motif).
	Audit func(email string, enabled, changed bool, reason string)
}

type listResponse struct {
	Users []userJSON `json:"users"`
	// Garde des comptes supprimés au Hub (fiche 91) : la date, et combien de comptes supprimés AVANT gardent une place ou une session ici.
	// Jamais nommés, jamais tus ; absent = non compté.
	GateSince        string `json:"deleted_gate_since"`
	DeletedStillOpen *int   `json:"deleted_still_open,omitempty"`
}

type userJSON struct {
	HubUserID *string `json:"hub_user_id"`
	Email     string  `json:"email"`
	Name      *string `json:"name"`
}

// List : GET /api/hub/users.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	accounts, err := h.Store.ListHumans(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}
	resp := listResponse{Users: make([]userJSON, 0, len(accounts)), GateSince: accountgate.Since().Format(time.RFC3339)}
	if n, err := h.Store.CountDeletedStillOpen(r.Context()); err == nil {
		resp.DeletedStillOpen = &n
	}
	for _, a := range accounts {
		u := userJSON{Email: a.Email}
		if a.Name != "" {
			n := a.Name
			u.Name = &n
		}
		if a.HubUserID != "" {
			id := a.HubUserID
			u.HubUserID = &id
		}
		resp.Users = append(resp.Users, u)
	}
	writeJSON(w, http.StatusOK, resp)
}

type syncRequest struct {
	HubUserID string          `json:"hub_user_id"`
	Name      json.RawMessage `json:"name"` // absent = intact, null = effacé
	Email     *string         `json:"email"`
	Deleted   bool            `json:"deleted"`
	// RevokeSessions : coupe les sessions sans toucher au compte (« se déconnecter partout »,
	// changement de mot de passe, CONTRAT-HUB §3.8).
	RevokeSessions bool `json:"revoke_sessions"`
	// Cause : `compte_efface` avec deleted, la personne supprime son compte : ce qui n'est qu'à elle est effacé, pas seulement fermé (fiche 139).
	Cause string `json:"cause"`
}

// Effaceur efface une personne. effacement.ErrEncoreMembre : rien n'est fait.
type Effaceur interface {
	Personne(ctx context.Context, userID, hubUserID string) error
}

// Sync : POST /api/hub/users/sync.
func (h *Handler) Sync(w http.ResponseWriter, r *http.Request) {
	var req syncRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_payload"})
		return
	}
	req.HubUserID = strings.TrimSpace(req.HubUserID)
	if _, err := uuid.Parse(req.HubUserID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_payload", "hint": "hub_user_id must be a uuid"})
		return
	}
	var email *string
	if req.Email != nil {
		e := strings.ToLower(strings.TrimSpace(*req.Email))
		if _, err := mail.ParseAddress(e); err != nil || len(e) > 255 || !strings.Contains(e, "@") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_payload", "hint": "email is invalid"})
			return
		}
		email = &e
	}
	setName := len(req.Name) > 0
	var name *string
	if setName && string(req.Name) != "null" {
		var n string
		if err := json.Unmarshal(req.Name, &n); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_payload", "hint": "name must be a string or null"})
			return
		}
		n = strings.TrimSpace(n)
		if len(n) > 255 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_payload", "hint": "name too long"})
			return
		}
		name = &n
	}

	acct, err := h.Store.FindByHubUserID(r.Context(), req.HubUserID)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "user_not_in_app"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}

	if req.Deleted && req.Cause == effacement.CompteEfface {
		h.effacerPersonne(w, r, acct)
		return
	}

	// Un compte supprimé ne reprend pas vie : nom ou email poussés après coup = compte absent.
	if acct.Deleted && (setName || email != nil) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "user_not_in_app"})
		return
	}

	// Idempotent : "updated" dit si quelque chose a réellement changé.
	updated := false
	nameChanges := setName && ((name == nil && acct.Name != "") || (name != nil && *name != acct.Name))
	emailChanges := email != nil && *email != strings.ToLower(acct.Email)
	if nameChanges || emailChanges {
		var emailArg *string
		if emailChanges {
			emailArg = email
		}
		if err := h.Store.UpdateIdentity(r.Context(), acct.ID, nameChanges, name, emailArg); err != nil {
			if errors.Is(err, ErrEmailTaken) {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "email_conflict"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
			return
		}
		updated = true
	}
	if req.Deleted && !acct.Deleted {
		if err := h.Store.Revoke(r.Context(), acct.ID); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
			return
		}
		updated = true
	}
	if req.RevokeSessions && !req.Deleted {
		n, err := h.Store.RevokeSessions(r.Context(), acct.ID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
			return
		}
		if n > 0 {
			updated = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"updated": updated})
}

func (h *Handler) effacerPersonne(w http.ResponseWriter, r *http.Request, acct *Account) {
	if h.Effaceur == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "effacement_indisponible"})
		return
	}
	// Fermé d'abord : si la suite échoue, la personne n'entre déjà plus.
	if !acct.Deleted {
		if err := h.Store.Revoke(r.Context(), acct.ID); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
			return
		}
	}
	switch err := h.Effaceur.Personne(r.Context(), acct.ID, acct.HubUserID); {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]bool{"updated": true, "deleted": true})
	case errors.Is(err, effacement.ErrEncoreMembre):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "encore_membre"})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "effacement_incomplet"})
	}
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

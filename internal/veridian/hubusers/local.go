package hubusers

// Accès local d'un compte NON relié au Hub (parente, 29/11/2026, connexion par le Hub seul, CONTRAT-HUB §6bis.8.0.1).
//
// Pourquoi : un compte relié se ferme par POST /api/hub/users/sync {deleted:true}, retrouvé par son hub_user_id (fiche 89).
// Un compte local d'avant le Hub n'en a pas : aucune route ne pouvait le fermer (mesuré le 29/11 sur deux comptes locaux de
// Robert). Cette route le trouve par son adresse, SEULEMENT s'il n'est pas relié (relié : 409, passer par sync), et :
//   - enabled=false : sessions coupées, users.hub_deleted_at posé (la même garde qu'un compte supprimé au Hub, accountgate :
//     aucune session ne s'ouvre, aucune ne vaut). Rien n'est effacé, les appartenances restent.
//   - enabled=true : hub_deleted_at levé, le compte rouvre.
// Le motif est obligatoire et la décision est journalisée (une ligne structurée par appel, Loki) : c'est la ligne d'audit.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"strings"
)

// LocalAccount : un compte trouvé par son adresse.
type LocalAccount struct {
	ID     string
	Email  string
	Linked bool
	Closed bool
}

// LocalStore : lecture et bascule de l'accès local.
type LocalStore interface {
	FindByEmail(ctx context.Context, email string) (*LocalAccount, error)
	CloseLocal(ctx context.Context, userID string) (sessions int64, err error)
	ReopenLocal(ctx context.Context, userID string) error
}

// FindByEmail : compte humain de cette adresse, casse ignorée. ErrNotFound sinon.
func (s *SQLStore) FindByEmail(ctx context.Context, email string) (*LocalAccount, error) {
	var a LocalAccount
	err := s.DB.QueryRowContext(ctx, `SELECT id, email, hub_user_id IS NOT NULL, hub_deleted_at IS NOT NULL FROM users
		WHERE type = 'user' AND lower(email) = lower($1)`, email).Scan(&a.ID, &a.Email, &a.Linked, &a.Closed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// CloseLocal coupe les sessions et pose hub_deleted_at, dans une transaction, sur un compte non relié seulement.
func (s *SQLStore) CloseLocal(ctx context.Context, userID string) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id = $1`, userID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	up, err := tx.ExecContext(ctx, `UPDATE users SET hub_deleted_at = COALESCE(hub_deleted_at, NOW()), updated_at = NOW()
		WHERE id = $1 AND hub_user_id IS NULL`, userID)
	if err != nil {
		return 0, err
	}
	if k, _ := up.RowsAffected(); k != 1 {
		return 0, ErrNotFound
	}
	return n, tx.Commit()
}

// ReopenLocal lève hub_deleted_at, sur un compte non relié seulement.
func (s *SQLStore) ReopenLocal(ctx context.Context, userID string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE users SET hub_deleted_at = NULL, updated_at = NOW()
		WHERE id = $1 AND hub_user_id IS NULL`, userID)
	if err != nil {
		return err
	}
	if k, _ := res.RowsAffected(); k != 1 {
		return ErrNotFound
	}
	return nil
}

type localAccessRequest struct {
	Email   string `json:"email"`
	Enabled *bool  `json:"enabled"`
	Reason  string `json:"reason"`
}

// LocalAccess : POST /api/hub/users/local-access {email, enabled, reason}.
func (h *Handler) LocalAccess(w http.ResponseWriter, r *http.Request) {
	if h.Local == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
		return
	}
	var req localAccessRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_payload"})
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if _, err := mail.ParseAddress(email); err != nil || !strings.Contains(email, "@") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_payload", "hint": "email is invalid"})
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if req.Enabled == nil || reason == "" || len(reason) > 500 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_payload", "hint": "enabled (bool) and reason (1-500) are required"})
		return
	}
	acct, err := h.Local.FindByEmail(r.Context(), email)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "user_not_in_app"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}
	if acct.Linked {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "compte_relie",
			"hint": "compte relié au Hub : il se ferme par POST /api/hub/users/sync {hub_user_id, deleted:true}"})
		return
	}
	out := map[string]any{"email": acct.Email, "enabled": *req.Enabled, "changed": false}
	switch {
	case !*req.Enabled && !acct.Closed:
		n, err := h.Local.CloseLocal(r.Context(), acct.ID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
			return
		}
		out["changed"], out["sessions_revoked"] = true, n
	case *req.Enabled && acct.Closed:
		if err := h.Local.ReopenLocal(r.Context(), acct.ID); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
			return
		}
		out["changed"] = true
	}
	if h.Audit != nil {
		h.Audit(acct.Email, *req.Enabled, out["changed"] == true, reason)
	}
	writeJSON(w, http.StatusOK, out)
}

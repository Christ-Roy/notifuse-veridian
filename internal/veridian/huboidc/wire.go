package huboidc

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/veridian/adresseprouvee"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// defaultIssuer : émetteur de production du Hub fournisseur OIDC (OIDC-FOURNISSEUR.md).
const defaultIssuer = "https://app.veridian.site/oidc"

func init() {
	platform.Register(platform.Capability{
		Name: "huboidc",
		Wire: func(h platform.Host) error {
			clientID := os.Getenv("VERIDIAN_OIDC_CLIENT_ID")
			secret := os.Getenv("VERIDIAN_OIDC_CLIENT_SECRET")
			if clientID == "" || secret == "" {
				// Pas encore inscrit : aucune route OIDC, la connexion locale reste celle d'avant.
				h.Logger().Info("huboidc: inactif, client OIDC du Hub non configuré")
				return nil
			}
			if h.DB() == nil {
				// Assemblage de test sans base : rien à servir.
				return nil
			}
			if h.Mux() == nil {
				return errors.New("huboidc: mux absent")
			}
			base := strings.TrimSuffix(h.Config().APIEndpoint, "/")
			p, err := NewProvider(Config{
				Issuer:       envOr("VERIDIAN_OIDC_ISSUER", defaultIssuer),
				ClientID:     clientID,
				ClientSecret: secret,
				RedirectURI:  base + "/veridian/oidc/callback",
				// Inscrite au Hub pour ce client (hub oidc-client list).
				PostLogoutURI: base + loginPath,
			})
			if err != nil {
				return err
			}
			us := h.UserService()
			if us == nil {
				return errors.New("huboidc: service utilisateur absent")
			}
			hd := &Handlers{
				P:        p,
				Accounts: &SQLAccounts{DB: h.DB(), Log: h.Logger()},
				Mint: func(ctx context.Context, email string) (string, error) {
					auth, err := us.CreateAutoLoginSession(ctx, email)
					if err != nil {
						return "", err
					}
					return auth.Token, nil
				},
				Attester: func(ctx context.Context, userID, email string) {
					if err := adresseprouvee.Noter(ctx, h.DB(), userID, email); err != nil {
						h.Logger().WithField("error", err.Error()).Warn("huboidc: attestation de l'adresse non gardée")
					}
				},
				Secure: strings.HasPrefix(base, "https://"),
				Log:    h.Logger(),
			}
			hd.Mount(h.Mux())
			return nil
		},
	})
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// SQLAccounts lit et écrit les comptes de la base système. Lecture par hub_user_id, jamais par adresse seule
// (fiche 89) ; l'adresse ne sert qu'à relier un compte non relié, sur preuve du Hub.
type SQLAccounts struct {
	DB  *sql.DB
	Log logger.Logger
}

// ByHubUserID : le compte humain relié à cette personne du Hub.
func (s *SQLAccounts) ByHubUserID(ctx context.Context, hubUserID string) (Account, error) {
	var a Account
	err := s.DB.QueryRowContext(ctx, `SELECT id, email, hub_user_id, hub_deleted_at IS NOT NULL
		FROM users WHERE hub_user_id = $1 AND type = 'user'`, hubUserID).Scan(&a.UserID, &a.Email, &a.HubUserID, &a.Closed)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, ErrNoAccount
	}
	return a, err
}

// ByEmail : le compte humain de cette adresse (casse ignorée), relié ou non. Deux comptes qui ne diffèrent que par la casse : ErrAmbiguous avec leurs
// identifiants, jamais un choix.
func (s *SQLAccounts) ByEmail(ctx context.Context, email string) (Account, error) {
	// hub_user_id est un UUID : le comparer à '' sans ::text fait échouer la requête (du 11/12/2026 au 02/01/2027, aucun compte non relié n'entrait).
	rows, err := s.DB.QueryContext(ctx, `SELECT id, email, COALESCE(hub_user_id::text, ''), hub_deleted_at IS NOT NULL
		FROM users WHERE type = 'user' AND lower(email) = lower($1) ORDER BY id LIMIT 3`, strings.TrimSpace(email))
	if err != nil {
		return Account{}, err
	}
	defer func() { _ = rows.Close() }()
	var found []Account
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.UserID, &a.Email, &a.HubUserID, &a.Closed); err != nil {
			return Account{}, err
		}
		found = append(found, a)
	}
	if err := rows.Err(); err != nil {
		return Account{}, err
	}
	switch len(found) {
	case 0:
		return Account{}, ErrNoAccount
	case 1:
		return found[0], nil
	}
	refus := &Refusal{Reason: ReasonAmbiguous}
	for _, a := range found {
		refus.UserIDs = append(refus.UserIDs, a.UserID)
	}
	return Account{}, refus
}

// Workspaces : les espaces actifs de ces comptes, pour dire QUI est gêné sans écrire d'adresse.
func (s *SQLAccounts) Workspaces(ctx context.Context, userIDs []string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT w.workspace_id FROM user_workspaces w LEFT JOIN veridian_plan p ON p.workspace_id = w.workspace_id
		WHERE w.user_id::text = ANY($1) AND p.deleted_at IS NULL ORDER BY 1 LIMIT 20`, pq.Array(userIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// Link écrit hub_user_id sur un compte non relié et non supprimé. Un compte déjà relié ne bouge jamais (fiche 80).
func (s *SQLAccounts) Link(ctx context.Context, userID, hubUserID string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE users SET hub_user_id = $2, updated_at = NOW()
		WHERE id = $1 AND type = 'user' AND hub_user_id IS NULL AND hub_deleted_at IS NULL`, userID, hubUserID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoAccount
	}
	if s.Log != nil {
		s.Log.WithField("audit", "huboidc_lien").Info("huboidc : lien posé sur un compte non relié")
	}
	return nil
}

// RevokeSessions coupe toutes les sessions du compte (déconnexion back-channel).
func (s *SQLAccounts) RevokeSessions(ctx context.Context, userID string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id = $1`, userID)
	return err
}

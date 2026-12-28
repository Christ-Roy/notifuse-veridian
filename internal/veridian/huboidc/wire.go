package huboidc

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"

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

// ByEmail : le compte humain de cette adresse (casse ignorée), relié ou non.
func (s *SQLAccounts) ByEmail(ctx context.Context, email string) (Account, error) {
	var a Account
	err := s.DB.QueryRowContext(ctx, `SELECT id, email, COALESCE(hub_user_id, ''), hub_deleted_at IS NOT NULL
		FROM users WHERE type = 'user' AND lower(email) = lower($1)
		ORDER BY (hub_user_id IS NOT NULL) DESC LIMIT 1`, strings.TrimSpace(email)).Scan(&a.UserID, &a.Email, &a.HubUserID, &a.Closed)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, ErrNoAccount
	}
	return a, err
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

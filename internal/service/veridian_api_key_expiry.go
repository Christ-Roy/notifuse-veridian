package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Clé d'espace À DURÉE (29/12/2026, demande de la session infra : « pas de clé valable 10 ans pour un travail de 25 jours »). La date de fin est
// signée dans la clé : passé ce jour, chaque porte la refuse (401), sans révocation à faire ni session à garder en vie. Sans durée demandée,
// rien ne change (10 ans).

// ErrVeridianAPIKeyExpiryUnsupported : le service d'authentification branché ne sait pas dater une clé.
var ErrVeridianAPIKeyExpiryUnsupported = errors.New("expiring API keys are not available on this instance")

// veridianAPIKeySigner est rempli par *AuthService ; hors de domain.AuthService pour ne pas élargir l'interface amont.
type veridianAPIKeySigner interface {
	VeridianAPIAuthTokenUntil(user *domain.User, until time.Time) (string, error)
}

// VeridianAPIAuthTokenUntil signe une clé d'API qui cesse de valoir à `until`.
func (s *AuthService) VeridianAPIAuthTokenUntil(user *domain.User, until time.Time) (string, error) {
	if user == nil || user.Type != domain.UserTypeAPIKey {
		return "", errors.New("not an API key user")
	}
	if err := s.ensureSecret(); err != nil {
		return "", err
	}
	now := time.Now()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, UserClaims{
		UserID: user.ID, Email: user.Email, Type: string(domain.UserTypeAPIKey),
		RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(until), IssuedAt: jwt.NewNumericDate(now), NotBefore: jwt.NewNumericDate(now)},
	}).SignedString(s.cachedSecret)
}

// VeridianCreateExpiringAPIKey crée une clé d'espace comme CreateAPIKey (mêmes droits exigés de l'appelant), datée. La clé longue que CreateAPIKey
// fabrique au passage n'est ni rendue ni écrite.
func (s *WorkspaceService) VeridianCreateExpiringAPIKey(ctx context.Context, workspaceID, emailPrefix string, days int) (token, email string, until time.Time, err error) {
	if err := domain.VeridianCheckAPIKeyDays(days); err != nil {
		return "", "", time.Time{}, err
	}
	signer, ok := s.authService.(veridianAPIKeySigner)
	if !ok {
		return "", "", time.Time{}, ErrVeridianAPIKeyExpiryUnsupported // avant toute création
	}
	if _, email, err = s.CreateAPIKey(ctx, workspaceID, emailPrefix); err != nil {
		return "", "", time.Time{}, err
	}
	user, err := s.userRepo.GetUserByEmail(ctx, email)
	if err != nil {
		return "", "", time.Time{}, fmt.Errorf("API key %s created but not readable, revoke it: %w", email, err)
	}
	until = time.Now().UTC().AddDate(0, 0, days).Truncate(time.Second)
	if token, err = signer.VeridianAPIAuthTokenUntil(user, until); err != nil {
		return "", "", time.Time{}, fmt.Errorf("API key %s created but not signed, revoke it: %w", email, err)
	}
	return token, email, until, nil
}

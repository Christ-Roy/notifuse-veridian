package service

// Session d'emprunt (CONTRAT-HUB §6bis.8.3) : un administrateur de plateforme entre chez un client depuis le Hub
// (`hub open`). La session ouverte expire au plus tard à expire_le du Hub, en base comme dans le JWT ; jamais au-delà
// de la durée ordinaire. Fichier Veridian : CreateAutoLoginSession (entrée ordinaire) reste intouché.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// ErrEmpruntExpire : fin d'emprunt nulle ou déjà passée, aucune session.
var ErrEmpruntExpire = errors.New("emprunt expiré")

// CreateAutoLoginSessionUntil ouvre la session du client pour un emprunt, bornée à until.
func (s *UserService) CreateAutoLoginSessionUntil(ctx context.Context, email string, until time.Time) (*domain.AuthResponse, error) {
	now := time.Now()
	if until.IsZero() || !until.After(now) {
		return nil, ErrEmpruntExpire
	}
	if email == "" {
		return nil, fmt.Errorf("email required")
	}
	user, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	expiresAt := now.Add(s.sessionExpiry)
	if until.Before(expiresAt) {
		expiresAt = until
	}
	session := &domain.Session{ID: generateID(), UserID: user.ID, ExpiresAt: expiresAt, CreatedAt: now}
	if err := s.repo.CreateSession(ctx, session); err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	token := s.authService.GenerateUserAuthToken(user, session.ID, expiresAt)
	if token == "" {
		return nil, fmt.Errorf("failed to generate auth token")
	}
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"evenement":  "emprunt.session",
			"user_id":    user.ID,
			"session_id": session.ID,
			"expire_le":  expiresAt.UTC().Format(time.RFC3339),
		}).Info("emprunt : session du client ouverte, bornée")
	}
	return &domain.AuthResponse{Token: token, User: *user, ExpiresAt: expiresAt}, nil
}

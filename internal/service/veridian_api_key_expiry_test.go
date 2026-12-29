package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/logger"
)

var expirySecret = []byte("secret-de-test-assez-long-pour-hs256")

func expirySigner(err error) *AuthService {
	return NewAuthService(AuthServiceConfig{GetSecret: func() ([]byte, error) { return expirySecret, err }, Logger: logger.NewLogger()})
}

func parseKey(token string) (*UserClaims, error) {
	c := &UserClaims{}
	_, err := jwt.ParseWithClaims(token, c, func(*jwt.Token) (interface{}, error) { return expirySecret, nil })
	return c, err
}

func TestVeridianAPIAuthTokenUntil(t *testing.T) {
	key := &domain.User{ID: "u1", Email: "lots@x.fr", Type: domain.UserTypeAPIKey}
	until := time.Now().Add(48 * time.Hour)
	token, err := expirySigner(nil).VeridianAPIAuthTokenUntil(key, until)
	require.NoError(t, err)
	c, err := parseKey(token)
	require.NoError(t, err)
	assert.Equal(t, "u1", c.UserID)
	assert.Equal(t, "lots@x.fr", c.Email)
	assert.Equal(t, string(domain.UserTypeAPIKey), c.Type)
	assert.WithinDuration(t, until, c.ExpiresAt.Time, time.Second)

	// Le jour passé : la même vérification que celle des portes refuse.
	token, err = expirySigner(nil).VeridianAPIAuthTokenUntil(key, time.Now().Add(-time.Second))
	require.NoError(t, err)
	_, err = parseKey(token)
	require.ErrorIs(t, err, jwt.ErrTokenExpired)

	_, err = expirySigner(nil).VeridianAPIAuthTokenUntil(&domain.User{ID: "h", Type: domain.UserTypeUser}, until)
	require.Error(t, err, "jamais une session humaine par ce chemin")
	_, err = expirySigner(nil).VeridianAPIAuthTokenUntil(nil, until)
	require.Error(t, err)
	_, err = expirySigner(errors.New("coffre muet")).VeridianAPIAuthTokenUntil(key, until)
	require.Error(t, err)
}

// authWithExpiry : le faux service d'authentification, plus la vraie signature datée.
type authWithExpiry struct {
	*mocks.MockAuthService
	signer *AuthService
}

func (a authWithExpiry) VeridianAPIAuthTokenUntil(u *domain.User, until time.Time) (string, error) {
	return a.signer.VeridianAPIAuthTokenUntil(u, until)
}

func TestVeridianCreateExpiringAPIKey(t *testing.T) {
	ctx := context.Background()
	build := func(t *testing.T, role string) (*WorkspaceService, *mocks.MockUserRepository, *mocks.MockWorkspaceRepository, *mocks.MockAuthService) {
		ctrl := gomock.NewController(t)
		repo, users, auth := mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockUserRepository(ctrl), mocks.NewMockAuthService(ctrl)
		auth.EXPECT().AuthenticateUserForWorkspace(ctx, "ws").Return(ctx, &domain.User{ID: "chef"}, nil, nil).AnyTimes()
		repo.EXPECT().GetUserWorkspace(ctx, "chef", "ws").Return(&domain.UserWorkspace{UserID: "chef", WorkspaceID: "ws", Role: role}, nil).AnyTimes()
		return &WorkspaceService{repo: repo, userRepo: users, authService: authWithExpiry{auth, expirySigner(nil)}, logger: logger.NewLogger(),
			config: &config.Config{APIEndpoint: "https://mail.exemple.fr"}}, users, repo, auth
	}

	t.Run("60 jours", func(t *testing.T) {
		s, users, repo, auth := build(t, "owner")
		var created *domain.User
		users.EXPECT().CreateUser(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, u *domain.User) error { created = u; return nil })
		repo.EXPECT().AddUserToWorkspace(ctx, gomock.Any()).Return(nil)
		auth.EXPECT().GenerateAPIAuthToken(gomock.Any()).Return("cle-de-dix-ans")
		users.EXPECT().GetUserByEmail(ctx, "lots@mail.exemple.fr").DoAndReturn(func(context.Context, string) (*domain.User, error) { return created, nil })
		token, email, until, err := s.VeridianCreateExpiringAPIKey(ctx, "ws", "lots", 60)
		require.NoError(t, err)
		assert.Equal(t, "lots@mail.exemple.fr", email)
		assert.NotEqual(t, "cle-de-dix-ans", token, "la clé longue ne sort jamais")
		assert.WithinDuration(t, time.Now().AddDate(0, 0, 60), until, time.Minute)
		c, err := parseKey(token)
		require.NoError(t, err)
		assert.Equal(t, created.ID, c.UserID)
		assert.True(t, c.ExpiresAt.Time.Equal(until))
	})
	t.Run("un simple membre est refusé, rien n'est créé", func(t *testing.T) {
		s, _, _, _ := build(t, "member")
		_, _, _, err := s.VeridianCreateExpiringAPIKey(ctx, "ws", "lots", 60)
		var denied *domain.ErrUnauthorized
		require.ErrorAs(t, err, &denied)
	})
	t.Run("durée hors bornes, rien n'est créé", func(t *testing.T) {
		s, _, _, _ := build(t, "owner")
		for _, d := range []int{-1, 0, domain.VeridianAPIKeyMaxDays + 1} {
			_, _, _, err := s.VeridianCreateExpiringAPIKey(ctx, "ws", "lots", d)
			require.Error(t, err, d)
		}
	})
	t.Run("signature datée absente : refusé avant toute création, jamais une clé longue", func(t *testing.T) {
		s, _, _, auth := build(t, "owner")
		s.authService = auth
		_, _, _, err := s.VeridianCreateExpiringAPIKey(ctx, "ws", "lots", 60)
		require.ErrorIs(t, err, ErrVeridianAPIKeyExpiryUnsupported)
	})
}

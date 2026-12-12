package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// La session d'emprunt ne survit JAMAIS à expire_le : ni en base, ni dans le JWT (§6bis.8.3).
func TestCreateAutoLoginSessionUntil_NeSurvitPasAExpireLe(t *testing.T) {
	mockRepo, mockAuth, svc, _ := setupUserTest(t)
	until := time.Now().Add(20 * time.Minute) // bien avant la durée ordinaire (24 h)
	user := &domain.User{ID: "u-client", Email: "client@x.test"}

	mockRepo.EXPECT().GetUserByEmail(gomock.Any(), "client@x.test").Return(user, nil)
	var enBase time.Time
	mockRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, s *domain.Session) error {
		enBase = s.ExpiresAt
		return nil
	})
	var dansLeJWT time.Time
	mockAuth.EXPECT().GenerateUserAuthToken(user, gomock.Any(), gomock.Any()).DoAndReturn(func(_ *domain.User, _ string, exp time.Time) string {
		dansLeJWT = exp
		return "jwt"
	})

	resp, err := svc.CreateAutoLoginSessionUntil(context.Background(), "client@x.test", until)
	require.NoError(t, err)
	assert.False(t, enBase.After(until), "session en base au-delà d'expire_le : %v > %v", enBase, until)
	assert.False(t, dansLeJWT.After(until), "JWT au-delà d'expire_le : %v > %v", dansLeJWT, until)
	assert.False(t, resp.ExpiresAt.After(until))
}

// expire_le au-delà de la durée ordinaire : la durée ordinaire l'emporte (jamais plus long qu'une entrée normale).
func TestCreateAutoLoginSessionUntil_JamaisPlusLongQueLOrdinaire(t *testing.T) {
	mockRepo, mockAuth, svc, _ := setupUserTest(t)
	user := &domain.User{ID: "u", Email: "c@x.test"}
	mockRepo.EXPECT().GetUserByEmail(gomock.Any(), "c@x.test").Return(user, nil)
	mockRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil)
	mockAuth.EXPECT().GenerateUserAuthToken(user, gomock.Any(), gomock.Any()).Return("jwt")

	resp, err := svc.CreateAutoLoginSessionUntil(context.Background(), "c@x.test", time.Now().Add(72*time.Hour))
	require.NoError(t, err)
	assert.True(t, resp.ExpiresAt.Before(time.Now().Add(24*time.Hour+time.Minute)))
}

// expire_le passé ou nul : aucune session, aucun appel à la base.
func TestCreateAutoLoginSessionUntil_EmpruntPasseRefuse(t *testing.T) {
	_, _, svc, _ := setupUserTest(t)
	for _, until := range []time.Time{{}, time.Now().Add(-time.Second)} {
		_, err := svc.CreateAutoLoginSessionUntil(context.Background(), "c@x.test", until)
		assert.True(t, errors.Is(err, ErrEmpruntExpire), "until=%v err=%v", until, err)
	}
}

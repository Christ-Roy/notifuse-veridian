package service

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"
)

// Une clé d'API ne se connecte jamais par code : ni envoi de code, ni session, ni vérification.
func TestVeridianCodeRefuseLesClesAPI(t *testing.T) {
	mockRepo, _, service, _ := setupUserTest(t)
	cle := &domain.User{ID: "cle-1", Email: "cle@exemple.test", Type: domain.UserTypeAPIKey}

	mockRepo.EXPECT().GetUserByEmail(gomock.Any(), cle.Email).Return(cle, nil).Times(2)

	code, err := service.SignIn(context.Background(), domain.SignInInput{Email: cle.Email})
	require.Error(t, err)
	require.Empty(t, code)

	resp, err := service.VerifyCode(context.Background(), domain.VerifyCodeInput{Email: cle.Email, Code: "123456"})
	require.Error(t, err)
	require.Nil(t, resp)
}

package service

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/require"
)

// ctxInterneTest : contexte d'un appel interne (SystemCallKey). Les tests de validation et de stockage des abonnements
// l'utilisent ; le contrôle de droit a ses propres tests ci-dessous.
func ctxInterneTest() context.Context {
	return context.WithValue(context.Background(), domain.SystemCallKey, true)
}

// Sans authentificateur et sans appel interne, aucune route d'abonnement ne touche au dépôt.
func TestVeridianAbonnementsRefusentSansControle(t *testing.T) {
	mockRepo, _, _, service, ctrl := setupWebhookSubscriptionTest(t)
	defer ctrl.Finish()
	// Aucun EXPECT sur mockRepo : un appel au dépôt ferait échouer le test.
	_ = mockRepo

	_, err := service.List(context.Background(), "ws1")
	require.Error(t, err)

	_, err = service.Create(context.Background(), "ws1", "nom", "https://exemple.test/h", []string{"x"}, nil)
	require.Error(t, err)

	err = service.Delete(context.Background(), "ws1", "id1")
	require.Error(t, err)

	err = service.VerifieDroitEcriture(context.Background(), "ws1")
	require.Error(t, err)
}

// Un appel interne garde son passage.
func TestVeridianAbonnementsInternesPassent(t *testing.T) {
	err := (&WebhookSubscriptionService{}).exigeDroit(ctxInterneTest(), "ws1", domain.PermissionTypeWrite)
	require.NoError(t, err)
}

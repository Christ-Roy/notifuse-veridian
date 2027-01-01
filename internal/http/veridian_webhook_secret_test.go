package http

import (
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/require"
)

// Une lecture ne rend jamais le secret ; l'original reste intact pour la livraison des signatures.
func TestVeridianMasqueSecret(t *testing.T) {
	original := &domain.WebhookSubscription{ID: "w1", Secret: "whsec_c2VjcmV0"}
	rendu := veridianMasqueSecret(original)

	require.NotEqual(t, original.Secret, rendu.Secret)
	require.NotContains(t, rendu.Secret, "c2VjcmV0")
	require.Equal(t, "whsec_c2VjcmV0", original.Secret, "l'abonnement d'origine ne doit pas être modifié")

	liste := veridianMasqueSecrets([]*domain.WebhookSubscription{original, nil})
	require.Len(t, liste, 2)
	require.NotContains(t, liste[0].Secret, "c2VjcmV0")
	require.Nil(t, liste[1])
}

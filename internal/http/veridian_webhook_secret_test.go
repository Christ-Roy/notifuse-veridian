package http

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/stretchr/testify/require"
)

// En lecture seule, le secret est masqué ; l'original reste intact pour la livraison des signatures.
func TestVeridianMasqueSecrets(t *testing.T) {
	original := &domain.WebhookSubscription{ID: "w1", Secret: "whsec_c2VjcmV0"}
	liste := veridianMasqueSecrets([]*domain.WebhookSubscription{original, nil})

	require.Len(t, liste, 2)
	require.Equal(t, veridianSecretMasque, liste[0].Secret)
	require.Equal(t, "w1", liste[0].ID)
	require.Nil(t, liste[1])
	require.Equal(t, "whsec_c2VjcmV0", original.Secret, "l'abonnement d'origine ne doit pas être modifié")
}

// Le bouton « copier le secret » de la console doit copier le vrai secret : qui peut modifier le lit, les autres non.
func TestVeridianSecretsSelonDroit(t *testing.T) {
	h := &WebhookSubscriptionHandler{service: service.NewWebhookSubscriptionService(nil, nil, nil, logger.NewLogger())}
	subs := []*domain.WebhookSubscription{{ID: "w1", Secret: "whsec_c2VjcmV0"}}

	sansDroit := h.veridianSecretsSelonDroit(context.Background(), "ws1", subs)
	require.Equal(t, veridianSecretMasque, sansDroit[0].Secret)

	avecDroit := h.veridianSecretsSelonDroit(context.WithValue(context.Background(), domain.SystemCallKey, true), "ws1", subs)
	require.Equal(t, "whsec_c2VjcmV0", avecDroit[0].Secret)
}

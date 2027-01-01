package http

import (
	"context"

	"github.com/Notifuse/notifuse/internal/domain"
)

// veridianSecretMasque : ce qu'une lecture rend à la place du secret de signature à qui ne peut pas modifier les abonnements.
const veridianSecretMasque = "whsec_********"

// veridianSecretsSelonDroit rend le secret à qui peut modifier les abonnements (personne, IA ou clé : il pourrait le
// régénérer, et la console a un bouton « copier le secret ») et le masque à un accès en lecture seule.
func (h *WebhookSubscriptionHandler) veridianSecretsSelonDroit(ctx context.Context, workspaceID string, subs []*domain.WebhookSubscription) []*domain.WebhookSubscription {
	if h.service.VerifieDroitEcriture(ctx, workspaceID) == nil {
		return subs
	}
	return veridianMasqueSecrets(subs)
}

// veridianMasqueSecrets rend des copies sans leur secret. Les originaux ne sont pas modifiés.
func veridianMasqueSecrets(subs []*domain.WebhookSubscription) []*domain.WebhookSubscription {
	rendus := make([]*domain.WebhookSubscription, 0, len(subs))
	for _, s := range subs {
		if s == nil {
			rendus = append(rendus, nil)
			continue
		}
		copie := *s
		copie.Secret = veridianSecretMasque
		rendus = append(rendus, &copie)
	}
	return rendus
}

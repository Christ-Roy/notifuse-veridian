package http

import "github.com/Notifuse/notifuse/internal/domain"

// veridianSecretMasque : ce qu'une lecture rend à la place du secret de signature. Le secret n'est montré qu'à la
// création et à la régénération (seules réponses où l'appelant en a besoin pour vérifier les signatures).
const veridianSecretMasque = "whsec_********"

// veridianMasqueSecret rend une copie de l'abonnement sans son secret. L'original n'est pas modifié.
func veridianMasqueSecret(sub *domain.WebhookSubscription) *domain.WebhookSubscription {
	if sub == nil {
		return nil
	}
	copie := *sub
	copie.Secret = veridianSecretMasque
	return &copie
}

// veridianMasqueSecrets applique veridianMasqueSecret à une liste.
func veridianMasqueSecrets(subs []*domain.WebhookSubscription) []*domain.WebhookSubscription {
	rendus := make([]*domain.WebhookSubscription, 0, len(subs))
	for _, s := range subs {
		rendus = append(rendus, veridianMasqueSecret(s))
	}
	return rendus
}

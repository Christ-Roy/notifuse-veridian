package app

import (
	"context"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
)

// veridianBlocageInscription nomme ce qui bloque une personne à l'inscription : le même prédicat que la garde finale de la file (Bloque), puis
// l'opposition, qui s'annule autrement. bloque rend vrai avec une erreur : l'erreur remonte, l'inscription est refusée plutôt que mal annoncée.
func veridianBlocageInscription(
	bloque func(ctx context.Context, workspaceID, email string) (bool, error),
	motif func(ctx context.Context, workspaceID, email string) (string, error),
) service.VeridianEnrollBlocage {
	return func(ctx context.Context, workspaceID, email string) (string, error) {
		b, err := bloque(ctx, workspaceID, email)
		if err != nil || !b {
			return "", err
		}
		if m, err := motif(ctx, workspaceID, email); err == nil && m == "opposed" {
			return domain.VeridianEnrollReasonOpposed, nil
		}
		return domain.VeridianEnrollReasonReplied, nil
	}
}

package service

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/internal/domain"
)

// veridianExigeDroit authentifie l'appelant pour un espace, puis vérifie le droit qu'il porte sur la ressource.
// Une personne, une IA ou une clé d'API ont les droits qu'on leur a donnés, ni plus ni moins : même contrôle pour tous,
// aucune confirmation ajoutée. Les appels internes qui contournent l'authentification (SystemCallKey) ne passent pas
// par ce contrôle : leurs appelants ne changent pas.
func veridianExigeDroit(
	ctx context.Context,
	auth domain.AuthService,
	workspaceID string,
	ressource domain.PermissionResource,
	permission domain.PermissionType,
) (context.Context, error) {
	ctx, _, userWorkspace, err := auth.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return ctx, fmt.Errorf("failed to authenticate user for workspace: %w", err)
	}
	if userWorkspace == nil || !userWorkspace.HasPermission(ressource, permission) {
		return ctx, domain.NewPermissionError(
			ressource,
			permission,
			fmt.Sprintf("Insufficient permissions: %s access to %s required", permission, ressource),
		)
	}
	return ctx, nil
}

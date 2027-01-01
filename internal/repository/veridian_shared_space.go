package repository

import (
	"context"
	"errors"

	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
	pkgDatabase "github.com/Notifuse/notifuse/pkg/database"
)

// Un espace de la base partagée n'a pas de base à créer ni à retirer (fiche 119, étape 4) : naître, c'est une ligne de
// placement ; disparaître, c'est une marque, puis l'effacement de ses lignes par le chef (sharedspace.Sweep).

// veridianSharedBorn place un nouvel espace dans la base partagée si le réglage le demande. done = false : base dédiée.
func (r *workspaceRepository) veridianSharedBorn(ctx context.Context, workspaceID string) (done bool, err error) {
	if !pkgDatabase.VeridianSharedNew(workspaceID) {
		return false, nil
	}
	p, ok := r.connectionManager.(interface {
		VeridianSharedReady(ctx context.Context, workspaceID string) error
	})
	if !ok {
		return true, errors.New("base partagée : gestionnaire de connexions inattendu")
	}
	if err := p.VeridianSharedReady(ctx, workspaceID); err != nil {
		return true, err
	}
	return true, sharedspace.Born(ctx, r.systemDB, workspaceID)
}

// veridianSharedErase marque l'espace supprimé s'il vit dans la base partagée.
func (r *workspaceRepository) veridianSharedErase(ctx context.Context, workspaceID string) (done bool, err error) {
	if !pkgDatabase.VeridianSharedEnabled() {
		return false, nil
	}
	done, err = sharedspace.Erase(ctx, r.systemDB, workspaceID)
	if done && r.connectionManager != nil {
		_ = r.connectionManager.CloseWorkspaceConnection(workspaceID)
	}
	return done, err
}

// VeridianIsShared dit si l'espace vit dans la base partagée.
func (r *workspaceRepository) VeridianIsShared(ctx context.Context, workspaceID string) (bool, error) {
	p, ok := r.connectionManager.(veridianPlacement)
	if !ok {
		return false, nil
	}
	return p.VeridianIsShared(ctx, workspaceID)
}

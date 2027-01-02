package service

import (
	"context"
	"fmt"
	"sync/atomic"
)

// VeridianCorbeilleCampagne range une campagne avant sa suppression (fiche 137). En erreur, la suppression ne doit pas continuer.
type VeridianCorbeilleCampagne func(ctx context.Context, workspaceID, broadcastID string) error

var corbeilleCampagne atomic.Pointer[VeridianCorbeilleCampagne]

// SetVeridianCorbeilleCampagne branche (ou retire, avec nil) la corbeille des campagnes.
func SetVeridianCorbeilleCampagne(f VeridianCorbeilleCampagne) {
	if f == nil {
		corbeilleCampagne.Store(nil)
		return
	}
	corbeilleCampagne.Store(&f)
}

func veridianJeterCampagne(ctx context.Context, workspaceID, broadcastID string) error {
	f := corbeilleCampagne.Load()
	if f == nil {
		return nil
	}
	if err := (*f)(ctx, workspaceID, broadcastID); err != nil {
		return fmt.Errorf("broadcast not deleted, it could not be kept in the trash: %w", err)
	}
	return nil
}

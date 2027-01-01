package repository

import (
	"context"
	"database/sql"
)

// veridianLockQueue sérialise la mise en file avec la suppression d'un profil d'envoi (exclusif). Base dédiée : le verrou de table de l'amont.
// Base partagée (fiche 119) : la table est celle de TOUS les clients. Le verrou de table y arrêterait leurs prises en charge et leurs mises en
// file pendant qu'un seul supprime un profil ; un verrou consultatif sur l'espace ne fait attendre que lui. Clé de 64 bits : deux espaces ne
// tombent pas sur la même.
func (r *EmailQueueRepository) veridianLockQueue(ctx context.Context, tx *sql.Tx, workspaceID string, exclusif bool) error {
	shared := false
	if p, ok := r.workspaceRepo.(veridianPlacement); ok {
		var err error
		if shared, err = p.VeridianIsShared(ctx, workspaceID); err != nil {
			return err
		}
	}
	q := `LOCK TABLE email_queue IN ROW EXCLUSIVE MODE`
	switch {
	case shared && exclusif:
		q = `SELECT pg_advisory_xact_lock(hashtextextended('veridian_email_queue:' || $1, 0))`
	case shared:
		q = `SELECT pg_advisory_xact_lock_shared(hashtextextended('veridian_email_queue:' || $1, 0))`
	case exclusif:
		q = `LOCK TABLE email_queue IN SHARE MODE`
	}
	var args []any
	if shared {
		args = append(args, workspaceID)
	}
	_, err := tx.ExecContext(ctx, q, args...)
	return err
}

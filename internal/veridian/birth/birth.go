// Package birth pose les réglages d'un espace neuf que l'upstream laisse éteints et que tout client attend allumés.
package birth

import (
	"context"
	"database/sql"
)

// Defaults allume, à la naissance seulement, les relances dans le fil du premier mail (Robert, 12/10/2026, fiche 65). Mesuré le 02/01/2027 par un
// envoi réel : le réglage était posé à la main espace par espace, donc tout nouvel inscrit envoyait ses relances hors conversation. Un choix déjà
// écrit n'est jamais remplacé, et un espace existant ne change pas : sa campagne en cours garde la forme que son client connaît.
func Defaults(ctx context.Context, db *sql.DB, workspaceID string) error {
	_, err := db.ExecContext(ctx, `UPDATE workspaces SET settings = jsonb_set(settings, '{veridian_thread_followups}', 'true'::jsonb)
		WHERE id = $1 AND NOT jsonb_exists(settings, 'veridian_thread_followups')`, workspaceID)
	return err
}

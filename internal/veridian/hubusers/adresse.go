package hubusers

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// FreeDeletedAddress : la personne d'un compte SUPPRIMÉ au Hub se réinscrit avec la même adresse (02/01/2027, fiche 89). L'ancienne fiche rend
// l'adresse et garde tout le reste : son hub_user_id, sa marque de suppression, ses espaces et leur délai de purge. La nouvelle personne part de zéro.
// Ne touche qu'une fiche humaine, reliée au Hub, marquée supprimée, et d'une AUTRE personne : tout autre porteur garde son adresse, et l'appelant
// répond 409 comme avant. L'appelant ne l'emploie que si le Hub atteste l'adresse. Rend l'id de l'ancienne fiche, vide si rien n'a bougé.
func (s *SQLStore) FreeDeletedAddress(ctx context.Context, hubUserID, email string) (string, error) {
	email = strings.TrimSpace(email)
	if hubUserID == "" || email == "" {
		return "", nil
	}
	var old string
	err := s.DB.QueryRowContext(ctx, `
		UPDATE users SET email = 'supprime+' || id || '@compte-supprime.invalid', updated_at = NOW()
		WHERE lower(email) = lower($1) AND type = 'user' AND hub_deleted_at IS NOT NULL
		  AND COALESCE(hub_user_id::text, '') NOT IN ('', lower($2::text))
		  AND NOT EXISTS (SELECT 1 FROM users n WHERE n.hub_user_id::text = lower($2::text))
		RETURNING id`, email, hubUserID).Scan(&old)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return old, err
}

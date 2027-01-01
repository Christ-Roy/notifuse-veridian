package recontact

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/opposition"
)

// Auteur (fiche 132, décision du 01/01/2027) : une personne, une IA ou une clé d'API ont les mêmes droits. L'historique
// garde l'auteur et son genre : « personne » ou « cle ». Une clé d'API n'est plus refusée.

// GenreDe rend le genre d'un auteur : « cle » pour une clé d'API (et donc une IA qui pilote par clé), « personne » sinon.
func GenreDe(u *domain.User) string {
	if u != nil && u.Type == domain.UserTypeAPIKey {
		return "cle"
	}
	return "personne"
}

// PoseDate pose la date « Recontacter à partir du… » d'une personne qui a répondu. Refus : opposition (ErrOpposee),
// aucune réponse rangée (ErrPasDeReponse). Ne lève rien, n'envoie rien.
func PoseDate(ctx context.Context, db *sql.DB, email string, jour time.Time, par, genre string, at time.Time) error {
	email = strings.ToLower(strings.TrimSpace(email))
	par = strings.TrimSpace(par)
	if email == "" || par == "" {
		return errors.New("email et auteur requis")
	}
	opposed, err := opposition.Active(ctx, db, email)
	if err != nil {
		return err
	}
	if opposed {
		return ErrOpposee
	}
	var rangee bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM veridian_contact_reply WHERE contact_email = $1 AND reply_type = 'human')`, email).Scan(&rangee); err != nil {
		return err
	}
	if !rangee {
		return ErrPasDeReponse
	}
	jourDate := time.Date(jour.Year(), jour.Month(), jour.Day(), 0, 0, 0, 0, time.UTC)
	_, err = db.ExecContext(ctx, `INSERT INTO veridian_contact_recontact (contact_email, recontact_a, pose_par, pose_par_genre, pose_le)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT ON CONSTRAINT veridian_contact_recontact_pk DO UPDATE SET
			recontact_a = EXCLUDED.recontact_a, pose_par = EXCLUDED.pose_par, pose_par_genre = EXCLUDED.pose_par_genre, pose_le = EXCLUDED.pose_le`,
		email, jourDate, par, genre, at.UTC())
	return err
}

// RetirePoseDate retire la date posée. Sans effet si aucune date n'est posée.
func RetirePoseDate(ctx context.Context, db *sql.DB, email string) error {
	_, err := db.ExecContext(ctx, `DELETE FROM veridian_contact_recontact WHERE contact_email = $1`, strings.ToLower(strings.TrimSpace(email)))
	return err
}

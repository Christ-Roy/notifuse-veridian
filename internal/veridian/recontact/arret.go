package recontact

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// Arret : les envois automatiques vers cette personne sont arrêtés parce qu'elle a écrit (fiche 136). Le : son dernier message, ou la date
// gardée si sa fiche a été effacée depuis. La levée (contacts.lever) les reprend.
type Arret struct {
	Le time.Time `json:"le"`
}

// requeteArret : même règle que le prédicat Bloque, l'opposition mise à part (elle a son propre avis).
var requeteArret = `SELECT x.le FROM (SELECT (` + recueSQL + `) AS le) x
	WHERE x.le IS NOT NULL AND NOT EXISTS (SELECT 1 FROM veridian_contact_levee l WHERE l.contact_email = $1 AND l.reponse_vue_le >= x.le)`

// ArretDe rend l'arrêt d'une personne, nil si rien ne l'arrête.
func ArretDe(ctx context.Context, db Requete, email string) (*Arret, error) {
	var le sql.NullTime
	err := db.QueryRowContext(ctx, requeteArret, strings.ToLower(strings.TrimSpace(email))).Scan(&le)
	if err == sql.ErrNoRows || (err == nil && !le.Valid) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &Arret{Le: le.Time.UTC()}, nil
}

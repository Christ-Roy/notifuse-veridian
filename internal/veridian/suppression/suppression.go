// Package suppression dit si une adresse est morte (rebond dur) ou plaignante dans un espace, toutes
// listes et tous envois confondus, pour la garde finale de la file (queue.SetVeridianSuppressionChecker).
//
// Pourquoi (24/12/2026) : un rebond dur n'était reporté que sur la ligne de liste du message rebondi,
// et une séquence sans liste passait la garde. 9 relances sont parties en décembre vers des adresses
// déjà en rebond dur. Même définition que le réservoir (rebond dur = bounce_type « hard… ») : un
// rebond temporaire ne bloque pas.
package suppression

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"

	"github.com/Notifuse/notifuse/internal/service/queue"
	"github.com/Notifuse/notifuse/internal/veridian/opposition"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/internal/veridian/refus"
)

// Connector ouvre la base d'un espace.
type Connector interface {
	GetConnection(ctx context.Context, workspaceID string) (*sql.DB, error)
}

// Commune : la liste commune des adresses mortes (internal/veridian/adressesmortes, fiche 124). Rend le motif, "" si l'adresse n'y est pas.
type Commune interface {
	Morte(ctx context.Context, adresse string) (string, error)
}

var commune atomic.Pointer[Commune]

// SetCommon branche la liste commune. Sans elle, seul l'espace est consulté.
func SetCommon(c Commune) { commune.Store(&c) }

// Checker lit les rebonds durs et plaintes d'une adresse dans la base de l'espace, puis la liste commune.
type Checker struct{ WS Connector }

// suppressedSQL : « complained » prime sur « bounced ». Index utilisés : contact_lists (email),
// message_history (contact_email).
var suppressedSQL = `
	SELECT reason FROM (
		SELECT CASE status WHEN 'complained' THEN 'complained' ELSE 'bounced' END AS reason
		  FROM contact_lists WHERE email = $1 AND status IN ('bounced', 'complained')
		UNION ALL
		SELECT CASE WHEN complained_at IS NOT NULL THEN 'complained' ELSE 'bounced' END
		  FROM message_history WHERE contact_email = $1
		   AND (complained_at IS NOT NULL OR (bounced_at IS NOT NULL AND bounce_type ILIKE 'hard%'))
		UNION ALL
		SELECT CASE motif WHEN 'plainte' THEN 'complained' ELSE 'bounced' END
		  FROM veridian_refus WHERE empreinte = ` + refus.EmpreinteSQL("$1::text") + ` AND motif IN ('plainte', 'rebond')
	) s ORDER BY CASE reason WHEN 'complained' THEN 0 ELSE 1 END LIMIT 1`

// Suppressed rend « opposed », « complained », « bounced » ou "".
func (c Checker) Suppressed(ctx context.Context, workspaceID, email string) (string, error) {
	db, err := c.WS.GetConnection(ctx, workspaceID)
	if err != nil {
		return "", err
	}
	// Fiche 131 : une opposition (« ne m'écrivez plus ») prime sur tout, et ne se lève que par une personne.
	if opposed, err := opposition.Active(ctx, db, strings.ToLower(strings.TrimSpace(email))); err != nil || opposed {
		if err != nil {
			return "", err
		}
		return "opposed", nil
	}
	var reason string
	err = db.QueryRowContext(ctx, suppressedSQL, email).Scan(&reason)
	if !errors.Is(err, sql.ErrNoRows) {
		return reason, err
	}
	// Morte ailleurs : même effet qu'un rebond ici. Une lecture en échec remonte, l'appelant réessaie plutôt que d'écrire à l'aveugle.
	if c := commune.Load(); c != nil && *c != nil {
		if motif, err := (*c).Morte(ctx, email); err != nil || motif == "" {
			return "", err
		}
		return "bounced", nil
	}
	return "", nil
}

func init() {
	platform.Register(platform.Capability{Name: "suppression", Wire: func(h platform.Host) error {
		repo := h.WorkspaceRepository()
		if repo == nil {
			return nil // assemblage de test sans dépôt
		}
		queue.SetVeridianSuppressionChecker(Checker{WS: repo})
		return nil
	}})
}

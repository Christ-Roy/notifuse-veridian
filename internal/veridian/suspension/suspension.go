// Package suspension dit au moteur d'envoi si un espace est suspendu (fiche 138). Une lecture par espace, gardée 15 secondes.
package suspension

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/service/queue"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
)

const garde = 15 * time.Second

type etat struct {
	suspendu bool
	jusqu    time.Time
}

// Lecteur lit la base système.
type Lecteur struct {
	DB *sql.DB

	mu    sync.Mutex
	connu map[string]etat
}

// Suspended : vrai quel que soit le motif (facturation, organisation, décision). Un espace sans plan n'est pas suspendu.
func (l *Lecteur) Suspended(ctx context.Context, ws string) (bool, error) {
	l.mu.Lock()
	e, ok := l.connu[ws]
	l.mu.Unlock()
	if ok && time.Now().Before(e.jusqu) {
		return e.suspendu, nil
	}
	var s bool
	err := l.DB.QueryRowContext(ctx, `SELECT status = 'suspended' FROM veridian_plan WHERE workspace_id = $1`, ws).Scan(&s)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.connu == nil {
		l.connu = map[string]etat{}
	}
	l.connu[ws] = etat{suspendu: s, jusqu: time.Now().Add(garde)}
	return s, nil
}

func init() {
	platform.Register(platform.Capability{Name: "suspension", Wire: func(h platform.Host) error {
		if h.DB() == nil {
			return nil // assemblage de test sans base
		}
		queue.SetVeridianSuspensionReader(&Lecteur{DB: h.DB()})
		return nil
	}})
}

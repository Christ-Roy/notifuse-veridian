package sharedspace

import (
	"database/sql"
	"time"

	"github.com/Notifuse/notifuse/pkg/logger"
)

// slowWait : au-delà de cette attente moyenne, un client le sent à l'écran.
const slowWait = 250 * time.Millisecond

// Waits mesure, d'un relevé au suivant, les emprunts qui ont attendu une connexion de la base partagée. Les connexions y sont communes : un
// plafond trop bas ralentit TOUS les clients sans aucune erreur (épreuve du 01/01/2027 : 20 connexions prises sur 20, et rien ne le disait).
type Waits struct {
	count    int64
	duration time.Duration
	started  bool
}

// Report s'annonce une fois, puis écrit une ligne s'il y a eu attente, rien sinon. Avertissement si l'attente moyenne se voit.
func (w *Waits) Report(s sql.DBStats, log logger.Logger) {
	if !w.started { // « aucune attente » ne se croit que si l'on sait que la mesure tourne
		w.started = true
		log.WithField("plafond", s.MaxOpenConnections).Info("base partagée : attente des connexions mesurée chaque minute")
	}
	n, d := s.WaitCount-w.count, s.WaitDuration-w.duration
	w.count, w.duration = s.WaitCount, s.WaitDuration
	if n <= 0 {
		return
	}
	mean := d / time.Duration(n)
	l := log.WithField("attentes", n).WithField("attente_moyenne_ms", mean.Milliseconds()).
		WithField("prises", s.InUse).WithField("plafond", s.MaxOpenConnections)
	if mean >= slowWait {
		l.Warn("base partagée : les clients attendent une connexion, relever VERIDIAN_SHARED_MAX_CONNECTIONS (fiche 119)")
		return
	}
	l.Info("base partagée : des emprunts ont attendu une connexion")
}

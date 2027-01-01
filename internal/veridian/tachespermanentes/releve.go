// Package tachespermanentes relève les tâches qui ne doivent jamais s'arrêter (fiche 133).
//
// Une tâche permanente (recalcul des segments, relève des réponses redirigées) tourne sans fin pour chaque espace. Comme toute
// tâche, elle passe en « failed » après quelques échecs, et rien ne la relançait : la panne de base du 09/11/2026 a arrêté le
// recalcul des segments de vingt clients pendant huit semaines, sans un mot. Une heure après un échec, elle repart.
package tachespermanentes

import (
	"context"
	"database/sql"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Types : les tâches sans fin. Une campagne ou une construction de segment a une fin : son échec reste un échec, jamais relevé ici.
var Types = []string{"process_contact_segment_queue", "check_segment_recompute", "veridian_reply_forward_retry"}

const (
	cadence = time.Hour
	// ecart sépare deux reprises : après une panne générale, tous les espaces repartiraient ensemble et prendraient toutes les connexions.
	ecart = 2 * time.Minute
	// repos : une tâche qui vient d'échouer n'est pas reprise dans la foulée.
	repos = 30 * time.Minute
)

// Les dates de la table tasks sont sans fuseau, en UTC.
const sqlReleve = `WITH mortes AS (
	SELECT id, row_number() OVER (ORDER BY updated_at, id) - 1 AS rang
	FROM tasks
	WHERE status = 'failed' AND type = ANY($1) AND updated_at < (now() AT TIME ZONE 'utc') - $2 * interval '1 second'
)
UPDATE tasks t
SET status = 'pending', retry_count = 0, timeout_after = NULL,
	updated_at = now() AT TIME ZONE 'utc',
	next_run_after = (now() AT TIME ZONE 'utc') + m.rang * $3 * interval '1 second'
FROM mortes m
WHERE t.id = m.id AND t.status = 'failed'
RETURNING t.workspace_id, t.type`

// Relevee : une tâche remise en marche.
type Relevee struct{ Espace, Type string }

// Relever remet en marche les tâches permanentes en échec, une toutes les deux minutes.
func Relever(ctx context.Context, db *sql.DB) ([]Relevee, error) {
	rows, err := db.QueryContext(ctx, sqlReleve, pq.Array(Types), repos.Seconds(), ecart.Seconds())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Relevee
	for rows.Next() {
		var r Relevee
		if err := rows.Scan(&r.Espace, &r.Type); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Veilleur relève toutes les heures, sur l'exemplaire qui mène seulement.
type Veilleur struct {
	DB    *sql.DB
	Leads func() bool
	Log   logger.Logger
	Every time.Duration
}

// Run tourne jusqu'à l'arrêt. Le premier tour attend une cadence : au démarrage, aucun exemplaire n'est encore élu.
func (v *Veilleur) Run(ctx context.Context) {
	every := v.Every
	if every <= 0 {
		every = cadence
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			v.Tour(ctx)
		}
	}
}

// Tour : une relève. Chaque tâche relevée laisse une ligne : une relève qui revient chaque heure est une vraie panne.
func (v *Veilleur) Tour(ctx context.Context) {
	if v.Leads == nil || !v.Leads() {
		return
	}
	relevees, err := Relever(ctx, v.DB)
	if err != nil {
		v.Log.WithField("error", err.Error()).Error("Tâches permanentes : relève impossible")
		return
	}
	for _, r := range relevees {
		v.Log.WithFields(map[string]interface{}{"workspace_id": r.Espace, "type": r.Type}).Warn("Tâche permanente en échec, remise en marche")
	}
}

func init() {
	var v *Veilleur
	platform.Register(platform.Capability{
		Name: "tachespermanentes",
		Wire: func(h platform.Host) error {
			if h.DB() == nil {
				h.Logger().Warn("Tâches permanentes : relève éteinte, application assemblée sans base")
				return nil
			}
			v = &Veilleur{DB: h.DB(), Leads: h.IsLeader, Log: h.Logger()}
			return nil
		},
		Start: func(ctx context.Context, _ platform.Host) error {
			if v != nil {
				v.Run(ctx)
			}
			return nil
		},
	})
}

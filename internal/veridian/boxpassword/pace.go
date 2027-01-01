package boxpassword

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// paceMinutes : attente après le 1er, le 2e, le 3e refus de suite, puis après chacun des suivants. Google bloque un compte trop souvent refusé.
var paceMinutes = []int64{2, 10, 30, 60}

const (
	paceSlack  = 30 * time.Second // la relève passe toutes les 30 s : sans cette marge, un passage tombé une seconde trop tôt en saute un entier
	paceBudget = 5 * time.Second
)

// Pace espace les relèves d'une boîte dont le serveur refuse le mot de passe (queue.VeridianBoxGate). Seul un refus l'espace : une coupure ou un
// serveur muet garde son rythme.
type Pace struct {
	DB     func(ctx context.Context, workspaceID string) (*sql.DB, error)
	Secret string
	Log    logger.Logger
}

// credential : ce que la boîte présente au serveur. Un réglage enregistré de nouveau, même identique, est un geste du client : il relance.
func (p Pace) credential(box *domain.Integration) string {
	s := box.IMAPSettings
	return fingerprint(p.Secret, strings.Join([]string{s.Address(), s.Username, s.Password, box.UpdatedAt.UTC().Format(time.RFC3339Nano)}, "\x00"))
}

func (p Pace) with(ctx context.Context, ws string, box *domain.Integration, what string, do func(context.Context, *sql.DB) error) {
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), paceBudget)
	defer stop()
	db, err := p.DB(ctx, ws)
	if err == nil {
		err = do(ctx, db)
	}
	if err != nil {
		p.Log.WithFields(map[string]interface{}{"workspace_id": ws, "integration_id": box.ID, "error": err.Error()}).Warn("Return inbox: " + what)
	}
}

// Due dit si la boîte peut être relevée, et si son dernier passage a été refusé. Base illisible : la boîte est relevée, comme avant.
func (p Pace) Due(ctx context.Context, ws string, box *domain.Integration) (due, refused bool) {
	due = true
	p.with(ctx, ws, box, "refusals unreadable, box polled", func(ctx context.Context, db *sql.DB) error {
		var wait bool
		err := db.QueryRowContext(ctx, `SELECT fingerprint = $2 AND next_try_at - make_interval(secs => $3) > clock_timestamp()
			FROM veridian_box_refusal WHERE integration_id = $1`, box.ID, p.credential(box), paceSlack.Seconds()).Scan(&wait)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read box refusal: %w", err)
		}
		due, refused = !wait, true
		return nil
	})
	return due, refused
}

// Refused compte un refus de suite et repousse le prochain passage.
func (p Pace) Refused(ctx context.Context, ws string, box *domain.Integration) {
	p.with(ctx, ws, box, "refusal not recorded", func(ctx context.Context, db *sql.DB) error {
		var n int
		var next time.Time
		err := db.QueryRowContext(ctx, `WITH suite AS (
				SELECT coalesce((SELECT refusals FROM veridian_box_refusal WHERE integration_id = $1 AND fingerprint = $2), 0) + 1 AS n)
			INSERT INTO veridian_box_refusal (integration_id, fingerprint, refusals, next_try_at)
			SELECT $1, $2, n, clock_timestamp() + make_interval(mins => ($3::int[])[LEAST(n, cardinality($3::int[]))]) FROM suite
			ON CONFLICT ON CONSTRAINT veridian_box_refusal_pkey DO UPDATE SET fingerprint = EXCLUDED.fingerprint, refusals = EXCLUDED.refusals,
				refused_at = clock_timestamp(), next_try_at = EXCLUDED.next_try_at
			RETURNING refusals, next_try_at`, box.ID, p.credential(box), pq.Array(paceMinutes)).Scan(&n, &next)
		if err != nil {
			return fmt.Errorf("record box refusal: %w", err)
		}
		// Fiche 134 : la boîte attend son rattrapage depuis ce premier refus. ON CONFLICT : la date ne bouge plus tant qu'un cycle
		// « rattrapé » n'a pas effacé l'attente (ni un nouveau mot de passe, ni un redémarrage ne la remettent à zéro).
		if _, err := db.ExecContext(ctx, `INSERT INTO veridian_box_catch_up (integration_id) VALUES ($1) ON CONFLICT DO NOTHING`, box.ID); err != nil {
			return fmt.Errorf("record catch-up wait: %w", err)
		}
		p.Log.WithFields(map[string]interface{}{"workspace_id": ws, "integration_id": box.ID, "refusals": n, "next_try_at": next.UTC().Format(time.RFC3339)}).
			Info("Return inbox: password refused, next poll postponed")
		return nil
	})
}

// Accepted remet le rythme à zéro : le serveur a accepté le mot de passe.
func (p Pace) Accepted(ctx context.Context, ws string, box *domain.Integration) {
	p.with(ctx, ws, box, "refusals not cleared", func(ctx context.Context, db *sql.DB) error {
		if _, err := db.ExecContext(ctx, `DELETE FROM veridian_box_refusal WHERE integration_id = $1`, box.ID); err != nil {
			return fmt.Errorf("clear box refusal: %w", err)
		}
		return nil
	})
}

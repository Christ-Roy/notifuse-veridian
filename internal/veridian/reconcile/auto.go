package reconcile

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/Notifuse/notifuse/pkg/logger"
)

// Réparation automatique (102, leader seul). Un passage horaire par espace : contrôles, puis
// application des seuls écarts dont la réparation est DÉTERMINISTE (même donnée stockée, même
// résultat, aucun jugement), puis rejeu du contrôle concerné (même preuve que Resolve).
// Ce qui relève d'un jugement (rattachement probable, remise à zéro voulue, réponse humaine
// à interpréter, liste d'exclusion repérée à son nom) reste à la main.

// AutoEnvOff : coupe-circuit. VERIDIAN_RECONCILE_AUTO=off : plus aucun passage automatique.
const AutoEnvOff = "VERIDIAN_RECONCILE_AUTO"

const (
	// AutoEvery : cadence du passage, par espace.
	AutoEvery = time.Hour
	// AutoFirstDelay : premier passage, après le démarrage (laisse l'hôte finir de se monter).
	AutoFirstDelay = 3 * time.Minute
	// AutoBudget : délai maximal d'un passage sur un espace ; un espace lent ne retarde pas les autres.
	AutoBudget = 10 * time.Minute
	// AutoResidualGuard : un écart réparé automatiquement qui reste présent au rejeu n'est pas
	// réparé à nouveau pendant ce délai : il revient à la main (évite une boucle horaire sans fin).
	AutoResidualGuard = 24 * time.Hour
)

// autoSafeCauses : pour une action qui prend une cause (paramètre « cause »), les seules causes
// dont la règle est une donnée stockée sans jugement. Hors de cette table : manuel.
//   - exit_contacts / terminal_enrolled : statut de liste « rebondi » ou « plainte », explicite.
//   - exit_contacts / unsubscribed_enrolled : statut de liste « désinscrit », explicite.
//   - cancel_queue_entries / queue_suppressed : même statut de liste, sur les envois en file.
//
// Exclus à dessein : replied_enrolled et queue_replied (la réponse humaine est une classification),
// excluded_enrolled et queue_excluded (une liste « exclue » se repère à son nom), queue_already_sent
// (un contact réinscrit après une remise à zéro peut être voulu : le contrôle le dit lui-même).
var autoSafeCauses = map[string]map[string]bool{
	ActionExitContacts: {causeTerminal: true, causeUnsub: true},
	ActionCancelQueue:  {causeQueueSuppr: true},
}

// AutoSafe dit si la réparation proposée pour cet écart ouvert peut s'appliquer sans personne.
func AutoSafe(f Finding) bool {
	if f.ResolvedAt != nil || f.ProposedAction == nil {
		return false
	}
	a := f.ProposedAction
	switch a.Kind {
	case ActionReclassify, ActionRecountStats, ActionReplayBounces:
		// Reclassement : domaine certain (table de suffixes). Recalcul : compteurs dérivés des
		// inscriptions. Rejeu de rapport : même classement que la chaîne des rebonds en direct.
		return true
	case ActionExitContacts, ActionCancelQueue:
		cause, _ := a.Params["cause"].(string)
		return autoSafeCauses[a.Kind][cause]
	}
	// ActionLinkReplies et toute action inconnue : à la main.
	return false
}

// AutoEnabled : vrai sauf coupe-circuit.
func AutoEnabled() bool { return os.Getenv(AutoEnvOff) != "off" }

// AutoResult : ce qu'un passage automatique a fait sur un espace.
type AutoResult struct {
	WorkspaceID string        `json:"workspace_id"`
	Checks      int           `json:"checks"`
	Applied     int           `json:"applied"`  // réparés et clos (by auto, how applied_auto)
	Verified    int           `json:"verified"` // parmi eux, disparus au rejeu du contrôle
	Residual    int           `json:"residual"` // parmi eux, toujours présents au rejeu : à la main
	Failed      int           `json:"failed"`   // réparation en erreur (rien n'est clos)
	Skipped     int           `json:"skipped"`  // sûrs, mais réparés auto il y a peu et revenus : à la main
	Manual      int           `json:"manual"`   // ouverts, non sûrs : à la main
	Duration    time.Duration `json:"duration"`
}

// AutoRepair fait un passage automatique sur UN espace. Pas de droits d'utilisateur (c'est un
// processus) : le verrou par espace du service est tenu, comme pour Run et Resolve.
func (s *Service) AutoRepair(ctx context.Context, workspaceID string) (res AutoResult, err error) {
	res = AutoResult{WorkspaceID: workspaceID}
	start := time.Now()
	if !s.acquire(workspaceID) {
		return res, ErrBusy
	}
	defer s.release(workspaceID)
	defer func() { res.Duration = time.Since(start) }()

	eng, err := s.engine(ctx, workspaceID)
	if err != nil {
		return res, err
	}
	rep, err := eng.Run(ctx, nil)
	if err != nil {
		return res, err
	}
	res.Checks = len(rep.Checks)

	open, err := ListFindings(ctx, eng.DB, ListOptions{Limit: 500})
	if err != nil {
		return res, fmt.Errorf("lecture des écarts ouverts: %w", err)
	}
	ex := &Executor{DB: eng.DB, Time: s.Now, WorkspaceID: workspaceID, Bounces: s.Bounces}
	touched := map[string][]Finding{} // contrôle -> écarts réparés
	for _, f := range open {
		if !AutoSafe(f) {
			res.Manual++
			continue
		}
		again, err := s.residualRecently(ctx, eng, f)
		if err != nil {
			return res, err
		}
		if again {
			res.Skipped++
			continue
		}
		if err := ctx.Err(); err != nil {
			return res, err
		}
		out, err := ex.Apply(ctx, &f)
		if err != nil {
			res.Failed++
			s.logf(workspaceID).WithField("finding", f.SubjectRef).WithField("error", err.Error()).Warn("reconcile auto: réparation en échec, rien n'est clos")
			continue
		}
		if err := CloseFinding(ctx, eng.DB, f.ID, "auto", map[string]any{"how": "applied_auto", "action": f.ProposedAction.Kind, "result": out}, s.now()); err != nil {
			return res, err
		}
		res.Applied++
		touched[f.Check] = append(touched[f.Check], f)
	}

	// Preuve : on rejoue chaque contrôle touché. Un contrôle qui ne conclut pas ne juge rien.
	for check, fs := range touched {
		reports, found := RunChecks(ctx, eng.Env, []string{check})
		if len(reports) != 1 || reports[0].Status == StatusIncomplet {
			s.logf(workspaceID).WithField("check", check).Warn("reconcile auto: rejeu non abouti, réparations non vérifiées")
			continue
		}
		if _, err := SyncFindings(ctx, eng.DB, check, found[check], s.now()); err != nil {
			return res, fmt.Errorf("synchronisation après réparation: %w", err)
		}
		still := map[string]bool{}
		for _, g := range found[check] {
			still[g.SubjectRef] = true
		}
		for _, f := range fs {
			if !still[f.SubjectRef] {
				res.Verified++
				continue
			}
			res.Residual++
			if _, err := eng.DB.ExecContext(ctx, `UPDATE veridian_reconcile_finding SET resolution = resolution || '{"residual": true}'::jsonb WHERE id = $1`, f.ID); err != nil {
				return res, fmt.Errorf("marque du résidu: %w", err)
			}
		}
	}
	return res, nil
}

// residualRecently : cet écart a été réparé automatiquement, est revenu au rejeu, et sa réparation
// ne doit pas être refaite avant AutoResidualGuard.
func (s *Service) residualRecently(ctx context.Context, eng *Engine, f Finding) (bool, error) {
	var one int
	err := eng.DB.QueryRowContext(ctx, `SELECT 1 FROM veridian_reconcile_finding
		WHERE "check" = $1 AND subject_ref = $2 AND resolved_by = 'auto' AND resolution->>'how' = 'applied_auto'
		  AND resolution->>'residual' = 'true' AND resolved_at >= $3 LIMIT 1`,
		f.Check, f.SubjectRef, s.now().Add(-AutoResidualGuard)).Scan(&one)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return false, fmt.Errorf("garde des résidus: %w", err)
}

func (s *Service) logf(workspaceID string) logger.Logger {
	return s.log().WithField("workspace_id", workspaceID)
}

func (s *Service) log() logger.Logger {
	if s.Log == nil {
		return logger.NewLoggerWithLevel("disabled")
	}
	return s.Log
}

// AutoPlan : la boucle de fond. Un seul exemplaire la mène (Leads) ; les espaces passent un à la
// fois ; un échec sur un espace n'arrête pas les autres.
type AutoPlan struct {
	Leads  func() bool
	Spaces func(ctx context.Context) ([]string, error)
	Repair func(ctx context.Context, workspaceID string) (AutoResult, error)
	Log    logger.Logger
	Every  time.Duration
	First  time.Duration
}

// Pass : un passage sur chaque espace. Rien du tout si cet exemplaire ne mène pas.
func (p AutoPlan) Pass(ctx context.Context) {
	if !p.Leads() {
		return
	}
	ids, err := p.Spaces(ctx)
	if err != nil {
		p.log().WithField("error", err.Error()).Warn("reconcile auto: liste des espaces indisponible")
		return
	}
	for _, ws := range ids {
		if ctx.Err() != nil {
			return
		}
		if !p.Leads() { // leadership perdu en cours de passage : on cesse tout de suite
			p.log().Info("reconcile auto: cet exemplaire ne mène plus, passage interrompu")
			return
		}
		rctx, cancel := context.WithTimeout(ctx, AutoBudget)
		res, err := p.Repair(rctx, ws)
		cancel()
		l := p.log().WithFields(map[string]any{
			"workspace_id": ws, "checks": res.Checks, "applied": res.Applied, "verified": res.Verified,
			"residual": res.Residual, "failed": res.Failed, "skipped": res.Skipped, "manual": res.Manual,
			"duration_ms": res.Duration.Milliseconds(),
		})
		if err != nil {
			l.WithField("error", err.Error()).Warn("reconcile auto: passage échoué sur cet espace")
			continue
		}
		l.Info("reconcile auto: passage terminé pour cet espace")
	}
}

// Run tient la boucle jusqu'à l'annulation de ctx.
func (p AutoPlan) Run(ctx context.Context) {
	every, first := p.Every, p.First
	if every <= 0 {
		every = AutoEvery
	}
	if first <= 0 {
		first = AutoFirstDelay
	}
	timer := time.NewTimer(first)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			p.Pass(ctx)
			timer.Reset(every)
		}
	}
}

func (p AutoPlan) log() logger.Logger {
	if p.Log == nil {
		return logger.NewLoggerWithLevel("disabled")
	}
	return p.Log
}

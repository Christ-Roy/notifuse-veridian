package repository

import (
	"context"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/sharedtriggers"
)

// veridianPlacement : capacité du dépôt d'espaces, lue par assertion (les mocks ne l'ont pas : base dédiée).
type veridianPlacement interface {
	VeridianIsShared(ctx context.Context, workspaceID string) (bool, error)
}

func (r *AutomationRepository) veridianIsShared(ctx context.Context, workspaceID string) (bool, error) {
	p, ok := r.workspaceRepo.(veridianPlacement)
	if !ok {
		return false, nil
	}
	return p.VeridianIsShared(ctx, workspaceID)
}

// veridianPoserPartage : dans la base partagée, activer une automation écrit une ligne au lieu de créer un déclencheur
// (fiche 119). done = false : base dédiée, le chemin amont continue.
func (r *AutomationRepository) veridianPoserPartage(ctx context.Context, db sharedtriggers.Execer, workspaceID string, a *domain.Automation) (done bool, err error) {
	if done, err = r.veridianIsShared(ctx, workspaceID); err != nil || !done {
		return err != nil, err
	}
	gen, err := r.triggerGenerator.Generate(a)
	if err != nil {
		return true, err
	}
	kind := a.Trigger.EventKind
	if kind == "custom_event" && a.Trigger.CustomEventName != nil && *a.Trigger.CustomEventName != "" {
		kind += "." + *a.Trigger.CustomEventName
	}
	return true, sharedtriggers.Poser(ctx, db, sharedtriggers.Declencheur{
		AutomationID: a.ID, EventKind: kind, Condition: gen.WHENClause, RootNodeID: a.RootNodeID, Frequency: string(a.Trigger.Frequency),
	})
}

func (r *AutomationRepository) veridianRetirerPartage(ctx context.Context, db sharedtriggers.Execer, workspaceID, automationID string) (done bool, err error) {
	if done, err = r.veridianIsShared(ctx, workspaceID); err != nil || !done {
		return err != nil, err
	}
	return true, sharedtriggers.Retirer(ctx, db, automationID)
}

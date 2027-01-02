package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/effacement"
	"github.com/Notifuse/notifuse/internal/veridian/refussociete"
)

// Espaces qu'aucun signal n'efface : les témoins permanents et les espaces de la maison. Les effacer reste un geste d'administration.
var veridianJamaisEffaces = []string{"canary", "robertbrunon", "rbrunon", "brunon5robert"}

// ConfigureEffacement branche l'effacement immédiat demandé par le Hub (fiche 139). Sans lui, la route refuse : jamais un faux « effacé ».
func (s *veridianService) ConfigureEffacement(db *sql.DB) {
	s.effacement = &effacement.Registre{DB: db, Maison: []string{s.rootEmail, s.defaultCoOwnerEmail}}
}

// EffacerEspace efface tout de suite un espace, puis relit qu'il n'en reste rien. Rejouable : un arrêt en route se reprend au même endroit, la ligne
// de plan partant en dernier. nil : effacé et relu. effacement.ErrEnCours : fermé, ses lignes partagées partent encore.
func (s *veridianService) EffacerEspace(ctx context.Context, ws string, sig effacement.Signal) error {
	if s.effacement == nil {
		return errors.New("effacement non configuré")
	}
	if ws == "" || !sig.Immediat() {
		return effacement.ErrCouple
	}
	for _, p := range veridianJamaisEffaces {
		if strings.HasPrefix(ws, p) {
			return effacement.ErrProtege
		}
	}
	reste, err := s.effacement.Reste(ctx, ws)
	if err != nil {
		return err
	}
	if len(reste) == 0 {
		return s.effacementFini(ctx, ws, effacement.ErrAbsent)
	}
	if err := s.effacement.Juger(ctx, ws, sig); err != nil {
		return err
	}
	// Fermé d'abord : envois et accès coupés, même si la suite s'arrête en route. Aucun évènement : le Hub est l'appelant.
	plan, err := s.planRepo.Get(ctx, ws)
	if err != nil && !isNoPlan(err) {
		return err
	}
	if err == nil && plan != nil && plan.DeletedAt == nil {
		if err := s.planRepo.SoftDelete(ctx, ws, sig.Cause); err != nil {
			return err
		}
	}
	if sig.Cause == effacement.CompteEfface {
		if err := s.garderRefus(ctx, ws); err != nil {
			return fmt.Errorf("refus des prospects : %w", err)
		}
	}
	if err := s.effacement.FermerCles(ctx, ws); err != nil {
		return fmt.Errorf("clés : %w", err)
	}
	rootCtx, sessionID, _, err := s.ctxAsRoot(ctx)
	if err != nil {
		return err
	}
	defer s.cleanupSession(ctx, sessionID)
	if err := s.wipeOneTenant(ctx, rootCtx, ws); err != nil && !isNoPlan(err) {
		return err
	}
	if err := s.effacement.Traces(ctx, ws); err != nil {
		return err
	}
	if reste, err = s.effacement.Reste(ctx, ws); err != nil {
		return err
	}
	if len(reste) > 0 {
		return fmt.Errorf("effacement incomplet : %s", strings.Join(reste, ", "))
	}
	return s.effacementFini(ctx, ws, nil)
}

// garderRefus met à l'abri les refus des prospects avant que l'espace ne parte : sans eux, rien ne s'efface. Un espace dont l'enregistrement n'existe
// plus a déjà passé cette étape, lors d'un appel arrêté plus loin.
func (s *veridianService) garderRefus(ctx context.Context, ws string) error {
	espace, err := s.workspaceRepo.GetByID(ctx, ws)
	var absent *domain.ErrWorkspaceNotFound
	if errors.As(err, &absent) {
		return nil
	}
	if err != nil {
		return err
	}
	base, err := s.workspaceRepo.GetConnection(ctx, ws)
	if err != nil {
		return err
	}
	n, err := refussociete.Garder(ctx, s.effacement.DB, base, espace, s.effacement.Maison)
	if err == nil && s.logger != nil {
		s.logger.WithField("event", "refus_gardes").WithField("workspace_id", ws).WithField("refus", n).Info("Refus des prospects gardés avant l'effacement du compte")
	}
	return err
}

// effacementFini : la base à lui n'existe plus, et plus rien n'attend dans la base partagée.
func (s *veridianService) effacementFini(ctx context.Context, ws string, fini error) error {
	if err := s.baseEffacee(ctx, ws); err != nil {
		return err
	}
	encore, err := s.effacement.EnCours(ctx, ws)
	if err != nil {
		return err
	}
	if encore {
		return effacement.ErrEnCours
	}
	return fini
}

// baseEffacee échoue si la base de l'espace existe encore, ou si on ne sait pas le dire.
func (s *veridianService) baseEffacee(ctx context.Context, ws string) error {
	c, ok := s.workspaceRepo.(veridianDBExistenceChecker)
	if !ok {
		return nil
	}
	existe, err := c.VeridianWorkspaceDBExists(ctx, ws)
	if err != nil {
		return fmt.Errorf("base de l'espace : %w", err)
	}
	if existe {
		return fmt.Errorf("la base de l'espace %s existe encore", ws)
	}
	return nil
}

func isNoPlan(err error) bool {
	return errors.Is(err, sql.ErrNoRows) || (err != nil && strings.Contains(err.Error(), "not found"))
}

// SupprimerDiffere : la suppression récupérable demandée par le Hub avec sa cause. Rejouée, elle garde la première date.
func (s *veridianService) SupprimerDiffere(ctx context.Context, ws string, sig effacement.Signal) (*domain.SoftDeleteResponse, error) {
	plan, err := s.planRepo.Get(ctx, ws)
	if err != nil {
		return nil, err
	}
	if plan != nil && plan.DeletedAt != nil && plan.PurgeEligibleAt != nil {
		return &domain.SoftDeleteResponse{TenantID: ws, Status: string(domain.PlanStatusDeleted), DeletedAt: *plan.DeletedAt, PurgeEligibleAt: *plan.PurgeEligibleAt}, nil
	}
	return s.SoftDelete(ctx, domain.SoftDeleteInput{TenantID: ws, Reason: sig.Cause})
}

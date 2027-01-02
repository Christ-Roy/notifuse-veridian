package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/espacesuppr"
)

// SoftDeleteByOwner : la suppression demandée dans Mail par le propriétaire (fiche 135). Exactement celle du Hub : marque, envois
// arrêtés, données gardées. Demandée deux fois, elle garde la première date : la fenêtre de restauration ne se rejoue pas.
func (s *veridianService) SoftDeleteByOwner(ctx context.Context, workspaceID, hubUserID string) (time.Time, error) {
	plan, err := s.planRepo.Get(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && plan == nil) {
		return time.Time{}, espacesuppr.ErrSansPlan
	}
	if err != nil {
		return time.Time{}, err
	}
	if plan.DeletedAt != nil && plan.PurgeEligibleAt != nil {
		return *plan.PurgeEligibleAt, nil
	}
	resp, err := s.SoftDelete(ctx, domain.SoftDeleteInput{TenantID: workspaceID, Reason: "supprimé depuis Mail par son propriétaire", Origin: "mail", HubUserID: hubUserID})
	if err != nil {
		return time.Time{}, err
	}
	return resp.PurgeEligibleAt, nil
}

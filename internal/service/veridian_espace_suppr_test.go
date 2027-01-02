package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/espacesuppr"
)

// La suppression depuis Mail marque l'espace et dit au Hub d'où elle vient, qui l'a demandée et jusqu'à quand il se restaure. Aucun effacement :
// DeleteWorkspace n'est pas attendu, gomock échouerait.
func TestSoftDeleteByOwner(t *testing.T) {
	ctx := context.Background()
	t.Run("marque et prévient le Hub", func(t *testing.T) {
		svc, m := newVeridianService(t)
		m.planRepo.EXPECT().Get(ctx, "ws1").Return(&domain.VeridianPlan{WorkspaceID: "ws1"}, nil)
		m.planRepo.EXPECT().SoftDelete(ctx, "ws1", "supprimé depuis Mail par son propriétaire").Return(nil)
		m.emitter.EXPECT().Emit(ctx, domain.EventTenantSoftDeleted, "ws1", gomock.Any()).Do(func(_ context.Context, _ domain.VeridianEvent, _ string, d map[string]interface{}) {
			require.Equal(t, "mail", d["origin"])
			require.Equal(t, "hub-1", d["hub_user_id"])
			require.NotEmpty(t, d["purge_eligible_at"])
		})
		m.emitter.EXPECT().Emit(ctx, domain.EventTenantDeleted, "ws1", gomock.Any())
		until, err := svc.SoftDeleteByOwner(ctx, "ws1", "hub-1")
		require.NoError(t, err)
		require.WithinDuration(t, time.Now().Add(30*24*time.Hour), until, time.Minute)
	})
	t.Run("demandée deux fois : la première date tient, rien n'est rejoué", func(t *testing.T) {
		svc, m := newVeridianService(t)
		quand, purge := time.Now().Add(-10*24*time.Hour), time.Now().Add(20*24*time.Hour)
		m.planRepo.EXPECT().Get(ctx, "ws1").Return(&domain.VeridianPlan{WorkspaceID: "ws1", DeletedAt: &quand, PurgeEligibleAt: &purge}, nil)
		until, err := svc.SoftDeleteByOwner(ctx, "ws1", "hub-1")
		require.NoError(t, err)
		require.Equal(t, purge, until)
	})
	t.Run("sans plan, ou base en panne : refus, rien ne bouge", func(t *testing.T) {
		svc, m := newVeridianService(t)
		m.planRepo.EXPECT().Get(ctx, "ws1").Return(nil, sql.ErrNoRows)
		_, err := svc.SoftDeleteByOwner(ctx, "ws1", "")
		require.ErrorIs(t, err, espacesuppr.ErrSansPlan)
		m.planRepo.EXPECT().Get(ctx, "ws1").Return(nil, errors.New("base"))
		_, err = svc.SoftDeleteByOwner(ctx, "ws1", "")
		require.ErrorContains(t, err, "base")
	})
}

// Une suppression venue du Hub garde son message : ni origine, ni personne.
func TestSoftDelete_DuHub_SansOrigine(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.planRepo.EXPECT().SoftDelete(ctx, "ws1", "").Return(nil)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantSoftDeleted, "ws1", gomock.Any()).Do(func(_ context.Context, _ domain.VeridianEvent, _ string, d map[string]interface{}) {
		require.NotContains(t, d, "origin")
		require.NotContains(t, d, "hub_user_id")
	})
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantDeleted, "ws1", gomock.Any())
	_, err := svc.SoftDelete(ctx, domain.SoftDeleteInput{TenantID: "ws1"})
	require.NoError(t, err)
}

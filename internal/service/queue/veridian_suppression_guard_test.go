package queue

import (
	"context"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
)

type fakeSuppression struct {
	reason string
	err    error
	asked  []string
}

func (f *fakeSuppression) Suppressed(_ context.Context, _, email string) (string, error) {
	f.asked = append(f.asked, email)
	return f.reason, f.err
}

func suppressionWorker(t *testing.T, ctrl *gomock.Controller, queueRepo *mocks.MockEmailQueueRepository) (*EmailQueueWorker, *mocks.MockAutomationRepository, *mocks.MockContactListRepository, *mocks.MockVeridianContactReplyRepository, *[]string) {
	t.Helper()
	automationRepo := mocks.NewMockAutomationRepository(ctrl)
	contactListRepo := mocks.NewMockContactListRepository(ctrl)
	replyRepo := mocks.NewMockVeridianContactReplyRepository(ctrl)
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Info(gomock.Any()).AnyTimes()
	log.EXPECT().Warn(gomock.Any()).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	log.EXPECT().Debug(gomock.Any()).AnyTimes()
	w := NewEmailQueueWorker(queueRepo, mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockEmailServiceInterface(ctrl), mocks.NewMockMessageHistoryRepository(ctrl), DefaultWorkerConfig(), log)
	w.ctx = context.Background()
	w.SetAutomationSendGuard(automationRepo, contactListRepo, replyRepo)
	failed := &[]string{}
	w.SetCallbacks(nil, func(_ string, _ domain.EmailQueueSourceType, _, _, _ string, err error, permanent bool) {
		if permanent {
			*failed = append(*failed, err.Error())
		}
	})
	return w, automationRepo, contactListRepo, replyRepo, failed
}


// Une lecture en échec ne laisse pas partir l'envoi : la ligne est reportée (pas supprimée).
func TestAutomationFinalGuard_SuppressionLookupErrorRetries(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	w, automationRepo, _, replyRepo, failed := suppressionWorker(t, ctrl, queueRepo)
	SetVeridianSuppressionChecker(&fakeSuppression{err: context.DeadlineExceeded})
	t.Cleanup(func() { SetVeridianSuppressionChecker(nil) })
	entry := &domain.EmailQueueEntry{ID: "e1", SourceType: domain.EmailQueueSourceAutomation, SourceID: "auto-1", ContactEmail: "lead@gmail.com"}
	automationRepo.EXPECT().GetByID(gomock.Any(), "ws-1", "auto-1").Return(&domain.Automation{ID: "auto-1", Status: domain.AutomationStatusLive}, nil)
	replyRepo.EXPECT().Bloque(gomock.Any(), "ws-1", "lead@gmail.com").Return(false, nil)
	queueRepo.EXPECT().MarkAsFailed(gomock.Any(), "ws-1", "e1", gomock.Any(), gomock.Any()).Return(nil)
	if w.veridianAutomationSendAllowed(&domain.Workspace{ID: "ws-1"}, entry) {
		t.Fatal("lecture en échec : l'envoi doit attendre")
	}
	if len(*failed) != 0 {
		t.Fatalf("une lecture en échec ne sort pas le contact, reçu %v", *failed)
	}
}

// Une adresse saine passe ; sans lecteur branché, comportement d'avant.
func TestAutomationFinalGuard_CleanAddressPasses(t *testing.T) {
	for _, wired := range []bool{true, false} {
		ctrl := gomock.NewController(t)
		queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
		w, automationRepo, _, replyRepo, _ := suppressionWorker(t, ctrl, queueRepo)
		if wired {
			SetVeridianSuppressionChecker(&fakeSuppression{})
		}
		entry := &domain.EmailQueueEntry{ID: "e1", SourceType: domain.EmailQueueSourceAutomation, SourceID: "auto-1", ContactEmail: "lead@gmail.com"}
		automationRepo.EXPECT().GetByID(gomock.Any(), "ws-1", "auto-1").Return(&domain.Automation{ID: "auto-1", Status: domain.AutomationStatusLive}, nil)
		replyRepo.EXPECT().Bloque(gomock.Any(), "ws-1", "lead@gmail.com").Return(false, nil)
		if !w.veridianAutomationSendAllowed(&domain.Workspace{ID: "ws-1"}, entry) {
			t.Fatalf("adresse saine bloquée (lecteur branché=%v)", wired)
		}
		SetVeridianSuppressionChecker(nil)
		ctrl.Finish()
	}
}


package queue

import (
	"context"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
)

// Sans relèveur branché, rien ne change : pas de relève, pas de seconde lecture.
func TestVeridianReplyProbe_NoProbeChangesNothing(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	SetVeridianReplyProbe(nil)
	w := &EmailQueueWorker{ctx: context.Background(), contactReplyRepo: mocks.NewMockVeridianContactReplyRepository(ctrl)}
	entry := &domain.EmailQueueEntry{ID: "e1", NodeID: "j4", TemplateID: "tpl-relance", ContactEmail: "lead@gmail.com"}
	arrived, err := w.veridianReplyArrivedBeforeFollowUp("ws-1", fmAutomation(domain.AutomationStatusLive), entry)
	if arrived || err != nil {
		t.Fatalf("sans relèveur : (false, nil) attendu, reçu (%v, %v)", arrived, err)
	}
}

// Une relecture en échec après la relève est rendue à la garde (qui bloque et réessaie, comme ses autres lectures).
func TestVeridianReplyProbe_ReadErrorAfterProbeIsReturned(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	replyRepo := mocks.NewMockVeridianContactReplyRepository(ctrl)
	replyRepo.EXPECT().Bloque(gomock.Any(), "ws-1", "lead@gmail.com").Return(false, errors.New("pq: lecture"))
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	SetVeridianReplyProbe(&fakeReplyProbe{})
	t.Cleanup(func() { SetVeridianReplyProbe(nil) })
	w := &EmailQueueWorker{ctx: context.Background(), contactReplyRepo: replyRepo, logger: log}
	entry := &domain.EmailQueueEntry{ID: "e1", NodeID: "j4", TemplateID: "tpl-relance", ContactEmail: " Lead@Gmail.com "}
	if _, err := w.veridianReplyArrivedBeforeFollowUp("ws-1", fmAutomation(domain.AutomationStatusLive), entry); err == nil {
		t.Fatal("l'erreur de relecture doit remonter")
	}
}

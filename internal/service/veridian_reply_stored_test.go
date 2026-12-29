package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Une réponse du 14/11 lue le 28/12 : le signal porte la date de la réponse, et la personne sort de sa séquence.
func TestRecordStoredReply_SortLaPersonne(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()
	recu := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	det := domain.VeridianReplyDetection{IsReply: true, ContactEmail: "Prospect@Acme.fr", MatchType: domain.VeridianReplyMatchMessageID, MatchedMessageID: "envoi-1"}

	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "prospect@acme.fr").Return(false, nil)
	m.replyRepo.EXPECT().MarkReplied(gomock.Any(), replyWS, &domain.VeridianContactReply{
		ContactEmail: "prospect@acme.fr", RepliedAt: recu, MatchType: domain.VeridianReplyMatchMessageID, MatchedMessageID: "envoi-1", ReplyType: domain.VeridianReplyTypeHuman,
	}).Return(nil)
	m.timelineRepo.EXPECT().Create(gomock.Any(), replyWS, gomock.Any()).Return(nil).Times(2) // email.replied, automation.end
	ca := &domain.ContactAutomation{ID: "ca1", AutomationID: "auto1", ContactEmail: "prospect@acme.fr", Status: domain.ContactAutomationStatusActive}
	m.autoRepo.EXPECT().ListContactAutomations(gomock.Any(), replyWS, gomock.Any()).Return([]*domain.ContactAutomation{ca}, 1, nil)
	m.autoRepo.EXPECT().UpdateContactAutomation(gomock.Any(), replyWS, ca).Return(nil)
	m.autoRepo.EXPECT().IncrementAutomationStat(gomock.Any(), replyWS, "auto1", "exited").Return(nil)

	require.NoError(t, m.svc.RecordStoredReply(context.Background(), replyWS, det, recu))
	assert.Equal(t, domain.ContactAutomationStatusExited, ca.Status)
	require.NotNil(t, ca.ExitReason)
	assert.Equal(t, domain.ExitReasonReplied, *ca.ExitReason)
}

// Déjà signalée : rien d'autre n'est appelé. Signal impossible à poser : l'erreur remonte, le tour suivant recommence.
func TestRecordStoredReply_DejaSignaleeOuEchec(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()
	det := domain.VeridianReplyDetection{ContactEmail: "a@b.fr"}
	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "a@b.fr").Return(true, nil)
	require.NoError(t, m.svc.RecordStoredReply(context.Background(), replyWS, det, time.Now()))

	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "a@b.fr").Return(false, errors.New("base muette"))
	require.Error(t, m.svc.RecordStoredReply(context.Background(), replyWS, det, time.Now()))

	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "a@b.fr").Return(false, nil)
	m.replyRepo.EXPECT().MarkReplied(gomock.Any(), replyWS, gomock.Any()).Return(errors.New("base muette"))
	require.Error(t, m.svc.RecordStoredReply(context.Background(), replyWS, det, time.Now()))
}

// 29/12/2026 : une réponse arrive alors que la relance attend déjà en file (inscription « sending »). La personne sort tout de
// suite, comme une inscription « active » ; une inscription déjà terminée n'est pas retouchée. La lecture demande les deux états.
func TestRecordStoredReply_SortAussiCelleDontLeMailAttend(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()
	noeud := "email-r3"
	attend := &domain.ContactAutomation{ID: "ca1", AutomationID: "auto1", ContactEmail: "a@b.fr", Status: domain.ContactAutomationStatusSending, CurrentNodeID: &noeud}
	active := &domain.ContactAutomation{ID: "ca2", AutomationID: "auto2", ContactEmail: "a@b.fr", Status: domain.ContactAutomationStatusActive}
	finie := &domain.ContactAutomation{ID: "ca3", AutomationID: "auto3", ContactEmail: "a@b.fr", Status: domain.ContactAutomationStatusCompleted}

	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "a@b.fr").Return(false, nil)
	m.replyRepo.EXPECT().MarkReplied(gomock.Any(), replyWS, gomock.Any()).Return(nil)
	m.timelineRepo.EXPECT().Create(gomock.Any(), replyWS, gomock.Any()).Return(nil).Times(3) // email.replied, deux automation.end
	m.autoRepo.EXPECT().ListContactAutomations(gomock.Any(), replyWS, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, f domain.ContactAutomationFilter) ([]*domain.ContactAutomation, int, error) {
			assert.Equal(t, "a@b.fr", f.ContactEmail)
			assert.ElementsMatch(t, []domain.ContactAutomationStatus{domain.ContactAutomationStatusActive, domain.ContactAutomationStatusSending}, f.Status)
			return []*domain.ContactAutomation{attend, active, finie}, 3, nil
		})
	m.autoRepo.EXPECT().UpdateContactAutomation(gomock.Any(), replyWS, attend).Return(nil)
	m.autoRepo.EXPECT().UpdateContactAutomation(gomock.Any(), replyWS, active).Return(nil)
	m.autoRepo.EXPECT().IncrementAutomationStat(gomock.Any(), replyWS, "auto1", "exited").Return(nil)
	m.autoRepo.EXPECT().IncrementAutomationStat(gomock.Any(), replyWS, "auto2", "exited").Return(nil)

	require.NoError(t, m.svc.RecordStoredReply(context.Background(), replyWS, domain.VeridianReplyDetection{ContactEmail: "a@b.fr", ReplyType: domain.VeridianReplyTypeHuman}, time.Now()))
	for _, ca := range []*domain.ContactAutomation{attend, active} {
		assert.Equal(t, domain.ContactAutomationStatusExited, ca.Status, ca.ID)
		require.NotNil(t, ca.ExitReason, ca.ID)
		assert.Equal(t, domain.ExitReasonReplied, *ca.ExitReason, ca.ID)
		assert.Nil(t, ca.CurrentNodeID, ca.ID)
	}
	assert.Equal(t, domain.ContactAutomationStatusCompleted, finie.Status)
	assert.Nil(t, finie.ExitReason)
}

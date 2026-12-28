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

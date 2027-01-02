package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type replyTestMocks struct {
	replyRepo    *mocks.MockVeridianContactReplyRepository
	messageRepo  *mocks.MockMessageHistoryRepository
	contactRepo  *mocks.MockContactRepository
	autoRepo     *mocks.MockAutomationRepository
	timelineRepo *mocks.MockContactTimelineRepository
	svc          *VeridianReplyService
}

func newReplyTestMocks(t *testing.T) (*replyTestMocks, *gomock.Controller) {
	ctrl := gomock.NewController(t)
	m := &replyTestMocks{
		replyRepo:    mocks.NewMockVeridianContactReplyRepository(ctrl),
		messageRepo:  mocks.NewMockMessageHistoryRepository(ctrl),
		contactRepo:  mocks.NewMockContactRepository(ctrl),
		autoRepo:     mocks.NewMockAutomationRepository(ctrl),
		timelineRepo: mocks.NewMockContactTimelineRepository(ctrl),
	}
	m.svc = NewVeridianReplyService(
		m.replyRepo, m.messageRepo, m.contactRepo, m.autoRepo, m.timelineRepo,
		setupMockLogger(ctrl),
	)
	return m, ctrl
}

const replyWS = "ws1"

// ============ DetectReply ============

func TestVeridianReply_Detect_MatchByInReplyTo(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "Prospect <prospect@acme.fr>",
		Subject:     "Re: votre proposition",
		InReplyTo:   "<sent-uuid-1@send.veridian.site>",
	}
	// Le Message-ID cité correspond à notre envoi vers ce contact.
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-1").
		Return("prospect@acme.fr", true, nil)

	det, err := m.svc.DetectReply(context.Background(), msg)
	require.NoError(t, err)
	assert.True(t, det.IsReply)
	assert.Equal(t, domain.VeridianReplyMatchMessageID, det.MatchType)
	assert.Equal(t, "prospect@acme.fr", det.ContactEmail)
	assert.Equal(t, "sent-uuid-1", det.MatchedMessageID)
}

func TestVeridianReply_Detect_MatchByReferences(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "prospect@acme.fr",
		Subject:     "Re: suivi",
		// Pas d'In-Reply-To ; le match vient des References.
		References: []string{"<unknown-thread-root@gmail.com> <sent-uuid-2@send.veridian.site>"},
	}
	// 1er candidat (root gmail) inconnu, 2e (notre envoi) trouvé.
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "unknown-thread-root").
		Return("", false, nil)
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-2").
		Return("prospect@acme.fr", true, nil)

	det, err := m.svc.DetectReply(context.Background(), msg)
	require.NoError(t, err)
	assert.True(t, det.IsReply)
	assert.Equal(t, domain.VeridianReplyMatchMessageID, det.MatchType)
	assert.Equal(t, "sent-uuid-2", det.MatchedMessageID)
}

// Correctif 06/10/2026 : un Message-ID cité qui correspond à notre envoi vaut réponse
// du contact de CET envoi, même si le From diffère (collègue, alias, secrétariat).
// Cas réels manqués : p.martin@atelier-essai.example pour atelier@atelier-essai.example, essai.m@hotmail.com pour
// ag@epicerie-essai.example.
func TestVeridianReply_Detect_MessageIDOursButDifferentSender_IsReplyOfTheSentContact(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "Paul Martin <p.martin@atelier-essai.example>",
		Subject:     "Re: question sur atelier-essai.example",
		InReplyTo:   "<sent-uuid-3@send.veridian.site>",
	}
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-3").
		Return("atelier@atelier-essai.example", true, nil)

	det, err := m.svc.DetectReply(context.Background(), msg)
	require.NoError(t, err)
	assert.True(t, det.IsReply)
	assert.Equal(t, domain.VeridianReplyMatchMessageID, det.MatchType)
	assert.Equal(t, "atelier@atelier-essai.example", det.ContactEmail, "le signal se pose sur le contact de l'envoi, pas sur l'expéditeur")
	assert.Equal(t, domain.VeridianReplyTypeHuman, det.ReplyType)
}

func TestVeridianReply_Detect_ReferencesFromRawHeadersAreUsable(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	raw := []byte("From: x@acme.fr\r\nReferences: <sent-uuid-9@send.veridian.site>\r\nSubject: Re: a\r\n\r\ncorps")
	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "x@acme.fr",
		Subject:     "Re: a",
		References:  domain.VeridianReferencesFromRaw(raw),
		RawBody:     raw,
	}
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-9").
		Return("x@acme.fr", true, nil)

	det, err := m.svc.DetectReply(context.Background(), msg)
	require.NoError(t, err)
	assert.True(t, det.IsReply)
}

func TestVeridianReply_Detect_AutoReplyIsTypedAuto(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	raw := []byte("From: a.martin@technique-essai.example\r\nAuto-Submitted: auto-generated\r\nSubject: Réponse automatique : question\r\n\r\nabsent")
	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "a.martin@technique-essai.example",
		Subject:     "Réponse automatique : question",
		InReplyTo:   "<sent-uuid-4@send.veridian.site>",
		RawBody:     raw,
	}
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-4").
		Return("a.martin@technique-essai.example", true, nil)

	det, err := m.svc.DetectReply(context.Background(), msg)
	require.NoError(t, err)
	assert.True(t, det.IsReply)
	assert.Equal(t, domain.VeridianReplyTypeAuto, det.ReplyType)
}

// Un auto-répondeur est enregistré (type auto) mais ne sort PAS le contact de séquence :
// ni exit, ni timeline, ni email.replied.
func TestVeridianReply_Process_AutoReply_RecordedButCadenceNotStopped(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	raw := []byte("From: a@technique-essai.example\r\nAuto-Submitted: auto-replied\r\nSubject: Absence\r\n\r\nabsent")
	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS, From: "a@technique-essai.example", Subject: "Absence",
		InReplyTo: "<sent-uuid-5@send.veridian.site>", RawBody: raw,
	}
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-5").
		Return("a@technique-essai.example", true, nil)
	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "a@technique-essai.example").Return(false, nil)
	m.replyRepo.EXPECT().
		MarkReplied(gomock.Any(), replyWS, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, r *domain.VeridianContactReply) error {
			assert.Equal(t, domain.VeridianReplyTypeAuto, r.ReplyType)
			return nil
		})
	// Aucun appel attendu sur autoRepo / timelineRepo (gomock échoue sinon).

	require.NoError(t, m.svc.ProcessInboundMessage(context.Background(), msg))
}

func TestVeridianReply_Detect_FallbackBySender_KnownContact(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "Known <known@lead.fr>",
		Subject:     "une question", // pas de Re:, pas de threading
	}
	// Aucun In-Reply-To/References → fallback direct sur le From.
	m.contactRepo.EXPECT().
		GetContactByEmail(gomock.Any(), replyWS, "known@lead.fr").
		Return(&domain.Contact{Email: "known@lead.fr"}, nil)

	det, err := m.svc.DetectReply(context.Background(), msg)
	require.NoError(t, err)
	assert.True(t, det.IsReply)
	assert.Equal(t, domain.VeridianReplyMatchSenderFallback, det.MatchType)
	assert.Equal(t, "known@lead.fr", det.ContactEmail)
	assert.Empty(t, det.MatchedMessageID)
}

func TestVeridianReply_Detect_RandomMail_NoMatch(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "stranger@nowhere.com",
		Subject:     "newsletter",
	}
	m.contactRepo.EXPECT().
		GetContactByEmail(gomock.Any(), replyWS, "stranger@nowhere.com").
		Return(nil, errors.New("contact not found"))

	det, err := m.svc.DetectReply(context.Background(), msg)
	require.NoError(t, err)
	assert.False(t, det.IsReply)
}

func TestVeridianReply_Detect_NDR_Ignored(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	// NDR MAILER-DAEMON : ne doit JAMAIS être traité comme une réponse (c'est le
	// bounce-loop Lot 2 qui s'en charge). Aucun lookup message/contact attendu.
	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "MAILER-DAEMON@send.veridian.site",
		Subject:     "Undelivered Mail Returned to Sender",
		InReplyTo:   "<sent-uuid-x@send.veridian.site>", // présent mais ignoré (NDR d'abord)
	}

	det, err := m.svc.DetectReply(context.Background(), msg)
	require.NoError(t, err)
	assert.False(t, det.IsReply)
}

func TestVeridianReply_Detect_NDRWithBody_FromHumanLikeAddress_Ignored(t *testing.T) {
	// NDR dont le From n'est PAS un daemon évident (relai qui réécrit l'enveloppe),
	// mais le CORPS est un vrai delivery-status report. Le garde-fou daemon ne suffit
	// pas ; c'est le parseur veridian_ndr (sur le body) qui doit le classer NDR.
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	rawNDR := []byte("From: bounce-handler@relay.example\r\n" +
		"Subject: Undelivered Mail Returned to Sender\r\n" +
		"Content-Type: multipart/report; report-type=delivery-status; boundary=\"b\"\r\n\r\n" +
		"--b\r\nContent-Type: message/delivery-status\r\n\r\n" +
		"Final-Recipient: rfc822; dead@target.com\r\n" +
		"Action: failed\r\nStatus: 5.1.1\r\n\r\n--b--\r\n")

	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "bounce-handler@relay.example",
		Subject:     "Undelivered Mail Returned to Sender",
		InReplyTo:   "<sent-uuid-z@send.veridian.site>", // présent mais ignoré (NDR)
		RawBody:     rawNDR,
	}

	det, err := m.svc.DetectReply(context.Background(), msg)
	require.NoError(t, err)
	assert.False(t, det.IsReply, "a real delivery-status report must never be a reply")
}

func TestVeridianReply_Detect_LookupError_FallsThrough(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "prospect@acme.fr",
		Subject:     "Re: hello",
		InReplyTo:   "<sent-uuid-9@send.veridian.site>",
	}
	// Erreur DB sur le lookup fort → best-effort : on tente le fallback.
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-9").
		Return("", false, errors.New("db blip"))
	m.contactRepo.EXPECT().
		GetContactByEmail(gomock.Any(), replyWS, "prospect@acme.fr").
		Return(&domain.Contact{Email: "prospect@acme.fr"}, nil)

	det, err := m.svc.DetectReply(context.Background(), msg)
	require.NoError(t, err)
	assert.True(t, det.IsReply)
	assert.Equal(t, domain.VeridianReplyMatchSenderFallback, det.MatchType)
}

// ============ ProcessInboundMessage (action) ============

func TestVeridianReply_Process_MarksSignal_TimelineEvent_ExitsAutomation(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	repliedDate := time.Date(2026, 6, 15, 9, 0, 0, 0, time.UTC)
	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "prospect@acme.fr",
		Subject:     "Re: proposition",
		InReplyTo:   "<sent-uuid-1@send.veridian.site>",
		Date:        repliedDate,
	}

	// Détection match fort.
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-1").
		Return("prospect@acme.fr", true, nil)
	// Pas encore replied.
	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "prospect@acme.fr").Return(false, nil)
	// Signal posé.
	m.replyRepo.EXPECT().
		MarkReplied(gomock.Any(), replyWS, gomock.AssignableToTypeOf(&domain.VeridianContactReply{})).
		DoAndReturn(func(_ context.Context, _ string, r *domain.VeridianContactReply) error {
			assert.Equal(t, "prospect@acme.fr", r.ContactEmail)
			assert.Equal(t, domain.VeridianReplyMatchMessageID, r.MatchType)
			assert.Equal(t, "sent-uuid-1", r.MatchedMessageID)
			assert.Equal(t, repliedDate, r.RepliedAt)
			return nil
		})
	// Timeline email.replied.
	m.timelineRepo.EXPECT().
		Create(gomock.Any(), replyWS, gomock.AssignableToTypeOf(&domain.ContactTimelineEntry{})).
		DoAndReturn(func(_ context.Context, _ string, e *domain.ContactTimelineEntry) error {
			assert.Equal(t, "email.replied", e.Kind)
			assert.Equal(t, "prospect@acme.fr", e.Email)
			return nil
		})
	// Exit actif : 1 automation active trouvée → exitée avec reason replied.
	activeCA := &domain.ContactAutomation{
		ID:           "ca1",
		AutomationID: "auto1",
		ContactEmail: "prospect@acme.fr",
		Status:       domain.ContactAutomationStatusActive,
	}
	m.autoRepo.EXPECT().
		ListContactAutomations(gomock.Any(), replyWS, gomock.Any()).
		Return([]*domain.ContactAutomation{activeCA}, 1, nil)
	m.autoRepo.EXPECT().
		UpdateContactAutomation(gomock.Any(), replyWS, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, ca *domain.ContactAutomation) error {
			assert.Equal(t, domain.ContactAutomationStatusExited, ca.Status)
			require.NotNil(t, ca.ExitReason)
			assert.Equal(t, domain.ExitReasonReplied, *ca.ExitReason)
			assert.Nil(t, ca.CurrentNodeID)
			assert.Nil(t, ca.ScheduledAt)
			return nil
		})
	m.autoRepo.EXPECT().IncrementAutomationStat(gomock.Any(), replyWS, "auto1", "exited").Return(nil)
	// automation.end timeline event lors de l'exit.
	m.timelineRepo.EXPECT().
		Create(gomock.Any(), replyWS, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, e *domain.ContactTimelineEntry) error {
			assert.Equal(t, "automation.end", e.Kind)
			return nil
		})

	err := m.svc.ProcessInboundMessage(context.Background(), msg)
	require.NoError(t, err)
}

func TestVeridianReply_Process_MarkRepliedErrorStopsSideEffectsAndPropagates(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	sentinel := errors.New("temporary reply signal database outage")
	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "prospect@acme.fr",
		InReplyTo:   "<sent-uuid-retry@send.veridian.site>",
	}
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-retry").
		Return("prospect@acme.fr", true, nil)
	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "prospect@acme.fr").Return(false, nil)
	m.replyRepo.EXPECT().MarkReplied(gomock.Any(), replyWS, gomock.Any()).Return(sentinel)
	// No timeline or automation expectations: durable reply persistence must
	// succeed before either side effect can run.
	err := m.svc.ProcessInboundMessage(context.Background(), msg)
	require.ErrorIs(t, err, sentinel)
}

func TestVeridianReply_Process_EmitsRepliedToHub(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	emitter := mocks.NewMockWebhookEmitter(ctrl)
	m.svc.SetVeridianWebhookEmitter(emitter)

	repliedDate := time.Date(2026, 6, 17, 10, 0, 0, 0, time.UTC)
	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "prospect@acme.fr",
		Subject:     "Re: proposition",
		InReplyTo:   "<sent-uuid-9@send.veridian.site>",
		Date:        repliedDate,
	}

	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-9").
		Return("prospect@acme.fr", true, nil)
	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "prospect@acme.fr").Return(false, nil)
	m.replyRepo.EXPECT().MarkReplied(gomock.Any(), replyWS, gomock.Any()).Return(nil)
	m.timelineRepo.EXPECT().Create(gomock.Any(), replyWS, gomock.Any()).Return(nil)
	m.autoRepo.EXPECT().
		ListContactAutomations(gomock.Any(), replyWS, gomock.Any()).
		Return([]*domain.ContactAutomation{}, 0, nil)

	// L'event email.replied DOIT être poussé vers le Hub avec contact_email + message_id.
	emitter.EXPECT().
		Emit(gomock.Any(), domain.EventEmailReplied, replyWS, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ domain.VeridianEvent, _ string, data map[string]interface{}) {
			assert.Equal(t, "prospect@acme.fr", data["contact_email"])
			assert.Equal(t, "sent-uuid-9", data["message_id"])
			assert.NotEmpty(t, data["occurred_at"])
		})

	require.NoError(t, m.svc.ProcessInboundMessage(context.Background(), msg))
}

func TestVeridianReply_Process_NoEmitterIsNoop(t *testing.T) {
	// Sans emitter injecté, ProcessInboundMessage ne tente aucune émission (nil-safe).
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "prospect@acme.fr",
		InReplyTo:   "<sent-uuid-10@send.veridian.site>",
	}
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-10").
		Return("prospect@acme.fr", true, nil)
	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "prospect@acme.fr").Return(false, nil)
	m.replyRepo.EXPECT().MarkReplied(gomock.Any(), replyWS, gomock.Any()).Return(nil)
	m.timelineRepo.EXPECT().Create(gomock.Any(), replyWS, gomock.Any()).Return(nil)
	m.autoRepo.EXPECT().
		ListContactAutomations(gomock.Any(), replyWS, gomock.Any()).
		Return([]*domain.ContactAutomation{}, 0, nil)

	require.NoError(t, m.svc.ProcessInboundMessage(context.Background(), msg))
}

func TestVeridianReply_Process_Idempotent_AlreadyReplied_NoOp(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "prospect@acme.fr",
		Subject:     "Re: again",
		InReplyTo:   "<sent-uuid-1@send.veridian.site>",
	}
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-1").
		Return("prospect@acme.fr", true, nil)
	// Déjà marqué replied → court-circuit : ni MarkReplied, ni timeline, ni exit.
	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "prospect@acme.fr").Return(true, nil)

	err := m.svc.ProcessInboundMessage(context.Background(), msg)
	require.NoError(t, err)
	// Aucune autre attente : gomock vérifie qu'on n'a PAS appelé MarkReplied/exit.
}

func TestVeridianReply_Process_NotAReply_NoOp(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	// NDR → pas une réponse → ProcessInboundMessage ne fait rien.
	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "postmaster@send.veridian.site",
		Subject:     "Delivery Status Notification (Failure)",
	}
	err := m.svc.ProcessInboundMessage(context.Background(), msg)
	require.NoError(t, err)
}

// 29/12/2026 : la réponse arrive par la relève alors que la relance attend déjà en file (inscription « sending », 12 cas en prod).
// La personne sort sur-le-champ ; avant, seule une inscription « active » sortait.
func TestVeridianReply_Process_ExitsEnrollmentWaitingInQueue(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()
	node := "email-r3"
	ca := &domain.ContactAutomation{ID: "ca1", AutomationID: "auto1", ContactEmail: "prospect@acme.fr", Status: domain.ContactAutomationStatusSending, CurrentNodeID: &node}

	m.messageRepo.EXPECT().FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-1").Return("prospect@acme.fr", true, nil)
	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "prospect@acme.fr").Return(false, nil)
	m.replyRepo.EXPECT().MarkReplied(gomock.Any(), replyWS, gomock.Any()).Return(nil)
	m.timelineRepo.EXPECT().Create(gomock.Any(), replyWS, gomock.Any()).Return(nil).Times(2)
	// Le faux dépôt filtre comme le vrai : sans « sending » dans la demande, il ne rend personne.
	m.autoRepo.EXPECT().ListContactAutomations(gomock.Any(), replyWS, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, f domain.ContactAutomationFilter) ([]*domain.ContactAutomation, int, error) {
			for _, st := range f.Status {
				if st == ca.Status {
					return []*domain.ContactAutomation{ca}, 1, nil
				}
			}
			return nil, 0, nil
		})
	m.autoRepo.EXPECT().UpdateContactAutomation(gomock.Any(), replyWS, ca).Return(nil)
	m.autoRepo.EXPECT().IncrementAutomationStat(gomock.Any(), replyWS, "auto1", "exited").Return(nil)

	require.NoError(t, m.svc.ProcessInboundMessage(context.Background(), &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS, From: "prospect@acme.fr", Subject: "Re: x", InReplyTo: "<sent-uuid-1@send.veridian.site>",
	}))
	assert.Equal(t, domain.ContactAutomationStatusExited, ca.Status)
	require.NotNil(t, ca.ExitReason)
	assert.Equal(t, domain.ExitReasonReplied, *ca.ExitReason)
}

func TestVeridianReply_Process_TwiceSameReply_OneExit(t *testing.T) {
	// Simule un re-dispatch IMAP (MarkSeen raté) : 2 appels Process sur la même
	// réponse → au 2e, HasReplied=true coupe tout. Idempotence métier garantie.
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "prospect@acme.fr",
		Subject:     "Re: x",
		InReplyTo:   "<sent-uuid-1@send.veridian.site>",
	}
	// 1er passage : détection + signal + exit (0 automation active pour simplifier).
	gomock.InOrder(
		m.messageRepo.EXPECT().FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-1").
			Return("prospect@acme.fr", true, nil),
		m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "prospect@acme.fr").Return(false, nil),
		m.replyRepo.EXPECT().MarkReplied(gomock.Any(), replyWS, gomock.Any()).Return(nil),
	)
	m.timelineRepo.EXPECT().Create(gomock.Any(), replyWS, gomock.Any()).Return(nil)
	m.autoRepo.EXPECT().ListContactAutomations(gomock.Any(), replyWS, gomock.Any()).
		Return([]*domain.ContactAutomation{}, 0, nil)

	require.NoError(t, m.svc.ProcessInboundMessage(context.Background(), msg))

	// 2e passage : détection identique, mais HasReplied=true → STOP, aucun MarkReplied.
	m.messageRepo.EXPECT().FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-1").
		Return("prospect@acme.fr", true, nil)
	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "prospect@acme.fr").Return(true, nil)

	require.NoError(t, m.svc.ProcessInboundMessage(context.Background(), msg))
}

func TestVeridianReply_HasReplied_DelegatesToRepo(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	// Implémente bien le contrat ColdReplyChecker du Lot 9.
	var _ ColdReplyChecker = m.svc

	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "prospect@acme.fr").Return(true, nil)
	ok, err := m.svc.HasReplied(context.Background(), replyWS, "Prospect@ACME.fr")
	require.NoError(t, err)
	assert.True(t, ok)
}

// Le prédicat d'arrêt passe l'adresse normalisée, et ne change ni la réponse ni l'erreur de la base.
func TestVeridianReply_Bloque_DelegatesToRepo(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()
	m.replyRepo.EXPECT().Bloque(gomock.Any(), replyWS, "prospect@acme.fr").Return(true, nil)
	ok, err := m.svc.Bloque(context.Background(), replyWS, "Prospect@ACME.fr")
	require.NoError(t, err)
	assert.True(t, ok)

	m.replyRepo.EXPECT().Bloque(gomock.Any(), replyWS, "a@b.io").Return(true, errors.New("base muette"))
	ok, err = m.svc.Bloque(context.Background(), replyWS, "a@b.io")
	require.Error(t, err)
	assert.True(t, ok, "une lecture en échec reste un blocage")
}

func TestVeridianReply_resolveRepliedAt(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	// Date plausible conservée.
	plausible := time.Date(2026, 6, 15, 8, 0, 0, 0, time.UTC)
	assert.Equal(t, plausible, m.svc.resolveRepliedAt(plausible))

	// Date zéro → now (à la seconde près).
	got := m.svc.resolveRepliedAt(time.Time{})
	assert.WithinDuration(t, time.Now().UTC(), got, 5*time.Second)

	// Date aberrante (an 1980) → now.
	got = m.svc.resolveRepliedAt(time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC))
	assert.WithinDuration(t, time.Now().UTC(), got, 5*time.Second)

	// Date trop loin dans le futur → now.
	got = m.svc.resolveRepliedAt(time.Now().Add(72 * time.Hour))
	assert.WithinDuration(t, time.Now().UTC(), got, 5*time.Second)
}

func TestVeridianReply_Process_StatIncrementFailsButProcessingSucceeds(t *testing.T) {
	// Mission 2026-10-04 (audit backend) : un echec de IncrementAutomationStat
	// (bookkeeping stats, veridian_reply_service.go ~L312) ne doit pas faire
	// echouer le traitement de la reponse inbound elle-meme (deja persistee).
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()

	repliedDate := time.Date(2026, 6, 15, 9, 0, 0, 0, time.UTC)
	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "prospect@acme.fr",
		Subject:     "Re: proposition",
		InReplyTo:   "<sent-uuid-1@send.veridian.site>",
		Date:        repliedDate,
	}

	// Détection match fort.
	m.messageRepo.EXPECT().
		FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-1").
		Return("prospect@acme.fr", true, nil)
	// Pas encore replied.
	m.replyRepo.EXPECT().HasReplied(gomock.Any(), replyWS, "prospect@acme.fr").Return(false, nil)
	// Signal posé.
	m.replyRepo.EXPECT().
		MarkReplied(gomock.Any(), replyWS, gomock.AssignableToTypeOf(&domain.VeridianContactReply{})).
		DoAndReturn(func(_ context.Context, _ string, r *domain.VeridianContactReply) error {
			assert.Equal(t, "prospect@acme.fr", r.ContactEmail)
			assert.Equal(t, domain.VeridianReplyMatchMessageID, r.MatchType)
			assert.Equal(t, "sent-uuid-1", r.MatchedMessageID)
			assert.Equal(t, repliedDate, r.RepliedAt)
			return nil
		})
	// Timeline email.replied.
	m.timelineRepo.EXPECT().
		Create(gomock.Any(), replyWS, gomock.AssignableToTypeOf(&domain.ContactTimelineEntry{})).
		DoAndReturn(func(_ context.Context, _ string, e *domain.ContactTimelineEntry) error {
			assert.Equal(t, "email.replied", e.Kind)
			assert.Equal(t, "prospect@acme.fr", e.Email)
			return nil
		})
	// Exit actif : 1 automation active trouvée → exitée avec reason replied.
	activeCA := &domain.ContactAutomation{
		ID:           "ca1",
		AutomationID: "auto1",
		ContactEmail: "prospect@acme.fr",
		Status:       domain.ContactAutomationStatusActive,
	}
	m.autoRepo.EXPECT().
		ListContactAutomations(gomock.Any(), replyWS, gomock.Any()).
		Return([]*domain.ContactAutomation{activeCA}, 1, nil)
	m.autoRepo.EXPECT().
		UpdateContactAutomation(gomock.Any(), replyWS, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, ca *domain.ContactAutomation) error {
			assert.Equal(t, domain.ContactAutomationStatusExited, ca.Status)
			require.NotNil(t, ca.ExitReason)
			assert.Equal(t, domain.ExitReasonReplied, *ca.ExitReason)
			assert.Nil(t, ca.CurrentNodeID)
			assert.Nil(t, ca.ScheduledAt)
			return nil
		})
	m.autoRepo.EXPECT().IncrementAutomationStat(gomock.Any(), replyWS, "auto1", "exited").Return(errors.New("stats db down"))
	// automation.end timeline event lors de l'exit.
	m.timelineRepo.EXPECT().
		Create(gomock.Any(), replyWS, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, e *domain.ContactTimelineEntry) error {
			assert.Equal(t, "automation.end", e.Kind)
			return nil
		})

	err := m.svc.ProcessInboundMessage(context.Background(), msg)
	require.NoError(t, err)
}

// Port 25 public : le repli « From = contact connu » exige le verdict d'authentification posé par le récepteur (mxauth). Un inconnu qui
// usurpe l'adresse d'un contact ne le fait pas sortir de ses séquences ; le Message-ID cité reste valable sans condition.
func mxMessage(verdict string) *domain.VeridianIMAPMessage {
	return &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS, IntegrationID: "mx:p1",
		From:    "Known <known@lead.fr>",
		Subject: "une question",
		RawBody: []byte("Return-Path: <x@evil.test>\r\nReceived: from [203.0.113.66] by mx.test\r\n" + verdict + "From: Known <known@lead.fr>\r\nSubject: une question\r\n\r\nbonjour\r\n"),
	}
}

func TestVeridianReply_Detect_MXFallback_RequiresAuthentication(t *testing.T) {
	for name, tc := range map[string]struct {
		verdict string
		reply   bool
	}{
		"usurpation, SPF fail et DMARC fail": {"Authentication-Results: mx.test; spf=fail smtp.mailfrom=lead.fr; dkim=none; dmarc=fail header.from=lead.fr\r\n", false},
		"DNS en panne":                       {"Authentication-Results: mx.test; spf=temperror; dkim=none; dmarc=temperror header.from=lead.fr\r\n", false},
		"aucun verdict":                      {"", false},
		"DKIM aligné, DMARC pass":            {"Authentication-Results: mx.test; spf=none; dkim=pass header.d=lead.fr; dmarc=pass header.from=lead.fr\r\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			m, ctrl := newReplyTestMocks(t)
			defer ctrl.Finish()
			if tc.reply {
				m.contactRepo.EXPECT().GetContactByEmail(gomock.Any(), replyWS, "known@lead.fr").Return(&domain.Contact{Email: "known@lead.fr"}, nil)
			}
			// Sans verdict favorable, aucun accès au contact : pas de GetContactByEmail attendu (gomock refuse l'appel imprévu).
			det, err := m.svc.DetectReply(context.Background(), mxMessage(tc.verdict))
			require.NoError(t, err)
			assert.Equal(t, tc.reply, det.IsReply)
			if tc.reply {
				assert.Equal(t, domain.VeridianReplyMatchSenderFallback, det.MatchType)
			}
		})
	}
}

func TestVeridianReply_Detect_MXMessageIDMatch_NeedsNoAuthentication(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()
	msg := mxMessage("Authentication-Results: mx.test; spf=fail; dkim=none; dmarc=fail header.from=lead.fr\r\n")
	msg.InReplyTo = "<sent-uuid-9@send.veridian.site>"
	m.messageRepo.EXPECT().FindContactEmailByMessageID(gomock.Any(), replyWS, "sent-uuid-9").Return("known@lead.fr", true, nil)
	det, err := m.svc.DetectReply(context.Background(), msg)
	require.NoError(t, err)
	assert.True(t, det.IsReply)
	assert.Equal(t, domain.VeridianReplyMatchMessageID, det.MatchType)
}

// VER-297 : Gmail réécrit le Message-ID d'un envoi par le Hub. Le jeton de l'adresse de réponse désigne l'envoi et
// PRIME sur l'In-Reply-To cité (qui pointe ici vers un autre envoi) : la bonne séquence s'arrête pour le bon contact.
func TestVeridianReply_Detect_JetonDeReponsePrimeSurLeMessageID(t *testing.T) {
	domain.SetVeridianReplyDomain("reponses.veridian.site")
	t.Cleanup(func() { domain.SetVeridianReplyDomain("") })
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()
	uuid := "1b2c3d4e-0000-4000-8000-00000000abcd"
	msg := &domain.VeridianIMAPMessage{
		WorkspaceID: replyWS,
		From:        "Collègue <collegue@acme.fr>",
		To:          []string{"Robert <f13750fc807a+" + uuid + "@reponses.veridian.site>"},
		Subject:     "Re: proposition",
		InReplyTo:   "<CA+gmail-reecrit@mail.gmail.com>",
	}
	m.messageRepo.EXPECT().FindContactEmailByMessageID(gomock.Any(), replyWS, uuid).Return("Prospect.B@acme.fr", true, nil)
	det, err := m.svc.DetectReply(context.Background(), msg)
	require.NoError(t, err)
	assert.True(t, det.IsReply)
	assert.Equal(t, "prospect.b@acme.fr", det.ContactEmail, "le contact de l'envoi désigné, pas l'expéditeur")
	assert.Equal(t, uuid, det.MatchedMessageID)
}

// Fiche 136 : un contact connu qui envoie sa lettre d'information, sans citer un de nos mails, n'a pas répondu.
func TestVeridianReply_Detect_FallbackBySender_NewsletterIsNotAReply(t *testing.T) {
	m, ctrl := newReplyTestMocks(t)
	defer ctrl.Finish()
	m.contactRepo.EXPECT().GetContactByEmail(gomock.Any(), replyWS, "known@lead.fr").Return(&domain.Contact{Email: "known@lead.fr"}, nil)
	det, err := m.svc.DetectReply(context.Background(), &domain.VeridianIMAPMessage{WorkspaceID: replyWS, From: "known@lead.fr", Subject: "Nos nouveautés",
		RawBody: []byte("From: known@lead.fr\r\nList-Unsubscribe: <https://lead.fr/u>\r\n\r\nDécouvrez nos offres.")})
	require.NoError(t, err)
	assert.Equal(t, domain.VeridianReplyTypeAuto, det.ReplyType)
}

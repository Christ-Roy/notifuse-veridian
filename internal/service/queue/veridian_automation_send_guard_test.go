package queue

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
)

func TestAutomationFinalGuard_QueuedRowNeverReachesSMTPSink(t *testing.T) {
	tests := []struct {
		name       string
		status     domain.AutomationStatus
		lookupErr  error
		replied    bool
		listStatus domain.ContactListStatus
	}{
		{name: "automation paused after enqueue", status: domain.AutomationStatusPaused},
		{name: "automation deleted after enqueue", lookupErr: &domain.ErrAutomationNotFound{ID: "auto-1"}},
		{name: "contact replied after enqueue", status: domain.AutomationStatusLive, replied: true},
		{name: "contact unsubscribed after enqueue", status: domain.AutomationStatusLive, listStatus: domain.ContactListStatusUnsubscribed},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
			workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
			emailSink := mocks.NewMockEmailServiceInterface(ctrl)
			historyRepo := mocks.NewMockMessageHistoryRepository(ctrl)
			automationRepo := mocks.NewMockAutomationRepository(ctrl)
			contactListRepo := mocks.NewMockContactListRepository(ctrl)
			replyRepo := mocks.NewMockVeridianContactReplyRepository(ctrl)
			log := pkgmocks.NewMockLogger(ctrl)
			log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
			log.EXPECT().Info(gomock.Any()).AnyTimes()
			log.EXPECT().Warn(gomock.Any()).AnyTimes()
			log.EXPECT().Error(gomock.Any()).AnyTimes()
			log.EXPECT().Debug(gomock.Any()).AnyTimes()

			workspace := &domain.Workspace{
				ID: "ws-1",
				Integrations: []domain.Integration{{
					ID:            "smtp-1",
					EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 6000},
				}},
			}
			entry := &domain.EmailQueueEntry{
				ID: "queued-before-stop", Status: domain.EmailQueueStatusPending,
				SourceType: domain.EmailQueueSourceAutomation, SourceID: "auto-1",
				IntegrationID: "smtp-1", ContactEmail: "lead@gmail.com", MessageID: "msg-1",
				Payload:     domain.EmailQueuePayload{ListID: "list-1", RateLimitPerMinute: 6000},
				MaxAttempts: 3,
			}

			var automation *domain.Automation
			if tc.lookupErr == nil {
				automation = &domain.Automation{ID: "auto-1", Status: tc.status, ListID: "list-1"}
			}
			// La porte « premier mail livre » lit aussi l'historique et l'automation avant la
			// garde finale : historique vide, automation sans noeud (pas une relance), elle laisse passer.
			historyRepo.EXPECT().GetByContact(gomock.Any(), "ws-1", gomock.Any(), "lead@gmail.com", gomock.Any(), gomock.Any()).Return(nil, 0, nil).AnyTimes()
			automationRepo.EXPECT().GetByID(gomock.Any(), "ws-1", "auto-1").Return(automation, tc.lookupErr).AnyTimes()
			if tc.lookupErr == nil && tc.status == domain.AutomationStatusLive {
				replyRepo.EXPECT().Bloque(gomock.Any(), "ws-1", "lead@gmail.com").Return(tc.replied, nil)
			}
			if tc.lookupErr == nil && tc.status == domain.AutomationStatusLive && !tc.replied {
				contactListRepo.EXPECT().GetContactListByIDs(gomock.Any(), "ws-1", "lead@gmail.com", "list-1").Return(&domain.ContactList{
					Email: "lead@gmail.com", ListID: "list-1", Status: tc.listStatus,
				}, nil)
			}
			// Fiche 62 : une automation en PAUSE garde sa ligne (reportee, jamais supprimee
			// en silence : le contact resterait parque en « sending » a jamais) ; tous les
			// autres cas suppriment la ligne ET previennent l'executeur.
			paused := tc.lookupErr == nil && tc.status == domain.AutomationStatusPaused
			if paused {
				queueRepo.EXPECT().SetNextRetry(gomock.Any(), "ws-1", entry.ID, gomock.Any()).Return(nil)
			} else {
				queueRepo.EXPECT().Delete(gomock.Any(), "ws-1", entry.ID).Return(nil)
			}
			var failedCalls []string
			// No SendEmail expectation is registered on emailSink. Any SMTP sink
			// call is therefore an immediate test failure.

			worker := NewEmailQueueWorker(queueRepo, workspaceRepo, emailSink, historyRepo, DefaultWorkerConfig(), log)
			worker.ctx = context.Background()
			worker.SetAutomationSendGuard(automationRepo, contactListRepo, replyRepo)
			worker.SetCallbacks(nil, func(_ string, _ domain.EmailQueueSourceType, _ string, _ string, _ string, err error, permanent bool) {
				if permanent {
					failedCalls = append(failedCalls, err.Error())
				}
			})
			worker.processEntry(workspace, entry)
			if paused {
				if len(failedCalls) != 0 {
					t.Fatalf("a paused automation must not fail its contact, got %v", failedCalls)
				}
			} else if len(failedCalls) != 1 {
				t.Fatalf("the executor must be told the row was discarded (else the contact stays parked in sending), got %v", failedCalls)
			}
		})
	}
}

type fakeEnrollmentReader struct {
	ca  *domain.ContactAutomation
	err error
}

func (f fakeEnrollmentReader) GetContactAutomationByEmail(context.Context, string, string, string) (*domain.ContactAutomation, error) {
	return f.ca, f.err
}

// VER-220 : un contact sorti de sa séquence (rebond, réponse, sortie manuelle) APRÈS la mise en
// file ne reçoit pas le mail en attente ; une inscription en cours ou une lecture en échec ne
// bloque rien (comportement d'avant). Le mail ne touche jamais le relais quand il est bloqué.
func TestAutomationFinalGuard_ExitedEnrollmentNeverReachesSMTPSink(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reader  EnrollmentReader
		blocked bool
	}{
		{"sortie par rebond", fakeEnrollmentReader{ca: &domain.ContactAutomation{Status: domain.ContactAutomationStatusExited}}, true},
		{"séquence terminée", fakeEnrollmentReader{ca: &domain.ContactAutomation{Status: domain.ContactAutomationStatusCompleted}}, true},
		{"en échec", fakeEnrollmentReader{ca: &domain.ContactAutomation{Status: domain.ContactAutomationStatusFailed}}, true},
		{"toujours en cours", fakeEnrollmentReader{ca: &domain.ContactAutomation{Status: domain.ContactAutomationStatusSending}}, false},
		{"lecture en échec", fakeEnrollmentReader{err: context.DeadlineExceeded}, false},
		{"lecteur non branché", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			SetVeridianEnrollmentReader(tc.reader)
			t.Cleanup(func() { SetVeridianEnrollmentReader(nil) })
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
			automationRepo := mocks.NewMockAutomationRepository(ctrl)
			contactListRepo := mocks.NewMockContactListRepository(ctrl)
			replyRepo := mocks.NewMockVeridianContactReplyRepository(ctrl)
			log := pkgmocks.NewMockLogger(ctrl)
			log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
			log.EXPECT().Info(gomock.Any()).AnyTimes()
			log.EXPECT().Warn(gomock.Any()).AnyTimes()
			log.EXPECT().Error(gomock.Any()).AnyTimes()
			log.EXPECT().Debug(gomock.Any()).AnyTimes()

			entry := &domain.EmailQueueEntry{
				ID: "queued-before-exit", SourceType: domain.EmailQueueSourceAutomation, SourceID: "auto-1",
				IntegrationID: "smtp-1", ContactEmail: "lead@gmail.com", MessageID: "msg-1",
				Payload: domain.EmailQueuePayload{ListID: "list-1"},
			}
			automationRepo.EXPECT().GetByID(gomock.Any(), "ws-1", "auto-1").Return(&domain.Automation{ID: "auto-1", Status: domain.AutomationStatusLive, ListID: "list-1"}, nil).AnyTimes()
			replyRepo.EXPECT().Bloque(gomock.Any(), "ws-1", "lead@gmail.com").Return(false, nil)
			if tc.blocked {
				queueRepo.EXPECT().Delete(gomock.Any(), "ws-1", entry.ID).Return(nil)
			} else {
				contactListRepo.EXPECT().GetContactListByIDs(gomock.Any(), "ws-1", "lead@gmail.com", "list-1").Return(&domain.ContactList{Status: domain.ContactListStatusActive}, nil)
			}
			worker := NewEmailQueueWorker(queueRepo, mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockEmailServiceInterface(ctrl), mocks.NewMockMessageHistoryRepository(ctrl), DefaultWorkerConfig(), log)
			worker.ctx = context.Background()
			worker.SetAutomationSendGuard(automationRepo, contactListRepo, replyRepo)
			var failed []string
			worker.SetCallbacks(nil, func(_ string, _ domain.EmailQueueSourceType, _, _, _ string, err error, permanent bool) {
				if permanent {
					failed = append(failed, err.Error())
				}
			})
			allowed := worker.veridianAutomationSendAllowed(&domain.Workspace{ID: "ws-1"}, entry)
			if allowed == tc.blocked {
				t.Fatalf("envoi autorisé=%v, bloqué attendu=%v", allowed, tc.blocked)
			}
			if tc.blocked && (len(failed) != 1 || failed[0] != "contact_"+string(tc.reader.(fakeEnrollmentReader).ca.Status)) {
				t.Fatalf("l'exécuteur doit savoir pourquoi la ligne est retirée: %v", failed)
			}
		})
	}
}

type fakeReplyProbe struct {
	calls int
	err   error
	onRun func()
}

func (f *fakeReplyProbe) PollWorkspaceNow(context.Context, string, time.Duration) error {
	f.calls++
	if f.onRun != nil {
		f.onRun()
	}
	return f.err
}

// 23/12/2026 : une relance dont le destinataire vient de répondre (réponse dans la boîte, pas encore relevée) est
// annulée : la garde fait relever la boîte juste avant l'envoi, puis relit l'état de réponse. Avant ce correctif,
// 3 relances sont parties ainsi chez 3 prospects (nkierikillian, animalsd).
func TestAutomationFinalGuard_FollowUpCancelledWhenProbeFindsReply(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	automationRepo := mocks.NewMockAutomationRepository(ctrl)
	contactListRepo := mocks.NewMockContactListRepository(ctrl)
	replyRepo := mocks.NewMockVeridianContactReplyRepository(ctrl)
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Info(gomock.Any()).AnyTimes()
	log.EXPECT().Warn(gomock.Any()).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()

	automation := fmAutomation(domain.AutomationStatusLive)
	entry := &domain.EmailQueueEntry{ID: "relance-1", SourceType: domain.EmailQueueSourceAutomation, SourceID: fmAuto,
		NodeID: "j4", TemplateID: "tpl-relance", ContactEmail: "Lead@Gmail.com"}
	automationRepo.EXPECT().GetByID(gomock.Any(), "ws-1", fmAuto).Return(automation, nil)
	// Première lecture : pas encore de réponse connue ; la relève l'enregistre ; seconde lecture : réponse.
	replied := false
	replyRepo.EXPECT().Bloque(gomock.Any(), "ws-1", "lead@gmail.com").DoAndReturn(
		func(context.Context, string, string) (bool, error) { return replied, nil }).Times(2)
	probe := &fakeReplyProbe{onRun: func() { replied = true }}
	SetVeridianReplyProbe(probe)
	t.Cleanup(func() { SetVeridianReplyProbe(nil) })
	queueRepo.EXPECT().Delete(gomock.Any(), "ws-1", "relance-1").Return(nil)

	w := NewEmailQueueWorker(queueRepo, mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockEmailServiceInterface(ctrl), mocks.NewMockMessageHistoryRepository(ctrl), DefaultWorkerConfig(), log)
	w.ctx = context.Background()
	w.SetAutomationSendGuard(automationRepo, contactListRepo, replyRepo)
	var failed []string
	w.SetCallbacks(nil, func(_ string, _ domain.EmailQueueSourceType, _ string, _ string, _ string, err error, permanent bool) {
		if permanent {
			failed = append(failed, err.Error())
		}
	})
	if w.veridianAutomationSendAllowed(&domain.Workspace{ID: "ws-1"}, entry) {
		t.Fatal("la relance ne doit pas partir : le contact a répondu avant l'envoi")
	}
	if probe.calls != 1 {
		t.Fatalf("la boîte doit être relevée une fois avant la relance, relevée %d fois", probe.calls)
	}
	if len(failed) != 1 || failed[0] != "contact_replied" {
		t.Fatalf("l'exécuteur doit apprendre la sortie sur réponse, reçu %v", failed)
	}
}

// Un premier mail ne déclenche aucune relève (aucune réponse possible), et une relève en échec laisse partir la
// relance sur l'état déjà connu : le contrôle ne bloque jamais un envoi.
func TestAutomationFinalGuard_ProbeOnlyForFollowUpsAndNeverBlocks(t *testing.T) {
	for _, tc := range []struct {
		name, node, tpl string
		probeErr        error
		wantProbe       int
		wantReadReplied int
	}{
		{name: "premier mail : pas de relève", node: "j0a", tpl: "tpl-a", wantProbe: 0, wantReadReplied: 1},
		{name: "relève en échec : la relance part", node: "j4", tpl: "tpl-relance", probeErr: context.DeadlineExceeded, wantProbe: 1, wantReadReplied: 1},
		{name: "relève sans réponse : la relance part", node: "j4", tpl: "tpl-relance", wantProbe: 1, wantReadReplied: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			automationRepo := mocks.NewMockAutomationRepository(ctrl)
			contactListRepo := mocks.NewMockContactListRepository(ctrl)
			replyRepo := mocks.NewMockVeridianContactReplyRepository(ctrl)
			log := pkgmocks.NewMockLogger(ctrl)
			log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
			log.EXPECT().Info(gomock.Any()).AnyTimes()
			log.EXPECT().Warn(gomock.Any()).AnyTimes()
			automation := fmAutomation(domain.AutomationStatusLive)
			automationRepo.EXPECT().GetByID(gomock.Any(), "ws-1", fmAuto).Return(automation, nil)
			replyRepo.EXPECT().Bloque(gomock.Any(), "ws-1", "lead@gmail.com").Return(false, nil).Times(tc.wantReadReplied)
			probe := &fakeReplyProbe{err: tc.probeErr}
			SetVeridianReplyProbe(probe)
			t.Cleanup(func() { SetVeridianReplyProbe(nil) })
			w := NewEmailQueueWorker(mocks.NewMockEmailQueueRepository(ctrl), mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockEmailServiceInterface(ctrl), mocks.NewMockMessageHistoryRepository(ctrl), DefaultWorkerConfig(), log)
			w.ctx = context.Background()
			w.SetAutomationSendGuard(automationRepo, contactListRepo, replyRepo)
			entry := &domain.EmailQueueEntry{ID: "e1", SourceType: domain.EmailQueueSourceAutomation, SourceID: fmAuto,
				NodeID: tc.node, TemplateID: tc.tpl, ContactEmail: "lead@gmail.com"}
			if !w.veridianAutomationSendAllowed(&domain.Workspace{ID: "ws-1"}, entry) {
				t.Fatal("l'envoi doit passer")
			}
			if probe.calls != tc.wantProbe {
				t.Fatalf("relèves = %d, attendu %d", probe.calls, tc.wantProbe)
			}
		})
	}
}

// 24/12/2026 : une séquence SANS liste vers une adresse en rebond dur passait la garde (9 relances
// parties en décembre). L'adresse morte dans l'espace bloque désormais, avec la raison pour l'exécuteur.
func TestAutomationFinalGuard_HardBouncedAddressNeverReachesSMTP(t *testing.T) {
	for _, reason := range []string{"bounced", "complained"} {
		t.Run(reason, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
			w, automationRepo, _, replyRepo, failed := suppressionWorker(t, ctrl, queueRepo)
			checker := &fakeSuppression{reason: reason}
			SetVeridianSuppressionChecker(checker)
			t.Cleanup(func() { SetVeridianSuppressionChecker(nil) })

			entry := &domain.EmailQueueEntry{ID: "relance-morte", SourceType: domain.EmailQueueSourceAutomation, SourceID: "auto-1",
				ContactEmail: " Dead@Example.FR ", MessageID: "m1"}
			automationRepo.EXPECT().GetByID(gomock.Any(), "ws-1", "auto-1").Return(&domain.Automation{ID: "auto-1", Status: domain.AutomationStatusLive}, nil)
			replyRepo.EXPECT().Bloque(gomock.Any(), "ws-1", "dead@example.fr").Return(false, nil)
			queueRepo.EXPECT().Delete(gomock.Any(), "ws-1", "relance-morte").Return(nil)

			if w.veridianAutomationSendAllowed(&domain.Workspace{ID: "ws-1"}, entry) {
				t.Fatal("une adresse en rebond dur ou en plainte ne doit rien recevoir")
			}
			if len(*failed) != 1 || (*failed)[0] != "contact_"+reason {
				t.Fatalf("l'exécuteur doit apprendre la sortie, reçu %v", *failed)
			}
			if len(checker.asked) != 1 || checker.asked[0] != "dead@example.fr" {
				t.Fatalf("adresse interrogée normalisée attendue, reçu %v", checker.asked)
			}
		})
	}
}

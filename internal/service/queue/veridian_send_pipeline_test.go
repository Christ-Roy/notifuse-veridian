package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/emailerror"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingPipeline enveloppe le pipeline Veridian et consigne chaque etape dans le journal partage
// avec les appels amont (claim, SMTP, historique) : l'ordre de processEntry est ce que le test fige.
type recordingPipeline struct {
	inner SendPipeline
	trace *[]string
	w     *EmailQueueWorker // pour constater la prise du jeton du rate limiter (visible dans GetStats des qu'Wait a ete appele)
	noted bool
}

func (r *recordingPipeline) wrap(name string, f func(*SendContext) bool, sc *SendContext) bool {
	if r.w != nil && !r.noted && len(r.w.GetStats()) > 0 {
		r.noted = true
		*r.trace = append(*r.trace, "rate:Wait")
	}
	*r.trace = append(*r.trace, name+">")
	ok := f(sc)
	*r.trace = append(*r.trace, name+"<")
	return ok
}
func (r *recordingPipeline) Pre(sc *SendContext) bool    { return r.wrap("Pre", r.inner.Pre, sc) }
func (r *recordingPipeline) Select(sc *SendContext) bool { return r.wrap("Select", r.inner.Select, sc) }
func (r *recordingPipeline) PreRender(sc *SendContext) bool {
	return r.wrap("PreRender", r.inner.PreRender, sc)
}
func (r *recordingPipeline) PreSend(sc *SendContext) bool {
	return r.wrap("PreSend", r.inner.PreSend, sc)
}
func (r *recordingPipeline) Record(sc *SendContext, res SendResult) {
	if res.Err != nil {
		*r.trace = append(*r.trace, "Record(err)")
	} else {
		*r.trace = append(*r.trace, "Record(ok)")
	}
	r.inner.Record(sc, res)
}

func pipelineFixture(t *testing.T, sendErr error) (*EmailQueueWorker, *domain.Workspace, *domain.EmailQueueEntry, *[]string) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)
	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

	workspace := &domain.Workspace{
		ID: "workspace-1",
		Integrations: []domain.Integration{{
			ID:            "integration-1",
			EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 100},
		}},
	}
	entry := &domain.EmailQueueEntry{
		ID: "entry-1", Status: domain.EmailQueueStatusPending, SourceType: domain.EmailQueueSourceBroadcast,
		SourceID: "broadcast-1", IntegrationID: "integration-1", ContactEmail: "test@example.com", MessageID: "msg-1",
		Payload: domain.EmailQueuePayload{
			FromAddress: "sender@example.com", FromName: "Sender", Subject: "Test Subject",
			HTMLContent: "<p>Hello</p>", RateLimitPerMinute: 100,
		},
		MaxAttempts: 3,
	}
	trace := []string{}
	mockMessageHistoryRepo.EXPECT().CountComplainedSinceForSenderDomain(gomock.Any(), "workspace-1", "example.com", gomock.Any()).Return(0, nil).AnyTimes()
	mockMessageHistoryRepo.EXPECT().CountSentSinceForSenderDomain(gomock.Any(), "workspace-1", "example.com", gomock.Any()).Return(0, nil).AnyTimes()
	mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "workspace-1", "entry-1").DoAndReturn(func(context.Context, string, string) error {
		trace = append(trace, "claim:MarkAsProcessing")
		return nil
	}).MaxTimes(1)
	mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).DoAndReturn(func(context.Context, domain.SendEmailProviderRequest, bool) error {
		trace = append(trace, "smtp:SendEmail")
		return sendErr
	}).MaxTimes(1)
	mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "workspace-1", gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, string, string, *domain.MessageHistory) error {
		trace = append(trace, "history:Upsert")
		return nil
	}).MaxTimes(1)
	if sendErr == nil {
		mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "workspace-1", "entry-1").DoAndReturn(func(context.Context, string, string) error {
			trace = append(trace, "queue:MarkAsSent")
			return nil
		}).MaxTimes(1)
	} else {
		mockQueueRepo.EXPECT().MarkAsFailed(gomock.Any(), "workspace-1", "entry-1", sendErr.Error(), gomock.Any()).DoAndReturn(func(context.Context, string, string, string, interface{}) error {
			trace = append(trace, "queue:MarkAsFailed")
			return nil
		}).MaxTimes(1)
	}

	w := NewEmailQueueWorker(mockQueueRepo, mockWorkspaceRepo, mockEmailService, mockMessageHistoryRepo, DefaultWorkerConfig(), mockLogger)
	w.ctx = context.Background()
	w.SetSendPipeline(&recordingPipeline{inner: &veridianSendPipeline{w: w}, trace: &trace, w: w})
	return w, workspace, entry, &trace
}

// Caracterisation (lot A, 29/10/2026) : l'ordre des etapes de processEntry et leur place par rapport a la prise
// de l'entree, au SMTP et a l'historique. Un changement d'ordre grille un domaine d'envoi (CLAUDE.md regle 4).
func TestProcessEntry_StageOrder_Success(t *testing.T) {
	w, ws, entry, trace := pipelineFixture(t, nil)
	w.processEntry(ws, entry)
	assert.Equal(t, []string{
		"Pre>", "Pre<",
		"Select>", "Select<",
		"PreRender>", "PreRender<",
		"rate:Wait",
		"PreSend>", "claim:MarkAsProcessing", "PreSend<",
		"smtp:SendEmail", "queue:MarkAsSent", "history:Upsert", "Record(ok)",
	}, *trace)
}

func TestProcessEntry_StageOrder_TransportFailure(t *testing.T) {
	w, ws, entry, trace := pipelineFixture(t, errors.New("SMTP connection failed"))
	w.processEntry(ws, entry)
	require.GreaterOrEqual(t, len(*trace), 12)
	assert.Equal(t, []string{
		"Pre>", "Pre<",
		"Select>", "Select<",
		"PreRender>", "PreRender<",
		"rate:Wait",
		"PreSend>", "claim:MarkAsProcessing", "PreSend<",
		"smtp:SendEmail", "Record(err)",
	}, (*trace)[:12], "Record(err) suit immediatement le transport, avant le traitement d'erreur")
}

// Une etape qui rend false arrete processEntry : rien de ce qui la suit ne s'execute.
func TestProcessEntry_StopHaltsTheChain(t *testing.T) {
	for _, stop := range []string{"Pre", "Select", "PreRender", "PreSend"} {
		t.Run(stop, func(t *testing.T) {
			w, ws, entry, trace := pipelineFixture(t, nil)
			rp := w.pipeline.(*recordingPipeline)
			rp.inner = stopAt{SendPipeline: rp.inner, stage: stop}
			w.processEntry(ws, entry)
			if stop != "PreSend" {
				assert.NotContains(t, *trace, "rate:Wait", "un envoi arrete avant PreSend ne consomme pas de jeton de debit")
			}
			assert.NotContains(t, *trace, "smtp:SendEmail")
			assert.NotContains(t, *trace, "Record(ok)")
			assert.Equal(t, stop+"<", (*trace)[len(*trace)-1], "la chaine s'arrete apres l'etape qui a rendu false")
		})
	}
}

type stopAt struct {
	SendPipeline
	stage string
}

func (s stopAt) Pre(sc *SendContext) bool {
	if s.stage == "Pre" {
		return false
	}
	return s.SendPipeline.Pre(sc)
}
func (s stopAt) Select(sc *SendContext) bool {
	if s.stage == "Select" {
		return false
	}
	return s.SendPipeline.Select(sc)
}
func (s stopAt) PreRender(sc *SendContext) bool {
	if s.stage == "PreRender" {
		return false
	}
	return s.SendPipeline.PreRender(sc)
}
func (s stopAt) PreSend(sc *SendContext) bool {
	if s.stage == "PreSend" {
		return false
	}
	return s.SendPipeline.PreSend(sc)
}

func TestSendPipeline_DefaultIsVeridianAndSetterReplaces(t *testing.T) {
	w := &EmailQueueWorker{}
	_, isDefault := w.sendPipeline().(*veridianSendPipeline)
	assert.True(t, isDefault, "sans pipeline pose, le pipeline Veridian s'applique (constructions litterales des tests)")
	custom := &recordingPipeline{}
	w.SetSendPipeline(custom)
	assert.Same(t, custom, w.sendPipeline())
	w.SetSendPipeline(nil)
	_, isDefault = w.sendPipeline().(*veridianSendPipeline)
	assert.True(t, isDefault)
}

// Pre passe AVANT la resolution de l'integration : une entree transactionnelle ou une relance sans J0 est reglee
// meme si son integration n'existe plus (ordre historique de processEntry).
func TestProcessEntry_PreRunsBeforeIntegrationLookup(t *testing.T) {
	w, ws, entry, trace := pipelineFixture(t, nil)
	entry.IntegrationID = "integration-inconnue"
	w.queueRepo.(*mocks.MockEmailQueueRepository).EXPECT().
		MarkAsProcessing(gomock.Any(), "workspace-1", "entry-1").Return(nil).AnyTimes()
	w.queueRepo.(*mocks.MockEmailQueueRepository).EXPECT().
		MarkAsFailed(gomock.Any(), "workspace-1", "entry-1", gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	w.messageHistoryRepo.(*mocks.MockMessageHistoryRepository).EXPECT().
		Upsert(gomock.Any(), "workspace-1", gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	w.processEntry(ws, entry)
	require.GreaterOrEqual(t, len(*trace), 2)
	assert.Equal(t, []string{"Pre>", "Pre<"}, (*trace)[:2])
	assert.NotContains(t, *trace, "Select>", "integration inconnue : l'entree echoue avant Select")
}

// Record(echec) ne libere le quota du jour que si le transport prouve que le relais n'a rien accepte :
// sans bail de quota, aucun appel de liberation ne doit planter ; un echec ambigu ne libere rien.
func TestVeridianSendPipeline_Record_FailureWithoutLeasesIsHarmless(t *testing.T) {
	w := &EmailQueueWorker{}
	p := &veridianSendPipeline{w: w}
	sc := &SendContext{Workspace: &domain.Workspace{ID: "workspace-1"}, Entry: &domain.EmailQueueEntry{ID: "entry-1"}}
	assert.NotPanics(t, func() { p.Record(sc, SendResult{Err: errors.New("421 timeout apres DATA")}) })
	assert.NotPanics(t, func() { p.Record(sc, SendResult{}) }, "succes sans journal de decision : rien a ecrire")
}

// Dans le pipeline : la garde finale refuse (ici la prise de la ligne échoue) ou le relais refuse avant acceptation,
// le créneau est rendu ; un refus APRÈS acceptation (ambigu) le garde, comme le quota.
func TestVeridianSendPipeline_ReleasesPacingWhenNothingLeaves(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	p := &veridianSendPipeline{w: env.worker}
	ws := &domain.Workspace{ID: "ws-1"}
	newSC := func(released *int) *SendContext {
		e := veridianTestEntry("e1", "client@ovh.fr", domain.EmailQueuePayload{})
		e.SourceType = domain.EmailQueueSourceMail
		sc := &SendContext{Workspace: ws, Entry: e, Integration: &domain.Integration{ID: "nord"}, Claim: func() bool { return false }}
		sc.selection.pacingUndo = func() { *released++ }
		return sc
	}

	released := 0
	assert.False(t, p.PreSend(newSC(&released)))
	assert.Equal(t, 1, released, "rien n'est parti à PreSend : créneau rendu")

	released = 0
	sc := newSC(&released)
	p.Record(sc, SendResult{Err: emailerror.BeforeAcceptance(errors.New("connection refused"))})
	assert.Equal(t, 1, released, "refus avant acceptation : créneau rendu")
	p.Record(sc, SendResult{Err: emailerror.BeforeAcceptance(errors.New("again"))})
	assert.Equal(t, 1, released, "rendu une seule fois")

	released = 0
	p.Record(newSC(&released), SendResult{Err: errors.New("timeout after DATA")})
	assert.Equal(t, 0, released, "issue ambiguë après DATA : le créneau reste consommé")
}

// La porte est BRANCHÉE dans le pipeline : un premier mail (J0) de séquence sans verdict s'arrête dès Pre, reporté.
func TestVeridianSendPipeline_PreRunsVerificationGate(t *testing.T) {
	env := newFMEnv(t)
	SetVeridianVerificationChecker(&fakeVerification{applies: true, d: VeridianVerificationDecision{Reason: domain.VeridianReasonVerificationMissing}})
	t.Cleanup(func() { SetVeridianVerificationChecker(nil) })
	env.history.EXPECT().GetByContact(gomock.Any(), "ws-1", gomock.Any(), gomock.Any(), gomock.Any(), 0).Return(nil, 0, nil).AnyTimes()
	env.autos.EXPECT().GetByID(gomock.Any(), "ws-1", fmAuto).Return(fmAutomation(domain.AutomationStatusLive), nil).AnyTimes()
	env.queue.EXPECT().SetNextRetry(gomock.Any(), "ws-1", "q-1", gomock.Any()).Return(nil)

	entry := fmEntry("j0a", "tpl-a")
	ok := (&veridianSendPipeline{w: env.worker}).Pre(&SendContext{Workspace: &domain.Workspace{ID: "ws-1"}, Entry: entry})
	assert.False(t, ok, "un premier contact sans verdict ne passe pas l'étape Pre")
	require.Len(t, env.journal.rows, 1)
	assert.Equal(t, domain.VeridianReasonVerificationMissing, env.journal.rows[0].Reason)
	assert.Empty(t, env.exits)
}

// L'arrêt automatique est BRANCHÉ dans Pre : une séquence coupée arrête l'entrée à cette étape.
func TestVeridianSendPipeline_PreRunsAutoPauseGate(t *testing.T) {
	env := newFMEnv(t)
	SetVeridianAutoPauseChecker(&fakeAutoPause{paused: true})
	t.Cleanup(func() { SetVeridianAutoPauseChecker(nil) })
	env.history.EXPECT().GetByContact(gomock.Any(), "ws-1", gomock.Any(), gomock.Any(), gomock.Any(), 0).Return(nil, 0, nil).AnyTimes()
	env.autos.EXPECT().GetByID(gomock.Any(), "ws-1", fmAuto).Return(fmAutomation(domain.AutomationStatusLive), nil).AnyTimes()

	ok := (&veridianSendPipeline{w: env.worker}).Pre(&SendContext{Workspace: &domain.Workspace{ID: "ws-1"}, Entry: fmEntry("j0a", "tpl-a")})
	assert.False(t, ok, "séquence coupée : l'entrée s'arrête à Pre")
	require.Len(t, env.journal.rows, 1)
	assert.Equal(t, domain.VeridianReasonAutomationPaused, env.journal.rows[0].Reason)
}

// Échelle de réveils (25/12/2026, guilhemjacquet : 3 322 entrées relues à chaque jeton) : trois entrées de la même
// classe bloquées au même tour ne se réveillent plus ensemble. 1/min : la deuxième attend un pas (60 s) de plus que la
// première, la troisième deux pas. Le premier réveil garde le délai d'avant (jeton suivant, dispersé).
func TestProcessEntry_RateWaitHerdIsSpreadOnTheWakeLadder(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	workspace := veridianTestWorkspace(map[string]float64{"google": 1}, 6000)

	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "e0").Return(nil)
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e0").Return(nil)
	wakes := map[string]time.Duration{}
	env.mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Times(3).
		DoAndReturn(func(_ context.Context, _ string, id string, at time.Time) error {
			wakes[id] = time.Until(at)
			return nil
		})

	env.worker.processEntry(workspace, veridianTestEntry("e0", "z@gmail.com", domain.EmailQueuePayload{}))
	for _, id := range []string{"e1", "e2", "e3"} {
		env.worker.processEntry(workspace, veridianTestEntry(id, id+"@gmail.com", domain.EmailQueuePayload{}))
	}
	require.Len(t, wakes, 3)
	assert.InDelta(t, 60, (wakes["e2"] - wakes["e1"]).Seconds(), 2, "un pas entre deux réveils")
	assert.InDelta(t, 60, (wakes["e3"] - wakes["e2"]).Seconds(), 2)
	assert.Less(t, wakes["e1"], 80*time.Second, "le premier réveil reste au jeton suivant")
}

// Fiche 122 : la place prise dans le plafond de la séquence est rendue dès que le mail ne part pas, sinon une séquence de 30 par jour
// en enverrait moins ; elle reste prise dès que le relais a pu accepter le mail, sinon elle en enverrait plus.
func TestPreSend_SequencePlaceGivenBackOnlyWhenNothingLeft(t *testing.T) {
	const sequence, classe = domain.VeridianDailyQuotaKindSequence, domain.VeridianDailyQuotaKindProviderClass
	for nom, c := range map[string]struct {
		classePrise bool
		envoi       error
		rendues     []string
	}{
		"le plafond de classe refuse":        {false, nil, []string{sequence}},
		"envoyé":                             {true, nil, nil},
		"refusé avant acceptation":           {true, emailerror.BeforeAcceptance(errors.New("connexion refusée")), []string{sequence, classe}},
		"coupure après le contenu : douteux": {true, errors.New("timeout après DATA"), nil},
	} {
		t.Run(nom, func(t *testing.T) {
			env := newVeridianThrottleTestEnv(t)
			repo := &quotaTestRepository{MessageHistoryRepository: env.mockMessageHistoryRepo, outcomes: map[string]quotaTestOutcome{
				classe: {result: domain.VeridianDailyQuotaReservationResult{Reserved: c.classePrise, Used: 1}},
			}}
			w := env.worker
			w.messageHistoryRepo = repo
			ctrl := gomock.NewController(t)
			autos, replies := mocks.NewMockAutomationRepository(ctrl), mocks.NewMockVeridianContactReplyRepository(ctrl)
			autos.EXPECT().GetByID(gomock.Any(), "ws-1", "seq").Return(&domain.Automation{ID: "seq", Status: domain.AutomationStatusLive}, nil).AnyTimes()
			replies.EXPECT().Bloque(gomock.Any(), "ws-1", gomock.Any()).Return(false, nil).AnyTimes()
			w.SetAutomationSendGuard(autos, mocks.NewMockContactListRepository(ctrl), replies)
			SetVeridianSequenceCapChecker(&plafondFactice{place: VeridianSequenceCap{Applies: true, Reserved: true, Used: 1, Cap: 30}})
			t.Cleanup(func() { SetVeridianSequenceCapChecker(nil) })

			entry := veridianTestEntryFrom("e", "lead@outlook.com", "bot@send.test", domain.EmailQueuePayload{VeridianProviderClass: "microsoft"})
			entry.SourceType, entry.SourceID = domain.EmailQueueSourceAutomation, "seq"
			ws := veridianTestWorkspaceWithCaps(map[string]int{"microsoft": 1}, 0)
			env.mockMessageHistoryRepo.EXPECT().CountComplainedSinceForSenderDomain(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
			env.mockMessageHistoryRepo.EXPECT().CountSentSinceForSenderDomain(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
			if !c.classePrise {
				env.mockQueueRepo.EXPECT().SetNextRetryAndRefundAttempt(gomock.Any(), "ws-1", entry.ID, gomock.Any()).Return(nil)
			}
			sc := &SendContext{Workspace: ws, Entry: entry, Integration: &ws.Integrations[0], Claim: func() bool { return true }}
			p := &veridianSendPipeline{w: w}
			require.Equal(t, c.classePrise, p.PreSend(sc))
			if c.classePrise {
				p.Record(sc, SendResult{Err: c.envoi})
			}
			assert.ElementsMatch(t, c.rendues, repo.released)
		})
	}
}

// La retenue de la boîte illisible est BRANCHÉE dans Pre (fiche 134) : une relance dont la boîte refuse depuis 8 jours est reportée
// avec sa raison, sans essai usé ; la boîte saine ne retient rien.
func TestVeridianSendPipeline_PreRunsRetenueIllisible(t *testing.T) {
	env := rnSetup(t, true, rnAwaiting{"box-1": rnNow.Add(-8 * 24 * time.Hour)}, rnSyncs{"box-1": rnRefusedSync(8 * 24 * time.Hour)})
	ws := rnWorkspace(true)
	env.queue.EXPECT().SetNextRetry(gomock.Any(), "ws-1", "q-1", gomock.Any()).Return(nil).Times(1)

	ok := (&veridianSendPipeline{w: env.worker}).Pre(&SendContext{Workspace: ws, Entry: fmEntry("j4", "tpl-relance")})
	assert.False(t, ok, "relance retenue : pas d'envoi, pas de sélection d'expéditeur")
	require.Len(t, env.journal.rows, 1)
	assert.Equal(t, domain.VeridianReasonReplyBoxUnreadable, env.journal.rows[0].Reason)
	assert.Empty(t, env.exits)
}

// La suspension de l'espace passe avant toute autre porte, y compris celle des mails de service, qui part par un chemin à part (fiche 138).
// Un espace repris suit la chaîne habituelle : la porte suivante est bien consultée.
func TestSendPipeline_SuspensionComesFirst(t *testing.T) {
	c := &plafondFactice{today: VeridianSequenceCap{Applies: true, Used: 30, Cap: 30}}
	w, repo, ws, e := bancPlafond(t, c)
	t.Cleanup(func() { SetVeridianSuspensionReader(nil) })
	repo.EXPECT().SetNextRetry(gomock.Any(), "ws", "e", gomock.Any()).Return(nil).Times(2)

	SetVeridianSuspensionReader(suspensionFactice{suspendu: true})
	require.False(t, (&veridianSendPipeline{w: w}).Pre(&SendContext{Workspace: ws, Entry: e}))
	require.Empty(t, c.appels, "aucune autre porte n'est consultée pendant la suspension")

	SetVeridianSuspensionReader(suspensionFactice{})
	require.False(t, (&veridianSendPipeline{w: w}).Pre(&SendContext{Workspace: ws, Entry: e}))
	require.NotEmpty(t, c.appels, "espace repris : le plafond de séquence est de nouveau lu")
}

// Dans la vraie chaîne : trois mails retenus par l'étalement. Réglage ouvert à l'espace, aucun n'attend plus de deux minutes avant d'être relu ;
// fermé, chacun garde son créneau d'avance.
func TestProcessEntry_PacedWaitersAreReadClosely(t *testing.T) {
	for reglage, pres := range map[string]bool{"ws-1": true, "": false} {
		t.Run("réglage "+reglage, func(t *testing.T) {
			t.Setenv(veridianPacedRereadEnv, reglage)
			env := newVeridianThrottleTestEnv(t)
			workspace := veridianTestWorkspace(map[string]float64{"google": 600}, 6000)
			for i := range workspace.Integrations {
				workspace.Integrations[i].EmailProvider.VeridianSendingWindow = pacingWindowAllDay()
			}
			id := veridianTestEntry("x", "x@gmail.com", domain.EmailQueuePayload{}).IntegrationID
			SetVeridianPacingPlanner(&fakePacingPlanner{plan: map[string]VeridianPaceInput{id: {Remaining: 4, Known: true, MinutesLeft: 60}}})
			t.Cleanup(func() { SetVeridianPacingPlanner(nil) })
			veridianPacerHolder.Load().slots[veridianPacingKey("ws-1", id)] = veridianPacingSlot{last: time.Now(), factor: 1}
			var reveils []time.Duration
			env.mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Times(3).
				DoAndReturn(func(_ context.Context, _, _ string, at time.Time) error {
					reveils = append(reveils, time.Until(at))
					return nil
				})
			for _, e := range []string{"e1", "e2", "e3"} {
				entry := veridianTestEntry(e, e+"@gmail.com", domain.EmailQueuePayload{})
				entry.SourceType = domain.EmailQueueSourceBroadcast
				env.worker.processEntry(workspace, entry)
			}
			require.Len(t, reveils, 3)
			if pres {
				assert.LessOrEqual(t, reveils[2], veridianPacedNearReread)
			} else {
				assert.InDelta(t, 36*60, reveils[2].Seconds(), 5, "troisième créneau : trois fois douze minutes")
			}
		})
	}
}

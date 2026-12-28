package queue

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/emailerror"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// veridianAllowAutomationSend configure les trois garde-fous finaux
// d'automation (cf. veridian_automation_send_guard.go) en mode "tout est
// permis" : automation live, destinataire sans réponse, aucune liste à
// vérifier (ListID vide des deux côtés). Nécessaire dès qu'une entrée de test
// porte SourceType=Automation, sinon le worker les traite comme non
// configurés et échoue FERMÉ (comportement voulu en prod, pas ce que ces
// tests de failover de pool veulent exercer).
func veridianAllowAutomationSend(t *testing.T, env *veridianThrottleTestEnv, automationID, contactEmail string) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	automationRepo := mocks.NewMockAutomationRepository(ctrl)
	contactListRepo := mocks.NewMockContactListRepository(ctrl)
	replyRepo := mocks.NewMockVeridianContactReplyRepository(ctrl)
	automationRepo.EXPECT().
		GetByID(gomock.Any(), "ws-1", automationID).
		Return(&domain.Automation{ID: automationID, Status: domain.AutomationStatusLive}, nil).
		AnyTimes()
	replyRepo.EXPECT().HasReplied(gomock.Any(), "ws-1", contactEmail).Return(false, nil).AnyTimes()
	// Porte « premier mail livre » (veridian_first_mail_gate.go) : lit l'historique du contact.
	// Repli declare EN DERNIER (gomock prend la premiere attente non epuisee) : un test qui
	// attend un historique precis doit declarer le sien AVANT d'appeler ce helper, en AnyTimes.
	env.mockMessageHistoryRepo.EXPECT().
		GetByContact(gomock.Any(), "ws-1", gomock.Any(), contactEmail, gomock.Any(), gomock.Any()).
		Return(nil, 0, nil).AnyTimes()
	env.worker.SetAutomationSendGuard(automationRepo, contactListRepo, replyRepo)
}

// === Veridian — failover de pool à l'envoi (mission 2026-10-05) ===
//
// Reproduit puis corrige le défaut constaté en prod sur robertbrunon : un pool
// de deux intégrations SMTP, la première au plafond du jour, la seconde avec
// de la marge. Avant ce fork, l'entrée était reportée au lendemain sans
// jamais regarder la seconde intégration — le pool ne servait à rien.

// --- Helpers ---

func veridianTestPoolIntegration(id, senderEmail string) domain.Integration {
	verified := time.Now().Add(-48 * time.Hour)
	return domain.Integration{
		ID:   id,
		Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{
			Kind:                        domain.EmailProviderKindSMTP,
			RateLimitPerMinute:          6000,
			VeridianTransportVerifiedAt: &verified,
			Senders: []domain.EmailSender{
				{ID: "sender-" + id, Email: senderEmail, Name: "Veridian", IsDefault: true},
			},
		},
	}
}

func veridianTestPoolWorkspace(poolIDs []string, integrations []domain.Integration, classCaps map[string]int) *domain.Workspace {
	return &domain.Workspace{
		ID: "ws-1",
		Settings: domain.WorkspaceSettings{
			VeridianMarketingEmailProviderIDs: poolIDs,
			VeridianProviderClassDailyCap:     classCaps,
		},
		Integrations: integrations,
	}
}

// veridianExpectHealthyReputation arme les deux COUNT du fusible de
// réputation (veridian_reputation_gate.go) pour qu'un domaine émetteur donné
// soit toujours vu comme sain (zéro plainte, zéro volume → rien à geler).
// AnyTimes() : le nombre d'appels dépend de l'ordre d'essai des candidats,
// qui n'est pas ce que ces tests veulent prouver.
func veridianExpectHealthyReputation(env *veridianThrottleTestEnv, workspaceID, senderDomain string) {
	env.mockMessageHistoryRepo.EXPECT().
		CountComplainedSinceForSenderDomain(gomock.Any(), workspaceID, senderDomain, gomock.Any()).
		Return(0, nil).AnyTimes()
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), workspaceID, senderDomain, gomock.Any()).
		Return(0, nil).AnyTimes()
}

// newVeridianPoolQuotaRepo construit le repo de test qui satisfait à la fois
// MessageHistoryRepository (délégué au mock gomock, pour les gates coarse) et
// VeridianDailyQuotaRepository (réserve systématiquement, comme un pool avec
// de la marge réelle). Réutilise quotaTestRepository, déjà défini dans
// veridian_daily_quota_test.go (même package).
func newVeridianPoolQuotaRepo(env *veridianThrottleTestEnv) *quotaTestRepository {
	return &quotaTestRepository{
		MessageHistoryRepository: env.mockMessageHistoryRepo,
		outcomes: map[string]quotaTestOutcome{
			domain.VeridianDailyQuotaKindProviderClass: {result: domain.VeridianDailyQuotaReservationResult{Reserved: true, Used: 1}},
		},
	}
}

// === 1. Reproduction + correctif du défaut du 05/10 ===

// TestEmailQueueWorker_ProcessEntry_PoolFailoverWhenAssignedIntegrationCapped
// est LE test qui reproduit le défaut : sans le correctif de ce fork, nord
// est au plafond, l'entrée est reportée (SetNextRetry, aucun SendEmail) même
// si relai a de la marge. Avec le correctif, l'entrée part par relai
// aujourd'hui : From, IntegrationID et ProviderKind sont réécrits sur relai.
func TestEmailQueueWorker_ProcessEntry_PoolFailoverWhenAssignedIntegrationCapped(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	workspace := veridianTestPoolWorkspace(
		[]string{"nord", "relai"},
		[]domain.Integration{nord, relai},
		map[string]int{"google": 1},
	)

	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"
	entry.Payload.FromName = "Veridian"

	veridianExpectHealthyReputation(env, "ws-1", "nord-propre.example")
	veridianExpectHealthyReputation(env, "ws-1", "relai-agence.example")

	// nord a déjà consommé son plafond du jour sur la classe google ; relai a
	// toute sa marge.
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForClassAndSenderDomain(gomock.Any(), "ws-1", "google", "nord-propre.example", gomock.Any()).
		Return(1, nil)
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForClassAndSenderDomain(gomock.Any(), "ws-1", "google", "relai-agence.example", gomock.Any()).
		Return(0, nil)

	env.worker.messageHistoryRepo = newVeridianPoolQuotaRepo(env)

	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "e1").Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e1").Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)

	var sentReq domain.SendEmailProviderRequest
	env.mockEmailService.EXPECT().
		SendEmail(gomock.Any(), gomock.Any(), true).
		DoAndReturn(func(_ context.Context, req domain.SendEmailProviderRequest, _ bool) error {
			sentReq = req
			return nil
		})

	// Aucun report : le bug reproduit ici est exactement un appel à
	// SetNextRetry à la place de l'envoi via relai.
	env.mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	env.worker.processEntry(workspace, entry)

	require.Equal(t, "relai", sentReq.IntegrationID)
	assert.Equal(t, "hello@relai-agence.example", sentReq.FromAddress)
	assert.Equal(t, "relai", entry.IntegrationID, "l'entrée doit être réécrite sur l'intégration qui a réellement envoyé")
	assert.Equal(t, "hello@relai-agence.example", entry.Payload.FromAddress)
	assert.Equal(t, domain.EmailProviderKindSMTP, entry.ProviderKind)
}

// TestEmailQueueWorker_ProcessEntry_PoolFailover_NoneHaveRoom_Reschedules
// prouve le symétrique : si AUCUN membre du pool n'a de marge, l'entrée est
// reportée (pas de SendEmail), exactement comme avant ce fork pour une
// intégration seule.
func TestEmailQueueWorker_ProcessEntry_PoolFailover_NoneHaveRoom_Reschedules(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	workspace := veridianTestPoolWorkspace(
		[]string{"nord", "relai"},
		[]domain.Integration{nord, relai},
		map[string]int{"google": 1},
	)

	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"

	veridianExpectHealthyReputation(env, "ws-1", "nord-propre.example")
	veridianExpectHealthyReputation(env, "ws-1", "relai-agence.example")

	// Les deux infras sont au plafond.
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForClassAndSenderDomain(gomock.Any(), "ws-1", "google", "nord-propre.example", gomock.Any()).
		Return(1, nil)
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForClassAndSenderDomain(gomock.Any(), "ws-1", "google", "relai-agence.example", gomock.Any()).
		Return(1, nil)

	env.mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), "ws-1", "e1", gomock.Any()).Return(nil)
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Times(0)
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	env.worker.processEntry(workspace, entry)

	// Non-réécrit : l'entrée reste attribuée à son intégration d'origine pour
	// le prochain essai (relecture fraîche de la ligne au prochain tick).
	assert.Equal(t, "nord", entry.IntegrationID)
}

// === 2. Répartition : deux membres à 300/jour, 600 messages dus ===

// TestEmailQueueWorker_ProcessEntry_PoolFailover_SplitsLoadAcrossBothMembers
// exerce 600 entrées assignées à nord avec un plafond de classe de 300 par
// infra. Un compteur en mémoire (poolCapTestRepo) tient lieu de
// message_history : les 300 premières partent par nord, puis nord atteint
// son plafond et les 300 suivantes basculent sur relai. Les deux envoient.
type poolCapTestRepo struct {
	domain.MessageHistoryRepository
	mu     chan struct{} // utilisé comme mutex trivial (buffered chan de taille 1)
	sentBy map[string]int
	cap    int
}

func newPoolCapTestRepo(cap int) *poolCapTestRepo {
	r := &poolCapTestRepo{mu: make(chan struct{}, 1), sentBy: map[string]int{}, cap: cap}
	r.mu <- struct{}{}
	return r
}

func (r *poolCapTestRepo) lock()   { <-r.mu }
func (r *poolCapTestRepo) unlock() { r.mu <- struct{}{} }

func (r *poolCapTestRepo) CountSentSinceForClassAndSenderDomain(_ context.Context, _ string, _ string, senderDomain string, _ time.Time) (int, error) {
	r.lock()
	defer r.unlock()
	return r.sentBy[senderDomain], nil
}
func (r *poolCapTestRepo) CountComplainedSinceForSenderDomain(context.Context, string, string, time.Time) (int, error) {
	return 0, nil
}
func (r *poolCapTestRepo) CountSentSinceForSenderDomain(_ context.Context, _ string, senderDomain string, since time.Time) (int, error) {
	// Appelé aussi par le fusible de réputation (fenêtre 7j) : réutilise le
	// même compteur, toujours sous le seuil de bounce (aucun bounce simulé).
	r.lock()
	defer r.unlock()
	return r.sentBy[senderDomain], nil
}
func (r *poolCapTestRepo) CountHardBouncedSinceForSenderDomain(context.Context, string, string, time.Time) (int, error) {
	return 0, nil
}
func (r *poolCapTestRepo) ReputationCountsByClassSinceForSenderDomain(context.Context, string, string, time.Time) (map[string]domain.VeridianReputationCounts, error) {
	return map[string]domain.VeridianReputationCounts{}, nil
}
func (r *poolCapTestRepo) RecentClassOutcomesForSenderDomain(context.Context, string, string, string, int, time.Time) (int, int, error) {
	return 0, 0, nil
}
func (r *poolCapTestRepo) ListUnclassifiedSuccessfulMessagesSince(context.Context, string, time.Time) ([]domain.VeridianUnclassifiedSuccessfulMessage, error) {
	return nil, nil
}
func (r *poolCapTestRepo) SetMessageProviderClassIfEmpty(context.Context, string, string, string) error {
	return nil
}
func (r *poolCapTestRepo) ReserveDailyQuota(_ context.Context, _ string, reservation domain.VeridianDailyQuotaReservation) (domain.VeridianDailyQuotaReservationResult, error) {
	r.lock()
	defer r.unlock()
	domainKey := reservation.Key.SenderDomain
	used := r.sentBy[domainKey]
	if used >= reservation.Cap {
		return domain.VeridianDailyQuotaReservationResult{Reserved: false, Used: used}, nil
	}
	r.sentBy[domainKey] = used + 1
	return domain.VeridianDailyQuotaReservationResult{Reserved: true, Used: used + 1}, nil
}
func (r *poolCapTestRepo) ReleaseDailyQuota(_ context.Context, _, _, _ string) error { return nil }
func (r *poolCapTestRepo) Upsert(context.Context, string, string, *domain.MessageHistory) error {
	return nil
}

func TestEmailQueueWorker_ProcessEntry_PoolFailover_SplitsLoadAcrossBothMembers(t *testing.T) {
	const perInfraCap = 300
	const totalDue = 600

	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	workspace := veridianTestPoolWorkspace(
		[]string{"nord", "relai"},
		[]domain.Integration{nord, relai},
		map[string]int{"google": perInfraCap},
	)

	env := newVeridianThrottleTestEnv(t)
	env.worker.messageHistoryRepo = newPoolCapTestRepo(perInfraCap)

	// Expectations posées UNE SEULE FOIS (gomock.Any() sur l'id) : les 600
	// itérations partagent les mêmes attentes, seul le compteur ci-dessous
	// distingue qui a réellement envoyé quoi.
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", gomock.Any()).Return(nil).AnyTimes()
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", gomock.Any()).Return(nil).AnyTimes()
	env.mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	env.mockQueueRepo.EXPECT().SetNextRetryAndRefundAttempt(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	sentCount := map[string]int{}
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).DoAndReturn(
		func(_ context.Context, req domain.SendEmailProviderRequest, _ bool) error {
			sentCount[req.IntegrationID]++
			return nil
		}).AnyTimes()

	for i := 0; i < totalDue; i++ {
		id := fmt.Sprintf("e%d", i)
		entry := veridianTestEntry(id, "lead@gmail.com", domain.EmailQueuePayload{})
		entry.IntegrationID = "nord"
		entry.Payload.FromAddress = "hello@nord-propre.example"
		entry.ID = id
		entry.MessageID = "msg-" + id

		env.worker.processEntry(workspace, entry)
	}

	assert.Equal(t, perInfraCap, sentCount["nord"], "nord doit envoyer jusqu'à son plafond")
	assert.Equal(t, perInfraCap, sentCount["relai"], "relai doit absorber tout le reste jusqu'à SON plafond")
	assert.Equal(t, totalDue, sentCount["nord"]+sentCount["relai"], "les 600 messages dus partent, répartis sur les deux relais")
}

// === 3. Continuité de séquence : relance garde le même expéditeur que J0 ===

func veridianTestAutomationEntry(id, automationID, contactEmail, from string) *domain.EmailQueueEntry {
	e := veridianTestEntry(id, contactEmail, domain.EmailQueuePayload{FromAddress: from})
	e.SourceType = domain.EmailQueueSourceAutomation
	e.SourceID = automationID
	e.MessageID = "msg-" + id
	e.IntegrationID = "nord" // veridianTestEntry défaut sur "int-1", absent du pool nord/relai de ces tests
	return e
}

func veridianTestSequenceHistory(automationID, contactEmail, integrationID, senderEmail string, sentAt time.Time) []*domain.MessageHistory {
	aid := automationID
	return []*domain.MessageHistory{
		{
			ID:                  "j0-msg",
			ContactEmail:        contactEmail,
			AutomationID:        &aid,
			SentAt:              &sentAt,
			VeridianProfileID:   integrationID,
			VeridianSenderEmail: senderEmail,
		},
	}
}

// TestEmailQueueWorker_SequenceContinuity_KeepsAnchorWhenAvailable_EvenIfCappedToday
// : J0 est parti par nord. La relance (J+4) est aussi assignée à nord, qui
// est capped AUJOURD'HUI, mais nord a encore envoyé dans les dernières 48h
// (disponible). La relance NE BASCULE PAS sur relai : elle est reportée.
func TestEmailQueueWorker_SequenceContinuity_KeepsAnchorWhenAvailable_EvenIfCappedToday(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	workspace := veridianTestPoolWorkspace(
		[]string{"nord", "relai"},
		[]domain.Integration{nord, relai},
		map[string]int{"google": 1},
	)

	entry := veridianTestAutomationEntry("relance1", "automation-1", "lead@gmail.com", "hello@nord-propre.example")

	j0SentAt := time.Now().Add(-4 * 24 * time.Hour)
	env.mockMessageHistoryRepo.EXPECT().
		GetByContact(gomock.Any(), "ws-1", gomock.Any(), "lead@gmail.com", gomock.Any(), 0).
		Return(veridianTestSequenceHistory("automation-1", "lead@gmail.com", "nord", "hello@nord-propre.example", j0SentAt), 1, nil).AnyTimes()
	veridianAllowAutomationSend(t, env, "automation-1", "lead@gmail.com")

	// L'ancre (nord) a encore envoyé il y a moins de 48h → disponible.
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), "ws-1", "nord-propre.example", gomock.Any()).
		Return(1, nil)

	veridianExpectHealthyReputation(env, "ws-1", "nord-propre.example")

	// nord est capped aujourd'hui sur la classe google.
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForClassAndSenderDomain(gomock.Any(), "ws-1", "google", "nord-propre.example", gomock.Any()).
		Return(1, nil)

	env.mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), "ws-1", "relance1", gomock.Any()).Return(nil)
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Times(0)

	env.worker.processEntry(workspace, entry)

	assert.Equal(t, "nord", entry.IntegrationID, "la relance reste sur l'expéditeur de J0, même capped aujourd'hui")
}

// TestEmailQueueWorker_SequenceContinuity_SwitchesWhenAnchorUnavailable48h : J0
// est parti par nord, qui n'a RIEN envoyé depuis plus de 48h (indisponible).
// La relance bascule alors sur relai, qui a de la marge.
func TestEmailQueueWorker_SequenceContinuity_SwitchesWhenAnchorUnavailable48h(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	workspace := veridianTestPoolWorkspace(
		[]string{"nord", "relai"},
		[]domain.Integration{nord, relai},
		map[string]int{}, // aucun plafond de classe : seule l'indisponibilité de l'ancre est en jeu
	)

	entry := veridianTestAutomationEntry("relance1", "automation-1", "lead@gmail.com", "hello@nord-propre.example")

	j0SentAt := time.Now().Add(-10 * 24 * time.Hour)
	env.mockMessageHistoryRepo.EXPECT().
		GetByContact(gomock.Any(), "ws-1", gomock.Any(), "lead@gmail.com", gomock.Any(), 0).
		Return(veridianTestSequenceHistory("automation-1", "lead@gmail.com", "nord", "hello@nord-propre.example", j0SentAt), 1, nil).AnyTimes()
	veridianAllowAutomationSend(t, env, "automation-1", "lead@gmail.com")

	// nord n'a RIEN envoyé depuis plus de 48h → indisponible.
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), "ws-1", "nord-propre.example", gomock.Any()).
		Return(0, nil)

	veridianExpectHealthyReputation(env, "ws-1", "relai-agence.example")
	// nord reste essayé en dernier recours (toujours joignable techniquement,
	// juste déprioritisé) : le fusible de réputation doit pouvoir être
	// évalué si relai échouait, mais ici relai gagne avant qu'on l'atteigne.

	repo := newVeridianPoolQuotaRepo(env)
	env.worker.messageHistoryRepo = repo

	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "relance1").Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "relance1").Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)

	var sentReq domain.SendEmailProviderRequest
	env.mockEmailService.EXPECT().
		SendEmail(gomock.Any(), gomock.Any(), true).
		DoAndReturn(func(_ context.Context, req domain.SendEmailProviderRequest, _ bool) error {
			sentReq = req
			return nil
		})

	env.worker.processEntry(workspace, entry)

	assert.Equal(t, "relai", sentReq.IntegrationID, "l'ancre est indisponible depuis plus de 48h : la relance peut changer de domaine")
	assert.Equal(t, "relai", entry.IntegrationID)
}

// === 4. Fonctions pures : ordre des candidats (zéro I/O) ===

func TestVeridianFailoverCandidateIDs_AnchorAvailable_StaysAloneNoFallback(t *testing.T) {
	got := veridianFailoverCandidateIDs([]string{"nord", "relai"}, "nord", "nord", true, true)
	assert.Equal(t, []string{"nord"}, got)
}

func TestVeridianFailoverCandidateIDs_AnchorUnavailable_OpensFailoverAnchorLast(t *testing.T) {
	got := veridianFailoverCandidateIDs([]string{"nord", "relai"}, "nord", "nord", true, false)
	assert.Equal(t, []string{"relai", "nord"}, got)
}

func TestVeridianFailoverCandidateIDs_NoAnchor_AssignedFirstThenPool(t *testing.T) {
	got := veridianFailoverCandidateIDs([]string{"nord", "relai", "tiers"}, "relai", "", false, false)
	assert.Equal(t, []string{"relai", "nord", "tiers"}, got)
}

func TestVeridianFailoverCandidateIDs_NoAssignedID_PoolOrderPreserved(t *testing.T) {
	got := veridianFailoverCandidateIDs([]string{"nord", "relai"}, "", "", false, false)
	assert.Equal(t, []string{"nord", "relai"}, got)
}

// === 5. Exclusion de classe préservée : repli si un seul candidat exclut ===

func TestEmailQueueWorker_ProcessEntry_ExcludedOnOneCandidateFallsOverToOther(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	nord.EmailProvider.VeridianExcludedProviderClasses = []string{"google"}
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	workspace := veridianTestPoolWorkspace(
		[]string{"nord", "relai"},
		[]domain.Integration{nord, relai},
		nil,
	)

	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"

	veridianExpectHealthyReputation(env, "ws-1", "relai-agence.example")
	repo := newVeridianPoolQuotaRepo(env)
	env.worker.messageHistoryRepo = repo

	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "e1").Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e1").Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)

	var sentReq domain.SendEmailProviderRequest
	env.mockEmailService.EXPECT().
		SendEmail(gomock.Any(), gomock.Any(), true).
		DoAndReturn(func(_ context.Context, req domain.SendEmailProviderRequest, _ bool) error {
			sentReq = req
			return nil
		})

	env.worker.processEntry(workspace, entry)

	assert.Equal(t, "relai", sentReq.IntegrationID, "nord exclut google, relai ne l'exclut pas : relai doit envoyer")
}

func TestEmailQueueWorker_ProcessEntry_ExcludedOnEveryCandidateFailsPermanently(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	nord.EmailProvider.VeridianExcludedProviderClasses = []string{"google"}
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	relai.EmailProvider.VeridianExcludedProviderClasses = []string{"google"}
	workspace := veridianTestPoolWorkspace(
		[]string{"nord", "relai"},
		[]domain.Integration{nord, relai},
		nil,
	)

	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"

	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "e1").Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.mockQueueRepo.EXPECT().Delete(gomock.Any(), "ws-1", "e1").Return(nil)
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Times(0)

	env.worker.processEntry(workspace, entry)
}

// === 5. Repartition sous DEBIT de classe (incident 06/10) ===
//
// Constat : avec un debit de classe etale (~0,45/min par integration), nord
// n'atteint jamais son plafond journalier ; la bascule vers un autre membre
// du pool ne se declenchait donc jamais. Cause : veridianProviderClassGate
// indexait le limiter de debit sur entry.IntegrationID (l'integration
// ASSIGNEE) et non sur le candidat evalue : le seau de nord etait consomme
// puis relu pour relai, qui paraissait donc toujours bride.

// poolThrottleTestRepo : comme poolCapTestRepo, mais le comptage "recent" par
// classe (graine du limiter, fenetre = intervalle de debit) renvoie 0 : dans
// la simulation, l'horloge a avance d'un intervalle entre deux ticks.
type poolThrottleTestRepo struct{ *poolCapTestRepo }

func (r *poolThrottleTestRepo) CountSentSinceForClassAndSenderDomain(context.Context, string, string, string, time.Time) (int, error) {
	return 0, nil
}

func TestEmailQueueWorker_ProcessEntry_PoolSplitsLoadUnderClassThrottle(t *testing.T) {
	const perInfraCap = 300
	const totalDue = 600

	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	workspace := veridianTestPoolWorkspace(
		[]string{"nord", "relai"},
		[]domain.Integration{nord, relai},
		map[string]int{"google": perInfraCap},
	)
	workspace.Settings.VeridianProviderClassRates = map[string]float64{"google": 0.45}

	env := newVeridianThrottleTestEnv(t)
	env.worker.messageHistoryRepo = &poolThrottleTestRepo{newPoolCapTestRepo(perInfraCap)}

	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", gomock.Any()).Return(nil).AnyTimes()
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", gomock.Any()).Return(nil).AnyTimes()
	env.mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	env.mockQueueRepo.EXPECT().SetNextRetryAndRefundAttempt(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	sentCount := map[string]int{}
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).DoAndReturn(
		func(_ context.Context, req domain.SendEmailProviderRequest, _ bool) error {
			sentCount[req.IntegrationID]++
			return nil
		}).AnyTimes()

	pending := make([]*domain.EmailQueueEntry, 0, totalDue)
	for i := 0; i < totalDue; i++ {
		id := fmt.Sprintf("e%d", i)
		entry := veridianTestEntry(id, "lead@gmail.com", domain.EmailQueuePayload{})
		entry.IntegrationID = "nord"
		entry.Payload.FromAddress = "hello@nord-propre.example"
		entry.MessageID = "msg-" + id
		pending = append(pending, entry)
	}

	// Une journee simulee : chaque tick = un intervalle de debit (le seau de
	// chaque integration a recupere son jeton). Le worker voit 2 entrees dues
	// par tick (une par integration de debit disponible).
	const ticks = 300
	for tick := 0; tick < ticks && len(pending) > 0; tick++ {
		env.worker.providerClassLimiter.Clear()
		attempts := 2
		if attempts > len(pending) {
			attempts = len(pending)
		}
		var still []*domain.EmailQueueEntry
		for _, entry := range pending[:attempts] {
			before := sentCount["nord"] + sentCount["relai"]
			env.worker.processEntry(workspace, entry)
			if sentCount["nord"]+sentCount["relai"] == before {
				still = append(still, entry)
			}
		}
		pending = append(still, pending[attempts:]...)
	}

	assert.Equal(t, perInfraCap, sentCount["nord"], "nord envoie a son debit, jusqu'a son plafond")
	assert.Equal(t, perInfraCap, sentCount["relai"], "relai envoie aussi a son propre debit : le debit de nord ne doit pas le brider")
	assert.Equal(t, 0, len(pending), "les 600 messages dus partent dans la journee simulee")
}

// --- Pause d'un profil (veridian_paused) : respectée par la sélection du worker ---

func planPauseWorkspace(pausedIDs ...string) *domain.Workspace {
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	for _, id := range pausedIDs {
		if id == "nord" {
			nord.EmailProvider.VeridianPaused = true
		}
		if id == "relai" {
			relai.EmailProvider.VeridianPaused = true
		}
	}
	return veridianTestPoolWorkspace([]string{"nord", "relai"}, []domain.Integration{nord, relai}, nil)
}

func TestVeridianSelectSendable_PausedProfileFailsOverToNextPoolMember(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := planPauseWorkspace("nord")
	veridianExpectHealthyReputation(env, "ws-1", "relai-agence.example")
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"

	sel := env.worker.veridianSelectSendableIntegration(ws, entry, ws.GetIntegrationByID("nord"))
	require.NotNil(t, sel.Candidate)
	assert.Equal(t, "relai", sel.Candidate.IntegrationID, "le profil en pause ne reçoit rien, le suivant du pool prend")
	assert.False(t, sel.Permanent)
}

func TestVeridianSelectSendable_AllProfilesPaused_EntryWaitsNotFails(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := planPauseWorkspace("nord", "relai")
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"

	sel := env.worker.veridianSelectSendableIntegration(ws, entry, ws.GetIntegrationByID("nord"))
	assert.Nil(t, sel.Candidate)
	assert.False(t, sel.Permanent, "une pause n'est pas une exclusion : l'entrée attend, elle n'échoue pas")
	assert.Equal(t, veridianDailyCapRecheckInterval, sel.RetryDelay)
	assert.Equal(t, "nord", entry.IntegrationID, "l'entrée garde son intégration pour la reprise")
}

func TestVeridianSelectSendable_UnpausedProfileIsUsedAgain(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := planPauseWorkspace()
	veridianExpectHealthyReputation(env, "ws-1", "nord-propre.example")
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"
	sel := env.worker.veridianSelectSendableIntegration(ws, entry, ws.GetIntegrationByID("nord"))
	require.NotNil(t, sel.Candidate)
	assert.Equal(t, "nord", sel.Candidate.IntegrationID)
}

func TestVeridianBuildFailoverCandidates_PausedSequenceAnchorOpensFailover(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := planPauseWorkspace("nord")
	sentAt := time.Now().Add(-72 * time.Hour)
	automationID := "auto-1"
	env.mockMessageHistoryRepo.EXPECT().
		GetByContact(gomock.Any(), "ws-1", gomock.Any(), "lead@gmail.com", gomock.Any(), gomock.Any()).
		Return([]*domain.MessageHistory{{
			ID: "m0", AutomationID: &automationID, SentAt: &sentAt,
			VeridianProfileID: "nord", VeridianSenderEmail: "hello@nord-propre.example",
		}}, 1, nil).AnyTimes()
	// Le premier envoi date de 72 h mais le domaine a envoyé récemment : sans la
	// pause, l'ancre serait disponible et seule candidate.
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), "ws-1", "nord-propre.example", gomock.Any()).Return(5, nil).AnyTimes()

	entry := veridianTestEntry("e2", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.SourceType = domain.EmailQueueSourceAutomation
	entry.SourceID = automationID
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"

	candidates := env.worker.veridianBuildFailoverCandidates(ws, entry, ws.GetIntegrationByID("nord"))
	require.Len(t, candidates, 2)
	assert.Equal(t, "relai", candidates[0].IntegrationID, "ancre en pause : la relance bascule tout de suite")
	assert.Equal(t, "nord", candidates[1].IntegrationID, "l'ancre reste en dernier recours (sera sautée tant qu'elle est en pause)")
}

// Lot 4 (08/10/2026) : le profil transactionnel reserve n'est jamais un candidat commercial,
// ni comme profil assigne, ni comme ancre de sequence.
func TestVeridianBuildFailoverCandidates_NeverContainsTheReservedTransactionalProfile(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := transactionalTestWorkspace(true)

	entry := veridianTestEntry("c1", "lead@gmail.com", domain.EmailQueuePayload{FromAddress: "no-reply@tx.example"})
	entry.IntegrationID = "tx"
	candidates := env.worker.veridianBuildFailoverCandidates(ws, entry, &ws.Integrations[1])
	require.Len(t, candidates, 1)
	assert.Equal(t, "nord", candidates[0].IntegrationID)

	// Sequence dont le premier envoi est parti par le profil reserve : l'ancre ne l'impose pas.
	automationID := "auto-1"
	sentAt := time.Now().Add(-time.Hour)
	env.mockMessageHistoryRepo.EXPECT().
		GetByContact(gomock.Any(), "ws-1", gomock.Any(), "lead@gmail.com", gomock.Any(), gomock.Any()).
		Return([]*domain.MessageHistory{{ID: "old", AutomationID: &automationID, SentAt: &sentAt, VeridianProfileID: "tx", VeridianSenderEmail: "no-reply@tx.example"}}, 1, nil)
	followUp := veridianTestEntry("c2", "lead@gmail.com", domain.EmailQueuePayload{})
	followUp.SourceType = domain.EmailQueueSourceAutomation
	followUp.SourceID = automationID
	followUp.IntegrationID = "nord"
	candidates = env.worker.veridianBuildFailoverCandidates(ws, followUp, &ws.Integrations[0])
	for _, c := range candidates {
		assert.NotEqual(t, "tx", c.IntegrationID)
	}
	require.NotEmpty(t, candidates)
}

// 26/11 (parcours Mail en prod) : une réponse écrite depuis la boîte du profil transactionnel réservé partait d'un profil
// commercial. Un mail de boîte reste épinglé à son profil, réservé ou non.
func TestVeridianBuildFailoverCandidates_MailDeBoiteEpingleASonProfil(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := transactionalTestWorkspace(true)
	entry := veridianTestEntry("c1", "lead@gmail.com", domain.EmailQueuePayload{FromAddress: "no-reply@tx.example"})
	entry.SourceType = domain.EmailQueueSourceMail
	entry.IntegrationID = "tx"
	candidates := env.worker.veridianBuildFailoverCandidates(ws, entry, &ws.Integrations[1])
	require.Len(t, candidates, 1)
	assert.Equal(t, "tx", candidates[0].IntegrationID)
	assert.Equal(t, "no-reply@tx.example", candidates[0].FromAddress)
}

// --- Fiche 62 : évaluation complète d'un candidat, ancre de séquence, raison de report ---

func poolCandidate(t *testing.T, env *veridianThrottleTestEnv, ws *domain.Workspace, entry *domain.EmailQueueEntry, id string) veridianFailoverCandidate {
	t.Helper()
	for _, c := range env.worker.veridianBuildFailoverCandidates(ws, entry, ws.GetIntegrationByID("nord")) {
		if c.IntegrationID == id {
			return c
		}
	}
	t.Fatalf("candidat %s absent", id)
	return veridianFailoverCandidate{}
}

func gatesByName(ev veridianCandidateEvaluation) map[string]veridianGateVerdict {
	m := map[string]veridianGateVerdict{}
	for _, g := range ev.Gates {
		m[g.Gate] = g
	}
	return m
}

func TestVeridianEvaluateCandidate_OpenCandidateIsSelectedAndConsumesItsToken(t *testing.T) {
	env, ws, entry := paritySituation{}.setup(t)
	cand := poolCandidate(t, env, ws, entry, "nord")

	ev := env.worker.veridianEvaluateCandidate(ws, entry, cand)
	assert.Equal(t, "selected", ev.Outcome)
	assert.Nil(t, ev.Dominant)
	assert.Zero(t, ev.BlockedDelay)
	require.Len(t, ev.Gates, 8, "les huit portes sont toutes évaluées et tracées (VER-225 : relais ZEN ; 27/11 : étalement)")
	assert.Equal(t, "relay_blocklist", ev.Gates[6].Gate, "la porte du relais est tracée, même non branchée")
	for _, g := range ev.Gates {
		assert.False(t, g.Blocked(), g.Gate)
	}
	assert.Contains(t, env.worker.GetProviderClassStats(), "nord|google", "tout ouvert : le jeton de débit est consommé (le candidat va envoyer)")
}

func TestVeridianEvaluateCandidate_BlockedByCapPeeksTheRateLimiterAndPicksLongestDelayAsDominant(t *testing.T) {
	// nord : plafond de classe atteint (1 h) ET fenêtre fermée (jusqu'à 24 h) : la vraie
	// raison est la fenêtre, et le débit n'est ni débité ni amorcé.
	env, ws, entry := paritySituation{
		capped:       map[string]bool{"nord": true},
		windowClosed: map[string]bool{"nord": true},
	}.setup(t)
	cand := poolCandidate(t, env, ws, entry, "nord")

	ev := env.worker.veridianEvaluateCandidate(ws, entry, cand)
	assert.Equal(t, "blocked", ev.Outcome)
	g := gatesByName(ev)
	require.True(t, g[domain.VeridianGateDailyCap].Blocked())
	require.True(t, g[domain.VeridianGateWindow].Blocked())
	assert.False(t, g[domain.VeridianGateClassRate].Blocked(), "débit lu en peek : le seau est plein")
	assert.Empty(t, env.worker.GetProviderClassStats(), "aucun jeton gaspillé pour un envoi qui n'aura pas lieu")

	require.NotNil(t, ev.Dominant)
	assert.Equal(t, domain.VeridianGateWindow, ev.Dominant.Gate)
	assert.Equal(t, g[domain.VeridianGateWindow].Delay, ev.BlockedDelay)
	assert.Greater(t, ev.BlockedDelay, veridianDailyCapRecheckInterval, "le plus long des délais, pas le premier refus")

	// Valeur et limite du plafond de classe dans la trace : 1 envoi pour un plafond de 1.
	assert.Equal(t, 1, g[domain.VeridianGateDailyCap].Value)
	assert.Equal(t, 1, g[domain.VeridianGateDailyCap].Limit)
}

func TestVeridianEvaluateCandidate_ExcludedClassSkipsEveryOtherGate(t *testing.T) {
	env, ws, entry := paritySituation{}.setup(t)
	ws.Settings.VeridianExcludedProviderClasses = []string{"google"}
	cand := poolCandidate(t, env, ws, entry, "nord")

	ev := env.worker.veridianEvaluateCandidate(ws, entry, cand)
	assert.Equal(t, "excluded", ev.Outcome)
	assert.Equal(t, "google", ev.ExcludedClass)
	require.Len(t, ev.Gates, 8)
	g := gatesByName(ev)
	assert.True(t, g[domain.VeridianGateExcluded].Blocked())
	for _, name := range []string{domain.VeridianGateReputation, domain.VeridianGateClassRate, domain.VeridianGateDailyCap, domain.VeridianGateSenderCap, domain.VeridianGateWindow, domain.VeridianGateRelay} {
		assert.Equal(t, domain.VeridianVerdictSkipped, g[name].Verdict, name)
	}
	assert.Empty(t, env.worker.GetProviderClassStats())
}

func TestVeridianSelectSendable_EarliestReopeningCandidateGivesTheReasonProfileAndDelay(t *testing.T) {
	// nord : fenêtre fermée (long). relai : seulement plafond de classe (1 h).
	// Entre candidats bloqués, le plus tôt gagne : raison = capacité chez relai.
	env, ws, entry := paritySituation{
		windowClosed: map[string]bool{"nord": true},
		capped:       map[string]bool{"relai": true},
	}.setup(t)

	sel := env.worker.veridianSelectSendableIntegration(ws, entry, ws.GetIntegrationByID("nord"))
	require.Nil(t, sel.Candidate)
	assert.False(t, sel.Permanent)
	assert.Equal(t, domain.VeridianReasonCapacity, sel.Reason)
	assert.Equal(t, "provider_class", sel.ReasonDetail)
	assert.Equal(t, "relai", sel.ReasonProfile)
	assert.Equal(t, veridianDailyCapRecheckInterval, sel.RetryDelay)
	require.Len(t, sel.Evaluations, 2)
	assert.Equal(t, "blocked", sel.Evaluations[0].Outcome)
	assert.Equal(t, "blocked", sel.Evaluations[1].Outcome)
}

func TestVeridianSelectSendable_EveryReachableCandidateExcluded_IsPermanentWithClassAsReason(t *testing.T) {
	env, ws, entry := paritySituation{}.setup(t)
	ws.Settings.VeridianExcludedProviderClasses = []string{"google"}

	sel := env.worker.veridianSelectSendableIntegration(ws, entry, ws.GetIntegrationByID("nord"))
	assert.Nil(t, sel.Candidate)
	assert.True(t, sel.Permanent)
	assert.Equal(t, "google", sel.ExcludedClass)
	assert.Equal(t, domain.VeridianReasonExcludedClass, sel.Reason)
	assert.Equal(t, "google", sel.ReasonDetail)
}

func TestVeridianSelectSendable_RetryDelayIsAtLeastOneSecondAndTheSelectionRestoresTheEntry(t *testing.T) {
	env, ws, entry := paritySituation{windowClosed: map[string]bool{"nord": true, "relai": true}}.setup(t)
	entry.Payload.FromName = "Nom d'origine"

	sel := env.worker.veridianSelectSendableIntegration(ws, entry, ws.GetIntegrationByID("nord"))
	require.Nil(t, sel.Candidate)
	assert.GreaterOrEqual(t, sel.RetryDelay, time.Second)
	assert.Equal(t, "nord", entry.IntegrationID)
	assert.Equal(t, "hello@nord-propre.example", entry.Payload.FromAddress)
	assert.Equal(t, "Nom d'origine", entry.Payload.FromName)
	assert.Equal(t, "google", sel.Class, "la classe du destinataire est conservée pour la trace")
}

func TestVeridianBuildFailoverCandidatesWithAnchor_NoPoolNoAnchor(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := veridianTestWorkspace(nil, 6000) // pas de pool explicite
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{FromAddress: "x@y.example"})

	cands, anchor := env.worker.veridianBuildFailoverCandidatesWithAnchor(ws, entry, ws.GetIntegrationByID("int-1"))
	assert.Equal(t, veridianAnchorInfo{}, anchor)
	assert.Equal(t, cands, env.worker.veridianBuildFailoverCandidates(ws, entry, ws.GetIntegrationByID("int-1")), "le wrapper rend la même liste")
}

func anchorEnv(t *testing.T, sentAgo time.Duration, anchorStillSending bool) (*veridianThrottleTestEnv, *domain.Workspace, *domain.EmailQueueEntry) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	ws := veridianTestPoolWorkspace([]string{"nord", "relai"}, []domain.Integration{nord, relai}, nil)
	entry := veridianTestAutomationEntry("relance1", "automation-1", "lead@gmail.com", "hello@nord-propre.example")
	env.mockMessageHistoryRepo.EXPECT().
		GetByContact(gomock.Any(), "ws-1", gomock.Any(), "lead@gmail.com", gomock.Any(), 0).
		Return(veridianTestSequenceHistory("automation-1", "lead@gmail.com", "nord", "hello@nord-propre.example", time.Now().Add(-sentAgo)), 1, nil)
	n := 0
	if anchorStillSending {
		n = 1
	}
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), "ws-1", "nord-propre.example", gomock.Any()).Return(n, nil).AnyTimes()
	return env, ws, entry
}

func TestVeridianBuildFailoverCandidatesWithAnchor_AvailableAnchorIsOnlyCandidate(t *testing.T) {
	env, ws, entry := anchorEnv(t, 4*24*time.Hour, true)
	cands, anchor := env.worker.veridianBuildFailoverCandidatesWithAnchor(ws, entry, ws.GetIntegrationByID("nord"))
	assert.Equal(t, veridianAnchorInfo{Found: true, ID: "nord", Available: true, Only: true}, anchor)
	require.Len(t, cands, 1)
	assert.Equal(t, "nord", cands[0].IntegrationID)
}

func TestVeridianBuildFailoverCandidatesWithAnchor_UnavailableAnchorOpensTheFailover(t *testing.T) {
	env, ws, entry := anchorEnv(t, 10*24*time.Hour, false)
	cands, anchor := env.worker.veridianBuildFailoverCandidatesWithAnchor(ws, entry, ws.GetIntegrationByID("nord"))
	assert.Equal(t, veridianAnchorInfo{Found: true, ID: "nord", Available: false, Only: false}, anchor, "Only est faux : le failover est ouvert")
	require.Len(t, cands, 2)
	assert.Equal(t, "relai", cands[0].IntegrationID)
	assert.Equal(t, "nord", cands[1].IntegrationID, "l'ancre reste essayée en dernier recours")
}

// Une relance liée à son ancre dont le débit de classe est épuisé : la raison est « attend
// son expéditeur d'origine », avec le vrai blocage en détail ; mais si c'est la fenêtre
// (qui vaut pour tous), la raison reste window_closed.
func TestVeridianSelectSendable_AnchoredFollowUp_WindowClosedStaysWindowClosed(t *testing.T) {
	env, ws, entry := anchorEnv(t, 4*24*time.Hour, true)
	ws.GetIntegrationByID("nord").EmailProvider.VeridianSendingWindow = closedWindow()
	env.mockMessageHistoryRepo.EXPECT().CountComplainedSinceForSenderDomain(gomock.Any(), "ws-1", "nord-propre.example", gomock.Any()).Return(0, nil).AnyTimes()
	env.mockMessageHistoryRepo.EXPECT().ReputationCountsByClassSinceForSenderDomain(gomock.Any(), "ws-1", "nord-propre.example", gomock.Any()).
		Return(map[string]domain.VeridianReputationCounts{}, nil).AnyTimes()

	sel := env.worker.veridianSelectSendableIntegration(ws, entry, ws.GetIntegrationByID("nord"))
	require.Nil(t, sel.Candidate)
	assert.True(t, sel.Anchor.Only)
	assert.Equal(t, domain.VeridianReasonWindowClosed, sel.Reason, "la fenêtre vaut pour tous les profils : pas « attend l'ancre »")
	assert.Equal(t, "nord", sel.ReasonProfile)
}

// Garde-fou : un week-end (fenêtre d'envoi fermée du vendredi 19h au lundi 8h, soit ~61h)
// ne doit JAMAIS faire croire que l'expéditeur de J0 est indisponible. Le 12/10, 151
// relances sur 332 sont parties d'une autre adresse que J0 parce que la limite était de 48h.
func TestVeridianSequenceAnchorUnavailableAfter_SurvivesAWeekendAndLongHolidays(t *testing.T) {
	weekend := 61 * time.Hour
	assert.Greater(t, veridianSequenceAnchorUnavailableAfter, weekend)
	assert.GreaterOrEqual(t, veridianSequenceAnchorUnavailableAfter, 7*24*time.Hour)

	// Et la fenêtre réellement interrogée est bien celle-là : un expéditeur qui a envoyé le
	// vendredi soir est encore disponible le lundi matin, la relance ne change pas d'adresse.
	env := newVeridianThrottleTestEnv(t)
	var since time.Time
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForSenderDomain(gomock.Any(), "ws-1", "nord-propre.example", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, s time.Time) (int, error) {
			since = s
			return 1, nil
		})
	assert.True(t, env.worker.veridianAnchorAvailable("ws-1", "nord-propre.example", time.Now()))
	assert.WithinDuration(t, time.Now().Add(-7*24*time.Hour), since, time.Minute)
}

// Espace sans profil commercial : le profil reserve n'est candidat que pour un mail de masse qui passe les portes commerciales.
func TestVeridianBuildFailoverCandidates_ReservedOnlyForBulkWithoutCommercialProfile(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	tx := veridianTestPoolIntegration("tx", "no-reply@tx.example")
	ws := &domain.Workspace{ID: "ws-1", Integrations: []domain.Integration{tx}, Settings: domain.WorkspaceSettings{TransactionalEmailProviderID: "tx"}}
	entry := veridianTestEntry("c1", "lead@example.com", domain.EmailQueuePayload{FromAddress: "no-reply@tx.example"})
	entry.IntegrationID = "tx"
	assert.Empty(t, env.worker.veridianBuildFailoverCandidates(ws, entry, &ws.Integrations[0]))
	entry.Payload.VeridianViaReserved = true
	cands := env.worker.veridianBuildFailoverCandidates(ws, entry, &ws.Integrations[0])
	require.Len(t, cands, 1)
	assert.Equal(t, "tx", cands[0].IntegrationID)

	// Avec un profil commercial, jamais, meme marque.
	nord := veridianTestPoolIntegration("nord", "hello@nord.example")
	ws.Integrations = append(ws.Integrations, nord)
	ws.Settings.VeridianMarketingEmailProviderIDs = []string{"nord"}
	for _, c := range env.worker.veridianBuildFailoverCandidates(ws, entry, &ws.Integrations[0]) {
		assert.NotEqual(t, "tx", c.IntegrationID)
	}
}

// 27/11/2026 (Robert) : un mail écrit à la main depuis la boîte part tout de suite. La même entrée, en campagne, attend
// la fenêtre fermée ; en mail manuel, elle est retenue sur-le-champ, toutes ses portes de prospection sautées.
func TestVeridianSelectSendable_ManualMailIgnoresProspectingGates(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	tomorrow := int((time.Now().UTC().Weekday() + 1) % 7)
	nord.EmailProvider.VeridianSendingWindow = &domain.VeridianSendingWindow{Days: []int{tomorrow}, StartHour: 0, EndHour: 24, Timezone: "UTC"}
	ws := veridianTestPoolWorkspace([]string{"nord"}, []domain.Integration{nord}, nil)
	veridianExpectHealthyReputation(env, "ws-1", "nord-propre.example")

	entry := func(source domain.EmailQueueSourceType) *domain.EmailQueueEntry {
		e := veridianTestEntry("e-"+string(source), "client@ovh.fr", domain.EmailQueuePayload{})
		e.SourceType = source
		e.IntegrationID = "nord"
		e.Payload.FromAddress = "hello@nord-propre.example"
		return e
	}

	campaign := env.worker.veridianSelectSendableIntegration(ws, entry(domain.EmailQueueSourceBroadcast), ws.GetIntegrationByID("nord"))
	require.Nil(t, campaign.Candidate, "contrôle : la fenêtre est bien fermée pour la prospection")
	assert.Equal(t, domain.VeridianReasonWindowClosed, campaign.Reason)

	manual := env.worker.veridianSelectSendableIntegration(ws, entry(domain.EmailQueueSourceMail), ws.GetIntegrationByID("nord"))
	require.NotNil(t, manual.Candidate, "un mail écrit à la main part, fenêtre fermée ou non")
	assert.Equal(t, "nord", manual.Candidate.IntegrationID)
	require.Len(t, manual.Evaluations, 1)
	for _, g := range manual.Evaluations[0].Gates {
		assert.Equal(t, domain.VeridianVerdictSkipped, g.Verdict, g.Gate)
	}

	// La pause du profil, elle, tient toujours.
	nord.EmailProvider.VeridianPaused = true
	paused := veridianTestPoolWorkspace([]string{"nord"}, []domain.Integration{nord}, nil)
	assert.Nil(t, env.worker.veridianSelectSendableIntegration(paused, entry(domain.EmailQueueSourceMail), paused.GetIntegrationByID("nord")).Candidate)
}

// N10 (27/11/2026, ASD) : une exclusion de classe posée sur un profil APRÈS l'entrée d'un contact dans une séquence
// doit refuser aussi les relances de cette séquence. Signalement : « 18 relances parties vers free.fr du 11 au 14/11
// malgré l'exclusion ». Mesure en prod : les 19 lignes étaient des refus (failed_at, sent_at nul, status_info
// « excluded_provider_class:free »), rien n'était parti. Ce test garde la règle : relance d'une séquence ouverte
// (J0 parti 72 h avant par le profil ancre, entrée sans aucune liste d'exclusion figée dans sa charge), profil et
// pool excluant free, destinataire @free.fr : aucun SMTP, échec permanent tracé avec la classe, entrée supprimée.
func TestEmailQueueWorker_ProcessEntry_RelanceDeSequenceOuverte_ExclusionPoseeApres_Refusee(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	nord.EmailProvider.VeridianExcludedProviderClasses = []string{"bouygues", "zoho", "free"}
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	relai.EmailProvider.VeridianExcludedProviderClasses = []string{"bouygues", "zoho", "free"}
	workspace := veridianTestPoolWorkspace([]string{"nord", "relai"}, []domain.Integration{nord, relai}, nil)

	automationID := "prospection5mails"
	contact := "eleveur@free.fr"
	j0SentAt := time.Now().Add(-72 * time.Hour)
	env.mockMessageHistoryRepo.EXPECT().
		GetByContact(gomock.Any(), "ws-1", gomock.Any(), contact, gomock.Any(), gomock.Any()).
		Return([]*domain.MessageHistory{{
			ID: "j0", AutomationID: &automationID, SentAt: &j0SentAt,
			VeridianProfileID: "nord", VeridianSenderEmail: "hello@nord-propre.example",
		}}, 1, nil).AnyTimes()
	veridianAllowAutomationSend(t, env, automationID, contact)
	veridianExpectHealthyReputation(env, "ws-1", "nord-propre.example")
	veridianExpectHealthyReputation(env, "ws-1", "relai-agence.example")

	entry := veridianTestEntry("j1", contact, domain.EmailQueuePayload{})
	entry.SourceType = domain.EmailQueueSourceAutomation
	entry.SourceID = automationID
	entry.IntegrationID = "nord"
	entry.CreatedAt = time.Now().Add(-96 * time.Hour) // en file avant la pose de l'exclusion
	entry.Payload.FromAddress = "hello@nord-propre.example"
	require.Empty(t, entry.Payload.VeridianExcludedProviderClasses, "aucune liste figée : c'est la config vivante du profil qui doit décider")

	var trace *domain.MessageHistory
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "j1").Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, m *domain.MessageHistory) error { trace = m; return nil })
	env.mockQueueRepo.EXPECT().Delete(gomock.Any(), "ws-1", "j1").Return(nil)
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Times(0)

	env.worker.processEntry(workspace, entry)

	require.NotNil(t, trace, "le refus doit laisser une trace dans l'historique")
	assert.Nil(t, trace.SentAt, "la relance ne doit pas être marquée envoyée")
	require.NotNil(t, trace.FailedAt)
	require.NotNil(t, trace.StatusInfo)
	assert.Contains(t, *trace.StatusInfo, "excluded_provider_class:free")
}

// 27/11 : la sélection porte l'annulation du créneau d'étalement du candidat retenu. Rendu (l'entrée n'est pas partie),
// le même profil reprend la main pour l'entrée suivante au lieu de passer à relai ou d'attendre 4 min.
func TestVeridianSelectSendable_PacingSlotGivenBackWhenEntryDoesNotLeave(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	nord.EmailProvider.VeridianSendingWindow = pacingWindowAllDay()
	relai.EmailProvider.VeridianSendingWindow = pacingWindowAllDay()
	ws := veridianTestPoolWorkspace([]string{"nord", "relai"}, []domain.Integration{nord, relai}, nil)
	veridianExpectHealthyReputation(env, "ws-1", "nord-propre.example")
	veridianExpectHealthyReputation(env, "ws-1", "relai-agence.example")
	SetVeridianPacingPlanner(&fakePacingPlanner{plan: map[string]VeridianPaceInput{
		"nord": {Remaining: 10, Known: true, MinutesLeft: 110}, "relai": {Remaining: 10, Known: true, MinutesLeft: 110},
	}})
	t.Cleanup(func() { SetVeridianPacingPlanner(nil) })
	pick := func(id string) veridianSelectionResult {
		e := pacingCommercialEntry()
		e.ID, e.IntegrationID, e.Payload.FromAddress = id, "nord", "hello@nord-propre.example"
		return env.worker.veridianSelectSendableIntegration(ws, e, ws.GetIntegrationByID("nord"))
	}

	first := pick("e1")
	require.NotNil(t, first.Candidate)
	require.Equal(t, "nord", first.Candidate.IntegrationID)
	require.NotNil(t, first.pacingUndo, "le créneau réservé est rendu possible")
	first.veridianReleasePacing() // e1 tombe sur quota_denied : rien n'est parti

	second := pick("e2")
	require.NotNil(t, second.Candidate)
	assert.Equal(t, "nord", second.Candidate.IntegrationID, "créneau rendu : nord envoie e2 tout de suite")
}

// Incident 02/12/2026 : une entrée mise en file quand le profil était commercial ne doit pas repartir
// par lui une fois hors service (ni par une épingle d'automatisme qui le désigne).
func TestVeridianBuildFailoverCandidates_NeverSendsFromAnUnassignedProfile(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := transactionalTestWorkspace(false) // pool [nord], tx non réservé : "tx" est hors service
	entry := veridianTestEntry("c1", "lead@gmail.com", domain.EmailQueuePayload{FromAddress: "no-reply@tx.example"})
	entry.IntegrationID = "tx"
	for _, c := range env.worker.veridianBuildFailoverCandidates(ws, entry, ws.GetIntegrationByID("tx")) {
		assert.NotEqual(t, "tx", c.IntegrationID, "un profil hors service ne reçoit aucun envoi commercial")
	}
	cands := env.worker.veridianBuildFailoverCandidates(ws, entry, ws.GetIntegrationByID("tx"))
	require.NotEmpty(t, cands, "le pool reste joignable")
	assert.Equal(t, "nord", cands[0].IntegrationID)
}

// Incident 04/12 (ASD) : le relais de prospection-asd est resté injoignable une
// vingtaine de minutes (connection refused, fusible ouvert). Pendant ce temps le
// seul membre « joignable » du pool était prospection-asd-2, qui exclut ionos,
// yahoo_aol et security_gateway : « tous les membres joignables excluent la
// classe » a fait échouer 432 premiers mails DÉFINITIVEMENT, alors que le profil
// principal, qui accepte ces classes, était seulement en panne passagère.
// Un membre en panne ou en pause n'est pas une exclusion : l'entrée doit attendre.

func veridianOutageWorkspace(nordPaused bool) *domain.Workspace {
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	nord.EmailProvider.VeridianPaused = nordPaused
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	relai.EmailProvider.VeridianExcludedProviderClasses = []string{"google"}
	return veridianTestPoolWorkspace([]string{"nord", "relai"}, []domain.Integration{nord, relai}, nil)
}

func TestVeridianSelectSendable_CircuitOpenOnAcceptingMember_ExclusionOfOtherIsNotPermanent(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := veridianOutageWorkspace(false)
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"

	providerErr := &emailerror.ClassifiedError{Type: emailerror.ErrorTypeProvider}
	for i := 0; i < env.worker.circuitBreaker.GetConfig().Threshold; i++ {
		env.worker.circuitBreaker.RecordFailure("nord", providerErr)
	}

	sel := env.worker.veridianSelectSendableIntegration(ws, entry, ws.GetIntegrationByID("nord"))
	assert.Nil(t, sel.Candidate)
	assert.False(t, sel.Permanent, "le profil qui accepte la classe est en panne passagère : l'entrée attend, elle n'échoue pas")
	assert.Equal(t, domain.VeridianReasonCircuitOpen, sel.Reason)
}

func TestVeridianSelectSendable_PausedAcceptingMember_ExclusionOfOtherIsNotPermanent(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := veridianOutageWorkspace(true)
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"

	sel := env.worker.veridianSelectSendableIntegration(ws, entry, ws.GetIntegrationByID("nord"))
	require.Nil(t, sel.Candidate)
	assert.False(t, sel.Permanent, "le profil qui accepte la classe est en pause : l'entrée attend, elle n'échoue pas")
}

func TestVeridianSelectSendable_CircuitOpenOnExcludingMember_StillPermanent(t *testing.T) {
	// Contrôle : un membre en panne qui EXCLUT lui aussi la classe ne sauve rien,
	// l'échec définitif reste la bonne issue (aucun membre n'acceptera jamais ce mail).
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	nord.EmailProvider.VeridianExcludedProviderClasses = []string{"google"}
	relai := veridianTestPoolIntegration("relai", "hello@relai-agence.example")
	relai.EmailProvider.VeridianExcludedProviderClasses = []string{"google"}
	ws := veridianTestPoolWorkspace([]string{"nord", "relai"}, []domain.Integration{nord, relai}, nil)
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"

	providerErr := &emailerror.ClassifiedError{Type: emailerror.ErrorTypeProvider}
	for i := 0; i < env.worker.circuitBreaker.GetConfig().Threshold; i++ {
		env.worker.circuitBreaker.RecordFailure("nord", providerErr)
	}

	sel := env.worker.veridianSelectSendableIntegration(ws, entry, ws.GetIntegrationByID("nord"))
	assert.True(t, sel.Permanent)
}

// Échelle de réveils (25/12/2026) : une sélection retenue par le débit de classe dit quelle attente la retient ; une
// sélection retenue par autre chose (plafond du jour) n'en dit aucune.
func TestVeridianSelectSendable_RateWaitNamesItsLadder(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := veridianTestWorkspace(map[string]float64{"google": 2}, 6000)
	first := veridianTestEntry("e0", "z@gmail.com", domain.EmailQueuePayload{})
	integ := ws.Integrations[0]
	sel := env.worker.veridianSelectSendableIntegration(ws, first, &integ)
	require.NotNil(t, sel.Candidate, "premier jeton")
	if sel.pacingUndo != nil {
		sel.pacingUndo()
	}
	env.worker.veridianProviderClassGateVerdict(ws, nil, first, true) // le jeton est pris
	sel = env.worker.veridianSelectSendableIntegration(ws, veridianTestEntry("e1", "a@gmail.com", domain.EmailQueuePayload{}), &integ)
	require.Nil(t, sel.Candidate)
	assert.Equal(t, domain.VeridianReasonClassRate, sel.Reason)
	assert.Equal(t, integ.ID+"|class_rate|class=google", sel.WaitKey)
	assert.Equal(t, 30*time.Second, sel.WaitStep)
}

// Un premier contact n'a pas encore d'expéditeur : il prend la boîte suivante de la rotation, comme pour un disjoncteur ouvert.
func TestMailboxAuthRefused_LePremierContactPrendLaBoiteSuivante(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := planPauseWorkspace()
	veridianExpectHealthyReputation(env, "ws-1", "relai-agence.example")
	env.worker.veridianAuthHolds().hold(veridianAuthHoldKey("ws-1", "nord"), time.Time{}, time.Now())
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{FromAddress: "hello@nord-propre.example"})
	entry.IntegrationID = "nord"

	sel := env.worker.veridianSelectSendableIntegration(ws, entry, ws.GetIntegrationByID("nord"))
	require.NotNil(t, sel.Candidate)
	assert.Equal(t, "relai", sel.Candidate.IntegrationID)

	env.worker.veridianAuthHolds().hold(veridianAuthHoldKey("ws-1", "relai"), time.Time{}, time.Now().Add(-30*time.Minute))
	sel = env.worker.veridianSelectSendableIntegration(ws, entry, ws.GetIntegrationByID("nord"))
	assert.Nil(t, sel.Candidate)
	assert.False(t, sel.Permanent, "toutes les boîtes refusées : l'entrée attend, elle n'échoue pas")
	assert.Equal(t, domain.VeridianReasonMailboxAuthRefused, sel.Reason)
	assert.Equal(t, "relai", sel.ReasonProfile, "la première boîte qui se libère")
	assert.InDelta(t, 30, sel.RetryDelay.Minutes(), 1)
}

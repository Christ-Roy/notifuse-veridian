package queue

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// queueTestNXDOMAINResolver est un MXResolver de test : aucun MX pour aucun
// domaine (= tout domaine custom inconnu tombe en corporate_selfhost). Évite
// tout lookup DNS réel dans les tests du worker (déterminisme + vitesse).
type queueTestNXDOMAINResolver struct{}

func (queueTestNXDOMAINResolver) LookupMXHosts(_ context.Context, _ string) ([]string, error) {
	return nil, fmt.Errorf("no MX (test resolver)")
}

type veridianThrottleTestEnv struct {
	worker                 *EmailQueueWorker
	mockQueueRepo          *mocks.MockEmailQueueRepository
	mockEmailService       *mocks.MockEmailServiceInterface
	mockMessageHistoryRepo *mocks.MockMessageHistoryRepository
}

func newVeridianThrottleTestEnv(t *testing.T) *veridianThrottleTestEnv {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	mockQueueRepo := mocks.NewMockEmailQueueRepository(ctrl)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	mockEmailService := mocks.NewMockEmailServiceInterface(ctrl)
	mockMessageHistoryRepo := mocks.NewMockMessageHistoryRepository(ctrl)
	mockLogger := pkgmocks.NewMockLogger(ctrl)

	mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
	mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Warn(gomock.Any()).AnyTimes()
	mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()

	worker := NewEmailQueueWorker(
		mockQueueRepo,
		mockWorkspaceRepo,
		mockEmailService,
		mockMessageHistoryRepo,
		DefaultWorkerConfig(),
		mockLogger,
	)
	worker.ctx = context.Background()
	// Injecte un classifier MX déterministe (zéro DNS réel) : tout domaine
	// custom inconnu → corporate_selfhost. Les domaines grand public connus par
	// suffixe (gmail.com…) restent classés sans lookup. Garantit des tests
	// rapides et reproductibles indépendamment du réseau de la machine de CI.
	worker.SetVeridianMXClassifier(domain.NewVeridianMXClassifier(&queueTestNXDOMAINResolver{}))

	return &veridianThrottleTestEnv{
		worker:                 worker,
		mockQueueRepo:          mockQueueRepo,
		mockEmailService:       mockEmailService,
		mockMessageHistoryRepo: mockMessageHistoryRepo,
	}
}

func veridianTestWorkspace(classRates map[string]float64, emitterRatePerMinute int) *domain.Workspace {
	return &domain.Workspace{
		ID: "ws-1",
		Settings: domain.WorkspaceSettings{
			VeridianProviderClassRates: classRates,
		},
		Integrations: []domain.Integration{
			{
				ID: "int-1",
				EmailProvider: domain.EmailProvider{
					Kind:               domain.EmailProviderKindSMTP,
					RateLimitPerMinute: emitterRatePerMinute,
				},
			},
		},
	}
}

func veridianTestEntry(id, email string, payload domain.EmailQueuePayload) *domain.EmailQueueEntry {
	if payload.RateLimitPerMinute == 0 {
		payload.RateLimitPerMinute = 6000
	}
	return &domain.EmailQueueEntry{
		ID:            id,
		Status:        domain.EmailQueueStatusPending,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      "broadcast-1",
		IntegrationID: "int-1",
		ContactEmail:  email,
		MessageID:     "msg-" + id,
		Payload:       payload,
		MaxAttempts:   3,
	}
}

func TestVeridianProviderClassGate_NoConfigIsNoop(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	workspace := veridianTestWorkspace(nil, 6000)
	entry := veridianTestEntry("e1", "a@gmail.com", domain.EmailQueuePayload{})

	// Aucune config (ni payload ni workspace) : jamais throttlé, même appelé
	// en rafale — non-régression stricte du comportement upstream.
	for i := 0; i < 10; i++ {
		delay, throttled := env.worker.veridianProviderClassGate(workspace, nil, entry)
		assert.False(t, throttled)
		assert.Zero(t, delay)
	}
}

func TestVeridianProviderClassGate_WorkspaceDefaultsApply(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	workspace := veridianTestWorkspace(map[string]float64{"google": 1}, 6000)
	entry := veridianTestEntry("e1", "a@gmail.com", domain.EmailQueuePayload{})

	// 1er passage : token consommé, pas de throttle
	delay, throttled := env.worker.veridianProviderClassGate(workspace, nil, entry)
	assert.False(t, throttled)
	assert.Zero(t, delay)

	// 2e passage immédiat : throttlé, délai ≈ 60s (1/min), borné [1s, 5min]
	delay, throttled = env.worker.veridianProviderClassGate(workspace, nil, entry)
	assert.True(t, throttled)
	assert.GreaterOrEqual(t, delay, time.Second)
	assert.LessOrEqual(t, delay, veridianMaxProviderClassRetryDelay)
}

func TestVeridianProviderClassGate_PayloadRatesTakePrecedence(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	// Workspace ne throttle PAS google ; le payload (broadcast) si.
	workspace := veridianTestWorkspace(map[string]float64{"microsoft": 1}, 6000)
	entry := veridianTestEntry("e1", "a@gmail.com", domain.EmailQueuePayload{
		VeridianProviderClassRates: map[string]float64{"google": 1},
	})

	_, throttled := env.worker.veridianProviderClassGate(workspace, nil, entry)
	require.False(t, throttled)
	_, throttled = env.worker.veridianProviderClassGate(workspace, nil, entry)
	assert.True(t, throttled, "les débits du broadcast (payload) doivent primer sur le workspace")
}

func TestVeridianProviderClassGate_ContactTagOverridesClassification(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	workspace := veridianTestWorkspace(map[string]float64{"google": 1}, 6000)

	// Email corporate mais taggué google en amont (ex. MX Google Workspace
	// résolu par Prospection) : c'est le bucket google qui s'applique.
	entry := veridianTestEntry("e1", "contact@boitepro.fr", domain.EmailQueuePayload{
		VeridianProviderClass: "google",
	})

	_, throttled := env.worker.veridianProviderClassGate(workspace, nil, entry)
	require.False(t, throttled)
	_, throttled = env.worker.veridianProviderClassGate(workspace, nil, entry)
	assert.True(t, throttled, "le tag contact doit primer sur la classification par suffixe")
}

func TestVeridianProviderClassGate_UnconfiguredClassNotThrottled(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	// Seul google est contraint : le corporate file sans limite de classe.
	workspace := veridianTestWorkspace(map[string]float64{"google": 1}, 6000)
	entry := veridianTestEntry("e1", "contact@boitepro.fr", domain.EmailQueuePayload{})

	for i := 0; i < 10; i++ {
		_, throttled := env.worker.veridianProviderClassGate(workspace, nil, entry)
		assert.False(t, throttled)
	}
}

func TestVeridianProviderClassGate_DelayCappedForSlowRates(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	// 0.005/min ≈ 7/jour (warm-up) : délai théorique 200min, borné à 5min
	// pour re-checker la config régulièrement.
	workspace := veridianTestWorkspace(map[string]float64{"google": 0.005}, 6000)
	entry := veridianTestEntry("e1", "a@gmail.com", domain.EmailQueuePayload{})

	_, throttled := env.worker.veridianProviderClassGate(workspace, nil, entry)
	require.False(t, throttled)
	delay, throttled := env.worker.veridianProviderClassGate(workspace, nil, entry)
	require.True(t, throttled)
	assert.Equal(t, veridianMaxProviderClassRetryDelay, delay)
}

func TestProcessEntry_ProviderClassThrottleSkipsWithoutAttempt(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	workspace := veridianTestWorkspace(map[string]float64{"google": 1}, 6000)

	entry1 := veridianTestEntry("e1", "a@gmail.com", domain.EmailQueuePayload{})
	entry2 := veridianTestEntry("e2", "b@gmail.com", domain.EmailQueuePayload{})

	// entry1 consomme le token google : envoi complet
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "e1").Return(nil)
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e1").Return(nil)

	// entry2 : bucket google vide → re-planifiée SANS MarkAsProcessing
	// (donc sans incrément d'attempts) et SANS envoi
	env.mockQueueRepo.EXPECT().
		SetNextRetry(gomock.Any(), "ws-1", "e2", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, nextRetry time.Time) error {
			// Le délai nominal est 60s (1/min) MAIS le JITTER par défaut (±30 %,
			// veridianDefaultJitterPct) le disperse dans [42s, 78s] pour casser le
			// rythme métronomique (tell de machine cold, cf. veridian_jitter.go).
			// On vérifie donc l'INTERVALLE jitté, pas une valeur exacte.
			delay := time.Until(nextRetry)
			assert.GreaterOrEqual(t, delay, 41*time.Second, "délai sous la borne basse jittée (~42s)")
			assert.LessOrEqual(t, delay, 79*time.Second, "délai au-dessus de la borne haute jittée (~78s)")
			return nil
		})

	env.worker.processEntry(workspace, entry1)
	env.worker.processEntry(workspace, entry2)

	// gomock (ctrl.Finish) garantit qu'aucun appel non déclaré n'a eu lieu :
	// pas de MarkAsProcessing ni SendEmail pour e2.
}

func TestProcessEntry_MixedBatchClassesDoNotBlockEachOther(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	// google bridé à 1/min ; émetteur à 600/min (~100ms entre envois) pour
	// prouver que les DEUX étages composent.
	workspace := veridianTestWorkspace(map[string]float64{"google": 1}, 600)

	gmail1 := veridianTestEntry("g1", "a@gmail.com", domain.EmailQueuePayload{})
	gmail2 := veridianTestEntry("g2", "b@gmail.com", domain.EmailQueuePayload{})
	corp1 := veridianTestEntry("c1", "x@boitepro.fr", domain.EmailQueuePayload{})
	corp2 := veridianTestEntry("c2", "y@acme-corp.com", domain.EmailQueuePayload{})

	var sent []string
	for _, id := range []string{"g1", "c1", "c2"} {
		id := id
		env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", id).Return(nil)
		env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", id).
			DoAndReturn(func(_ context.Context, _ string, entryID string) error {
				sent = append(sent, entryID)
				return nil
			})
	}
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil).Times(3)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil).Times(3)

	// gmail2 est le seul re-planifié : sa classe est saturée, pas les autres
	env.mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), "ws-1", "g2", gomock.Any()).Return(nil)

	start := time.Now()
	env.worker.processEntry(workspace, gmail1)
	env.worker.processEntry(workspace, gmail2) // skip immédiat, ne bloque pas
	env.worker.processEntry(workspace, corp1)
	env.worker.processEntry(workspace, corp2)
	elapsed := time.Since(start)

	assert.ElementsMatch(t, []string{"g1", "c1", "c2"}, sent)

	// Composition : le limiter émetteur (600/min, burst 1) impose ~100ms
	// entre chacun des 3 envois réels → ≥ ~180ms au total. Si le gate classe
	// court-circuitait l'étage émetteur, tout partirait en < 10ms.
	assert.GreaterOrEqual(t, elapsed, 180*time.Millisecond,
		"le throttle émetteur doit rester appliqué par-dessus le throttle classe")
}

// Anti busy-loop (vigilance lead, CONTRATS-TUNNEL.md §1) : une queue saturée
// d'une SEULE classe throttlée (50 gmail à 1/min) ne doit ni bloquer le
// worker (pas de Wait de 49 minutes), ni le faire tourner à vide : chaque
// entrée sans token est re-planifiée dans le FUTUR (≥ ~1s) via SetNextRetry,
// donc exclue des FetchPending suivants (WHERE next_retry_at <= NOW())
// jusqu'à l'arrivée du prochain token. Un seul envoi réel consomme le token.
// Le worker traite jusqu'à WorkerCount WORKSPACES en parallèle
// (processAllWorkspaces), tous partageant le MÊME providerClassLimiter. Le gate
// veridianProviderClassGate est donc appelé concurremment. On prouve l'absence
// de data race sur ce chemin (gate → limiter.Allow → SetLimit), sur des
// workspaces et classes variés. À lancer avec -race.
func TestVeridianProviderClassGate_ConcurrentWorkspacesNoRace(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)

	const goroutines = 16
	const iterations = 300
	emails := []string{"a@gmail.com", "b@outlook.fr", "c@yahoo.fr", "d@orange.fr", "e@acme.fr"}

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(g int) {
			defer wg.Done()
			// Workspaces distincts mais throttle config sur les mêmes classes :
			// le providerClassLimiter partagé voit des clés integrationID|classe
			// qui se chevauchent quand g pointe la même intégration.
			ws := &domain.Workspace{
				ID: fmt.Sprintf("ws-%d", g%4),
				Settings: domain.WorkspaceSettings{
					VeridianProviderClassRates: map[string]float64{
						"google": 1, "microsoft": 2, "yahoo_aol": 5,
					},
				},
				Integrations: []domain.Integration{{
					ID:            fmt.Sprintf("int-%d", g%4),
					EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 6000},
				}},
			}
			for i := 0; i < iterations; i++ {
				entry := veridianTestEntry(
					fmt.Sprintf("e-%d-%d", g, i), emails[i%len(emails)], domain.EmailQueuePayload{})
				entry.IntegrationID = ws.Integrations[0].ID
				// On ne fait que solliciter le gate (lecture + Allow) : pas de
				// repo touché, c'est le chemin concurrent partagé qu'on stresse.
				env.worker.veridianProviderClassGate(ws, nil, entry)
			}
		}(g)
	}
	wg.Wait()

	// Critère : pas de race/panic. Les stats restent lisibles après la tempête.
	_ = env.worker.GetProviderClassStats()
}

func TestProcessEntry_SaturatedClassNoBusyLoop(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	workspace := veridianTestWorkspace(map[string]float64{"google": 1}, 6000)

	const total = 50
	entries := make([]*domain.EmailQueueEntry, 0, total)
	for i := 0; i < total; i++ {
		entries = append(entries, veridianTestEntry(
			fmt.Sprintf("g%02d", i), "user@gmail.com", domain.EmailQueuePayload{}))
	}

	// Exactement 1 envoi complet (le token du bucket google)
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", entries[0].ID).Return(nil)
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil).Times(1)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", entries[0].ID).Return(nil)

	// Les 49 autres : re-planifiées strictement dans le futur (≥ ~1s), jamais
	// envoyées, jamais MarkAsProcessing (pas d'attempt brûlé)
	start := time.Now()
	env.mockQueueRepo.EXPECT().
		SetNextRetry(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ string, nextRetry time.Time) error {
			assert.True(t, nextRetry.After(start.Add(900*time.Millisecond)),
				"re-schedule trop proche = risque de busy-loop au prochain poll")
			return nil
		}).Times(total - 1)

	for _, e := range entries {
		env.worker.processEntry(workspace, e)
	}
	elapsed := time.Since(start)

	// Tout le batch saturé est traité quasi instantanément (skip non bloquant) :
	// un design à Wait bloquant aurait pris ~49 minutes ici.
	assert.Less(t, elapsed, 5*time.Second,
		"une classe saturée ne doit pas bloquer le worker pool")
}

// TestSetVeridianMXClassifier_AndRecipientResolution couvre l'injection du
// classifier MX (DI test) ET la précédence de veridianClassifyRecipient :
// tag amont (payload) prime > classification MX (suffixe sans lookup, inconnu
// via MX caché) > fallback. Garantit que les deux gates classent via le MX réel.
func TestSetVeridianMXClassifier_AndRecipientResolution(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)

	// Resolver MX déterministe : un domaine custom hébergé M365, un OVH.
	fake := domain.NewVeridianMXClassifier(&fakeQueueMXResolver{byDomain: map[string][]string{
		"cabinet-dupont.fr": {"veridian.mail.protection.outlook.com"},
		"agence-immo.fr":    {"mx1.mail.ovh.net"},
	}})
	env.worker.SetVeridianMXClassifier(fake)

	t.Run("tag amont prime (zéro lookup)", func(t *testing.T) {
		entry := veridianTestEntry("e", "x@cabinet-dupont.fr", domain.EmailQueuePayload{
			VeridianProviderClass: domain.ProviderClassGoogle, // tag explicite
		})
		assert.Equal(t, domain.ProviderClassGoogle, env.worker.veridianClassifyRecipient(entry))
	})

	t.Run("suffixe connu classé sans lookup", func(t *testing.T) {
		entry := veridianTestEntry("e", "x@gmail.com", domain.EmailQueuePayload{})
		assert.Equal(t, domain.ProviderClassGoogle, env.worker.veridianClassifyRecipient(entry))
	})

	t.Run("domaine custom résolu par MX réel", func(t *testing.T) {
		ms := veridianTestEntry("e", "contact@cabinet-dupont.fr", domain.EmailQueuePayload{})
		assert.Equal(t, domain.ProviderClassMicrosoft, env.worker.veridianClassifyRecipient(ms))
		ovh := veridianTestEntry("e", "info@agence-immo.fr", domain.EmailQueuePayload{})
		assert.Equal(t, domain.ProviderClassOVH, env.worker.veridianClassifyRecipient(ovh))
	})

	t.Run("domaine custom inconnu (NXDOMAIN) -> corporate_selfhost", func(t *testing.T) {
		entry := veridianTestEntry("e", "x@inconnu-total.tld", domain.EmailQueuePayload{})
		assert.Equal(t, domain.ProviderClassCorporateSelfhost, env.worker.veridianClassifyRecipient(entry))
	})

	t.Run("setter nil ne casse pas le classifier existant", func(t *testing.T) {
		env.worker.SetVeridianMXClassifier(nil) // no-op : garde le fake
		entry := veridianTestEntry("e", "info@agence-immo.fr", domain.EmailQueuePayload{})
		assert.Equal(t, domain.ProviderClassOVH, env.worker.veridianClassifyRecipient(entry))
	})
}

// fakeQueueMXResolver : MXResolver de test mappé par domaine (NXDOMAIN sinon).
type fakeQueueMXResolver struct {
	byDomain map[string][]string
}

func (f *fakeQueueMXResolver) LookupMXHosts(_ context.Context, domainName string) ([]string, error) {
	if hosts, ok := f.byDomain[domainName]; ok {
		return hosts, nil
	}
	return nil, fmt.Errorf("no MX (test)")
}

func TestVeridianProviderClassGate_RateDividedByReputationFactor(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := veridianTestWorkspace(map[string]float64{"ionos": 60}, 6000)
	ws.Settings.VeridianJitterPct = floatPtr(0) // tests de débit : sans dispersion (fiche 25 / 02-12)
	entry := veridianTestEntryFrom("e1", "lead@ionos.example", "r@"+repTestDomain, domain.EmailQueuePayload{VeridianProviderClass: "ionos"})
	entry.IntegrationID = "int-1"
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForClassAndSenderDomain(gomock.Any(), gomock.Any(), "ionos", repTestDomain, gomock.Any()).Return(0, nil).AnyTimes()

	env.worker.reputationFactors.set(ws.ID, repTestDomain, "ionos", 4)
	_, _ = env.worker.veridianProviderClassGate(ws, nil, entry)
	got := repLimiterRate(t, env, "int-1", "ionos")
	assert.InDelta(t, 15.0/60.0, got, 1e-9, "60/min ÷ 4 = 15/min")

	env2 := newVeridianThrottleTestEnv(t)
	env2.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForClassAndSenderDomain(gomock.Any(), gomock.Any(), "ionos", repTestDomain, gomock.Any()).Return(0, nil).AnyTimes()
	_, _ = env2.worker.veridianProviderClassGate(ws, nil, entry)
	got = repLimiterRate(t, env2, "int-1", "ionos")
	assert.InDelta(t, 1.0, got, 1e-9, "sans ralentissement : 60/min inchange")
}

// Lot 2 : la porte de debit applique veridianEffectiveClassRate, la fonction que
// partage EffectivePlan. Le debit du limiter egale celui du plan pour chaque facteur.
func TestVeridianProviderClassGate_UsesSharedEffectiveClassRate(t *testing.T) {
	rates := map[string]float64{"ionos": 60}
	for _, factor := range []int{1, 2, 4} {
		env := newVeridianThrottleTestEnv(t)
		ws := veridianTestWorkspace(rates, 6000)
		ws.Settings.VeridianJitterPct = floatPtr(0) // tests de débit : sans dispersion (fiche 25 / 02-12)
		entry := veridianTestEntryFrom("e1", "lead@ionos.example", "r@"+repTestDomain, domain.EmailQueuePayload{VeridianProviderClass: "ionos"})
		entry.IntegrationID = "int-1"
		env.mockMessageHistoryRepo.EXPECT().
			CountSentSinceForClassAndSenderDomain(gomock.Any(), gomock.Any(), "ionos", repTestDomain, gomock.Any()).Return(0, nil).AnyTimes()
		if factor > 1 {
			env.worker.reputationFactors.set(ws.ID, repTestDomain, "ionos", factor)
		}
		_, _ = env.worker.veridianProviderClassGate(ws, nil, entry)
		assert.InDelta(t, veridianEffectiveClassRate(rates, "ionos", factor)/60.0, repLimiterRate(t, env, "int-1", "ionos"), 1e-9, "facteur %d", factor)
	}
}

// --- Fiche 62 : variante structurée veridianProviderClassGateVerdict (consume / peek) ---

func TestVeridianProviderClassGateVerdict_ConsumeTrueMatchesLegacyGateAndDescribesTheBucket(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := veridianTestWorkspace(map[string]float64{"google": 0.5}, 6000)
	ws.Settings.VeridianJitterPct = floatPtr(0) // tests de débit : sans dispersion (fiche 25 / 02-12)
	entry := veridianTestEntry("e1", "a@gmail.com", domain.EmailQueuePayload{})

	first := env.worker.veridianProviderClassGateVerdict(ws, nil, entry, true)
	assert.False(t, first.Blocked())
	assert.Equal(t, domain.VeridianGateClassRate, first.Gate)
	assert.Equal(t, "1 jeton", first.Value)
	assert.Equal(t, "0.5/min", first.Limit)
	assert.Equal(t, "class=google", first.Detail)

	second := env.worker.veridianProviderClassGateVerdict(ws, nil, entry, true)
	require.True(t, second.Blocked(), "le jeton du premier appel a été consommé")
	assert.Equal(t, "0 jeton", second.Value)
	assert.Equal(t, "0.5/min", second.Limit)
	assert.Equal(t, domain.VeridianReasonClassRate, second.Reason)
	assert.GreaterOrEqual(t, second.Delay, time.Second)
	assert.LessOrEqual(t, second.Delay, veridianMaxProviderClassRetryDelay)

	// Le wrapper historique voit le même état (limiter partagé) et rend le même couple.
	delay, throttled := env.worker.veridianProviderClassGate(ws, nil, entry)
	assert.True(t, throttled)
	assert.GreaterOrEqual(t, delay, time.Second)
}

func TestVeridianProviderClassGateVerdict_PeekNeverConsumesNorCreatesTheLimiter(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := veridianTestWorkspace(map[string]float64{"google": 1}, 6000)
	ws.Settings.VeridianJitterPct = floatPtr(0) // tests de débit : sans dispersion (fiche 25 / 02-12)
	entry := veridianTestEntry("e1", "a@gmail.com", domain.EmailQueuePayload{})

	for i := 0; i < 5; i++ {
		v := env.worker.veridianProviderClassGateVerdict(ws, nil, entry, false)
		assert.False(t, v.Blocked(), "peek %d : le seau est intact", i)
	}
	assert.Empty(t, env.worker.GetProviderClassStats(), "peek ne crée aucun limiter")

	// Les cinq peeks n'ont rien débité : le vrai passage obtient SON jeton...
	real := env.worker.veridianProviderClassGateVerdict(ws, nil, entry, true)
	assert.False(t, real.Blocked())
	// ... et un peek après consommation voit le blocage sans rien modifier.
	before := env.worker.GetProviderClassStats()["int-1|google"].TokensAvailable
	peek := env.worker.veridianProviderClassGateVerdict(ws, nil, entry, false)
	assert.True(t, peek.Blocked())
	assert.Equal(t, "0 jeton", peek.Value)
	assert.Equal(t, domain.VeridianReasonClassRate, peek.Reason)
	after := env.worker.GetProviderClassStats()["int-1|google"].TokensAvailable
	assert.InDelta(t, before, after, 0.05, "un peek bloquant ne débite pas non plus")
}

func TestVeridianProviderClassGateVerdict_PassWithoutThrottleExplainsWhy(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)

	// Aucune config de débit.
	v := env.worker.veridianProviderClassGateVerdict(veridianTestWorkspace(nil, 6000), nil,
		veridianTestEntry("e1", "a@gmail.com", domain.EmailQueuePayload{}), true)
	assert.False(t, v.Blocked())
	assert.Nil(t, v.Value)
	assert.Nil(t, v.Limit)
	assert.Equal(t, "no class rate configured", v.Detail)

	// Config pour microsoft seulement : un destinataire gmail n'est pas throttlé.
	v = env.worker.veridianProviderClassGateVerdict(veridianTestWorkspace(map[string]float64{"microsoft": 1}, 6000), nil,
		veridianTestEntry("e2", "a@gmail.com", domain.EmailQueuePayload{}), true)
	assert.False(t, v.Blocked())
	assert.Equal(t, "class=google not throttled", v.Detail)
	assert.Empty(t, env.worker.GetProviderClassStats(), "classe non throttlée : aucun limiter créé")
}

// Sans classifieur MX, le repli suffixe est compté et ne casse rien (visibilité du repli).
func TestVeridianClassifyRecipient_NoMXClassifierFallsBackAndCounts(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	env.worker.providerMXClassifier = nil
	entry := veridianTestEntry("e1", "x@client-inconnu.example", domain.EmailQueuePayload{})
	assert.Equal(t, domain.ProviderClassCorporate, env.worker.veridianClassifyRecipient(entry))
	assert.Equal(t, domain.ProviderClassGoogle, env.worker.veridianClassifyRecipient(veridianTestEntry("e2", "x@gmail.com", domain.EmailQueuePayload{})))
	assert.Equal(t, int64(2), env.worker.mxFallbackCount.Load())
}

// Un tag non canonique posé en amont est ignoré, le MX décide.
func TestVeridianClassifyRecipient_NonCanonicalPayloadTagUsesMX(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	env.worker.SetVeridianMXClassifier(domain.NewVeridianMXClassifier(veridianMapMXResolver{"boite.example": {"mx1.mail.ovh.net"}}))
	entry := veridianTestEntry("e1", "x@boite.example", domain.EmailQueuePayload{VeridianProviderClass: "godaddy"})
	assert.Equal(t, domain.ProviderClassOVH, env.worker.veridianClassifyRecipient(entry))
}

// Scission de freemail_fr (22/10/2026, fiche 69). Un contact déjà étiqueté freemail_fr
// par ODH, ou une entrée de file figée avec ce tag, doit être classé chez son vrai FAI
// à l'envoi, sans migration. Si rien ne le rattache à un FAI, il reste freemail_fr.
func TestVeridianClassify_LegacyFreemailTagIsSplitByFAI(t *testing.T) {
	worker, _ := newVeridianDailyCapFakeEnv(t)
	worker.SetVeridianMXClassifier(domain.NewVeridianMXClassifier(veridianMapMXResolver{
		"cabinet-orange.fr":  {"smtp-in.orange.fr"},
		"cabinet-sfr.fr":     {"smtp-in.sfr.fr"},
		"cabinet-free.fr":    {"mx1.free.fr", "mx2.free.fr"},
		"cabinet-poste.fr":   {"smtpz4.laposte.net"},
		"cabinet-bbox.fr":    {"mx.bbox.fr"},
		"cabinet-google.fr":  {"aspmx.l.google.com"},
		"cabinet-ovh.fr":     {"mx1.mail.ovh.net"},
		"cabinet-inconnu.fr": {"mail.perso-inconnu.example"},
	}))
	for _, tc := range []struct {
		email string
		want  string
	}{
		// suffixe d'adresse : zéro DNS
		{"a@orange.fr", domain.ProviderClassOrange},
		{"a@wanadoo.fr", domain.ProviderClassOrange},
		{"a@sfr.fr", domain.ProviderClassSFRAltice},
		{"a@neuf.fr", domain.ProviderClassSFRAltice},
		{"a@free.fr", domain.ProviderClassFree},
		{"a@laposte.net", domain.ProviderClassLaPoste},
		{"a@bbox.fr", domain.ProviderClassBouygues},
		// domaine pro hébergé chez le FAI : le MX tranche
		{"a@cabinet-orange.fr", domain.ProviderClassOrange},
		{"a@cabinet-sfr.fr", domain.ProviderClassSFRAltice},
		{"a@cabinet-free.fr", domain.ProviderClassFree},
		{"a@cabinet-poste.fr", domain.ProviderClassLaPoste},
		{"a@cabinet-bbox.fr", domain.ProviderClassBouygues},
		// rien ne le rattache à un FAI : la classe historique reste, bridée par ses défauts
		{"a@cabinet-inconnu.fr", domain.ProviderClassFreemailFR},
		{"a@sans-dns.example", domain.ProviderClassFreemailFR},
		{"a@gmx.fr", domain.ProviderClassFreemailFR},
		// un tag périmé ne fait pas basculer le contact hors de la famille FAI
		{"a@cabinet-google.fr", domain.ProviderClassFreemailFR},
		{"a@cabinet-ovh.fr", domain.ProviderClassFreemailFR},
	} {
		entry := veridianTestEntryFrom("t-"+tc.email, tc.email, "bot@send.fr",
			domain.EmailQueuePayload{VeridianProviderClass: domain.ProviderClassFreemailFR})
		assert.Equal(t, tc.want, worker.veridianClassifyRecipient(entry), tc.email)
	}
}

// L3 : la porte de débit lit la cadence de la politique du workspace (surcharge puis preset), pas une constante.
func TestVeridianProviderClassGate_CadenceDeLaPolitiqueDuWorkspace(t *testing.T) {
	enableVeridianClassDefaults(t)
	withPolicy(t, nil, map[string]float64{"google": 6}, nil, map[string]domain.VeridianPolicyOverridden{"google": {RatePerMin: true}})
	env := newVeridianThrottleTestEnv(t)
	workspace := veridianTestWorkspace(nil, 6000) // aucun débit posé à la main
	entry := veridianTestEntry("e1", "a@gmail.com", domain.EmailQueuePayload{VeridianProviderClass: "google"})

	_, throttled := env.worker.veridianProviderClassGate(workspace, nil, entry)
	assert.False(t, throttled, "premier passage : jeton")
	delay, throttled := env.worker.veridianProviderClassGate(workspace, nil, entry)
	assert.True(t, throttled)
	assert.Less(t, delay, 30*time.Second, "6 mails/min : bien plus vite que le preset (0,3/min = 200 s)")
}

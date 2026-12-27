package queue

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

type plafondFactice struct {
	today, place       VeridianSequenceCap
	errToday, errPlace error
	appels             []string
}

func (p *plafondFactice) Today(_ context.Context, ws, seq string, _ domain.VeridianDay) (VeridianSequenceCap, error) {
	p.appels = append(p.appels, "today:"+ws+":"+seq)
	return p.today, p.errToday
}
func (p *plafondFactice) Reserve(_ context.Context, ws, seq, msg string, _ domain.VeridianDay) (VeridianSequenceCap, error) {
	p.appels = append(p.appels, "reserve:"+ws+":"+seq+":"+msg)
	return p.place, p.errPlace
}

func bancPlafond(t *testing.T, c VeridianSequenceCapChecker) (*EmailQueueWorker, *mocks.MockEmailQueueRepository, *domain.Workspace, *domain.EmailQueueEntry) {
	t.Helper()
	ctrl := gomock.NewController(t)
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Debug(gomock.Any()).AnyTimes()
	log.EXPECT().Info(gomock.Any()).AnyTimes()
	log.EXPECT().Warn(gomock.Any()).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	repo := mocks.NewMockEmailQueueRepository(ctrl)
	w := NewEmailQueueWorker(repo, mocks.NewMockWorkspaceRepository(ctrl), mocks.NewMockEmailServiceInterface(ctrl), mocks.NewMockMessageHistoryRepository(ctrl), DefaultWorkerConfig(), log)
	w.ctx = context.Background()
	SetVeridianSequenceCapChecker(c)
	t.Cleanup(func() { SetVeridianSequenceCapChecker(nil) })
	return w, repo, &domain.Workspace{ID: "ws"}, &domain.EmailQueueEntry{ID: "e", MessageID: "m", SourceType: domain.EmailQueueSourceAutomation, SourceID: "seq", IntegrationID: "i"}
}

func attente(t *testing.T, at time.Time, voulu time.Duration) {
	t.Helper()
	assert.InDelta(t, voulu.Seconds(), time.Until(at).Seconds(), 5)
}

// Séquence pleine : reportée, sans consommer d'essai ni prendre de place.
func TestSequenceCapGate_FullSequenceWaits(t *testing.T) {
	c := &plafondFactice{today: VeridianSequenceCap{Applies: true, Used: 30, Cap: 30}}
	w, repo, ws, e := bancPlafond(t, c)
	repo.EXPECT().SetNextRetry(gomock.Any(), "ws", "e", gomock.Any()).DoAndReturn(func(_ context.Context, _, _ string, at time.Time) error {
		attente(t, at, veridianDailyCapRecheckInterval)
		return nil
	})
	assert.False(t, w.veridianSequenceCapGate(ws, e))
	assert.Equal(t, []string{"today:ws:seq"}, c.appels)
	assert.True(t, strings.Contains(veridianSequenceCapDetail(c.today), "30 envois sur 30"))
}

// Tout le reste passe : aucun appel au dépôt de la file n'est attendu, le banc échouerait.
func TestSequenceCapGate_LetsEverythingElseThrough(t *testing.T) {
	for nom, c := range map[string]*plafondFactice{
		"il reste une place": {today: VeridianSequenceCap{Applies: true, Used: 29, Cap: 30}},
		"compte payant":      {today: VeridianSequenceCap{Used: 500, Cap: 30}},
		"réglage illisible":  {errToday: errors.New("base coupée")},
		"sans aucun réglage": {},
	} {
		w, _, ws, e := bancPlafond(t, c)
		assert.True(t, w.veridianSequenceCapGate(ws, e), nom)
	}
	c := &plafondFactice{today: VeridianSequenceCap{Applies: true, Used: 30, Cap: 30}}
	w, _, ws, e := bancPlafond(t, c)
	e.SourceType = domain.EmailQueueSourceBroadcast
	assert.True(t, w.veridianSequenceCapGate(ws, e), "campagne")
	lease, ok := w.veridianReserveSequenceCap(ws, e, nil)
	assert.True(t, ok)
	assert.Nil(t, lease)
	assert.Empty(t, c.appels, "une campagne n'interroge même pas le plafond")
}

func TestReserveSequenceCap_Outcomes(t *testing.T) {
	prise := VeridianSequenceCap{Applies: true, Reserved: true, Used: 7, Cap: 30}
	w, _, ws, e := bancPlafond(t, &plafondFactice{place: prise})
	lease, ok := w.veridianReserveSequenceCap(ws, e, nil)
	assert.True(t, ok)
	assert.Equal(t, &veridianDailyQuotaLease{messageID: "m", kind: domain.VeridianDailyQuotaKindSequence, created: true}, lease)

	prise.AlreadyReserved = true
	w, _, ws, e = bancPlafond(t, &plafondFactice{place: prise})
	lease, ok = w.veridianReserveSequenceCap(ws, e, nil)
	assert.True(t, ok)
	assert.False(t, lease.created, "place d'un essai précédent : on ne la rend pas deux fois")

	w, _, ws, e = bancPlafond(t, &plafondFactice{errPlace: errors.New("réglage illisible")})
	_, ok = w.veridianReserveSequenceCap(ws, e, nil)
	assert.True(t, ok, "on ne sait pas si la séquence est concernée : l'envoi continue")

	for nom, c := range map[string]struct {
		p     *plafondFactice
		delai time.Duration
	}{
		"dernière place prise entre-temps": {&plafondFactice{place: VeridianSequenceCap{Applies: true, Used: 30, Cap: 30}}, veridianDailyCapRecheckInterval},
		"plafonnée, compteur illisible":    {&plafondFactice{place: VeridianSequenceCap{Applies: true, Cap: 30}, errPlace: errors.New("x")}, veridianSequenceCapErrorRetry},
	} {
		w, repo, ws, e := bancPlafond(t, c.p)
		repo.EXPECT().SetNextRetryAndRefundAttempt(gomock.Any(), "ws", "e", gomock.Any()).DoAndReturn(func(_ context.Context, _, _ string, at time.Time) error {
			attente(t, at, c.delai)
			return nil
		})
		_, ok := w.veridianReserveSequenceCap(ws, e, &veridianSelectionResult{})
		assert.False(t, ok, nom)
	}
}

// La chaîne complète : une séquence pleine ne va jamais jusqu'au transport.
func TestProcessEntry_FullSequenceNeverReachesSMTP(t *testing.T) {
	w, ws, entry, trace := pipelineFixture(t, nil)
	entry.SourceType, entry.SourceID = domain.EmailQueueSourceAutomation, "seq"
	SetVeridianSequenceCapChecker(&plafondFactice{today: VeridianSequenceCap{Applies: true, Used: 30, Cap: 30}})
	t.Cleanup(func() { SetVeridianSequenceCapChecker(nil) })
	w.queueRepo.(*mocks.MockEmailQueueRepository).EXPECT().SetNextRetry(gomock.Any(), "workspace-1", "entry-1", gomock.Any()).Return(nil)
	w.messageHistoryRepo.(*mocks.MockMessageHistoryRepository).EXPECT().GetByContact(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, 0, nil).AnyTimes()
	w.processEntry(ws, entry)
	assert.Equal(t, []string{"Pre>", "Pre<"}, *trace)
}

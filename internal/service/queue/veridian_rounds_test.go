package queue

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// passages compte, par espace, les dépilages et ceux qui se chevauchent.
type passages struct {
	mu        sync.Mutex
	vus       map[string]int
	enCours   map[string]int
	chevauche bool
}

func (p *passages) entre(ws string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.vus[ws]++
	p.enCours[ws]++
	p.chevauche = p.chevauche || p.enCours[ws] > 1
}

func (p *passages) sort(ws string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.enCours[ws]--
}

func (p *passages) nombre(ws string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.vus[ws]
}

// gros clients : leur lot dure jusqu'à lacher. Plus nombreux que les places (5), et listés AVANT le petit.
func moteur(t *testing.T, gros int) (*EmailQueueWorker, *passages, func()) {
	t.Helper()
	ctrl := gomock.NewController(t)
	file, espaces := mocks.NewMockEmailQueueRepository(ctrl), mocks.NewMockWorkspaceRepository(ctrl)
	var liste []*domain.Workspace
	for i := 0; i < gros; i++ {
		liste = append(liste, &domain.Workspace{ID: fmt.Sprintf("gros%d", i)})
	}
	liste = append(liste, &domain.Workspace{ID: "petit"})
	espaces.EXPECT().List(gomock.Any()).Return(liste, nil).AnyTimes()
	p := &passages{vus: map[string]int{}, enCours: map[string]int{}}
	lache := make(chan struct{})
	file.EXPECT().FetchPending(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, ws string, _ int) ([]*domain.EmailQueueEntry, error) {
			p.entre(ws)
			defer p.sort(ws)
			if ws != "petit" {
				<-lache
			}
			return nil, nil
		}).AnyTimes()
	cfg := DefaultWorkerConfig()
	cfg.PollInterval = 20 * time.Millisecond
	w := NewEmailQueueWorker(file, espaces, mocks.NewMockEmailServiceInterface(ctrl), mocks.NewMockMessageHistoryRepository(ctrl), cfg, logger.NewLogger())
	var une sync.Once
	lacher := func() { une.Do(func() { close(lache) }) }
	t.Cleanup(func() { lacher(); w.Stop() })
	return w, p, lacher
}

func TestVeridianRounds_UnPetitClientNAttendPasLesGros(t *testing.T) {
	w, p, lacher := moteur(t, 12)
	require.NoError(t, w.Start(context.Background()))
	require.Eventually(t, func() bool { return p.nombre("petit") >= 5 }, 10*time.Second, 10*time.Millisecond, "servi encore et encore pendant que douze gros envoient")
	for i := 0; i < 12; i++ {
		require.Equal(t, 1, p.nombre(fmt.Sprintf("gros%d", i)), "un lot en cours n'est jamais repris en double")
	}
	lacher()
	require.Eventually(t, func() bool { return p.nombre("gros0") >= 2 && p.nombre("gros11") >= 2 }, 10*time.Second, 10*time.Millisecond, "fini, il repasse")
	p.mu.Lock()
	defer p.mu.Unlock()
	require.False(t, p.chevauche, "jamais deux fils pour un espace : les plafonds et l'ordre en dépendent")
}

// La boucle de l'amont, elle, arrête le petit client : sans cela, l'essai précédent ne prouverait rien.
func TestVeridianRounds_BoucleDeLAmontReproduitLeDefaut(t *testing.T) {
	t.Setenv(veridianRoundsEnv, "lot")
	w, p, lacher := moteur(t, 5)
	require.NoError(t, w.Start(context.Background()))
	require.Eventually(t, func() bool { return p.nombre("gros4") == 1 }, 5*time.Second, 5*time.Millisecond)
	time.Sleep(time.Second)
	require.Zero(t, p.nombre("petit"), "cinq gros occupent les cinq places")
	lacher()
	require.Eventually(t, func() bool { return p.nombre("petit") >= 1 }, 5*time.Second, 10*time.Millisecond)
}

// L'arrêt attend les envois en cours : couper un envoi entre le SMTP et sa marque le ferait partir deux fois.
func TestVeridianRounds_LArretAttendLesEnvoisEnCours(t *testing.T) {
	w, p, lacher := moteur(t, 1)
	require.NoError(t, w.Start(context.Background()))
	require.Eventually(t, func() bool { return p.nombre("gros0") == 1 }, 5*time.Second, 5*time.Millisecond)
	arrete := make(chan struct{})
	go func() { w.Stop(); close(arrete) }()
	select {
	case <-arrete:
		t.Fatal("arrêté pendant un envoi")
	case <-time.After(700 * time.Millisecond):
	}
	lacher()
	select {
	case <-arrete:
	case <-time.After(5 * time.Second):
		t.Fatal("l'arrêt ne finit pas")
	}
}

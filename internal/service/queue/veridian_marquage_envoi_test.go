package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/golang/mock/gomock"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Montage du chemin réel (processEntry) : un seul intégration, sans plafond atteint.
func veridianMarquageEntree(t *testing.T) (*veridianThrottleTestEnv, *domain.Workspace, *domain.EmailQueueEntry) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	workspace := veridianTestPoolWorkspace([]string{"nord"}, []domain.Integration{nord}, map[string]int{"google": 1})
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"
	entry.Payload.FromName = "Veridian"
	veridianExpectHealthyReputation(env, "ws-1", "nord-propre.example")
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForClassAndSenderDomain(gomock.Any(), "ws-1", "google", "nord-propre.example", gomock.Any()).
		Return(0, nil).AnyTimes()
	env.worker.messageHistoryRepo = newVeridianPoolQuotaRepo(env)
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", "e1").Return(nil)
	env.mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
	return env, workspace, entry
}

// Un échec passager du marquage après un envoi réussi ne fait pas renvoyer le mail : le marquage est repris.
func TestMarquageApresEnvoi_ReessaieLeMarquageAvantDeRenoncer(t *testing.T) {
	prev := veridianMarqueAttente
	veridianMarqueAttente = 0
	t.Cleanup(func() { veridianMarqueAttente = prev })

	env, workspace, entry := veridianMarquageEntree(t)
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil).Times(1)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e1").Return(errors.New("connexion coupée")).Times(2)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e1").Return(nil).Times(1)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)

	env.worker.processEntry(workspace, entry)
}

// L'arrêt de l'app pendant l'envoi ne doit pas empêcher le marquage : il part d'un contexte détaché.
func TestMarquageApresEnvoi_SurvitAUnArretPendantLEnvoi(t *testing.T) {
	prev := veridianMarqueAttente
	veridianMarqueAttente = 0
	t.Cleanup(func() { veridianMarqueAttente = prev })

	env, workspace, entry := veridianMarquageEntree(t)
	ctx, arret := context.WithCancel(context.Background())
	env.worker.ctx = ctx
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).DoAndReturn(
		func(context.Context, domain.SendEmailProviderRequest, bool) error {
			arret() // l'arrêt arrive pendant l'envoi : le mail est déjà parti
			return nil
		})
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e1").DoAndReturn(
		func(c context.Context, _ string, _ string) error { return c.Err() }) // nil seulement si le contexte n'est pas annulé
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)

	env.worker.processEntry(workspace, entry)
}

// Budget : au pire, les essais et les attentes tiennent sous les deux minutes de la reprise des lignes « processing ».
func TestMarquageApresEnvoi_BudgetSousLaReprise(t *testing.T) {
	pire := time.Duration(veridianMarqueEssais) * veridianMarqueDelaiEssai
	attente := veridianMarqueAttente
	for essai := 1; essai < veridianMarqueEssais; essai++ {
		pire += attente
		attente *= 2
	}
	require.Less(t, pire, 2*time.Minute, "le marquage doit finir avant la reprise (%v)", pire)
}

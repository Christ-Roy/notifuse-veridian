package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Montage du chemin réel (processEntry) : un seul intégration, sans plafond atteint. Identifiant propre à chaque essai
// (le souvenir des envois est global au processus).
func veridianMarquageEntree(t *testing.T, id string) (*veridianThrottleTestEnv, *domain.Workspace, *domain.EmailQueueEntry) {
	env := newVeridianThrottleTestEnv(t)
	nord := veridianTestPoolIntegration("nord", "hello@nord-propre.example")
	workspace := veridianTestPoolWorkspace([]string{"nord"}, []domain.Integration{nord}, map[string]int{"google": 1})
	entry := veridianTestEntry(id, "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	entry.Payload.FromAddress = "hello@nord-propre.example"
	entry.Payload.FromName = "Veridian"
	veridianExpectHealthyReputation(env, "ws-1", "nord-propre.example")
	env.mockMessageHistoryRepo.EXPECT().
		CountSentSinceForClassAndSenderDomain(gomock.Any(), "ws-1", "google", "nord-propre.example", gomock.Any()).
		Return(0, nil).AnyTimes()
	env.worker.messageHistoryRepo = newVeridianPoolQuotaRepo(env)
	env.mockQueueRepo.EXPECT().MarkAsProcessing(gomock.Any(), "ws-1", id).Return(nil).AnyTimes()
	env.mockQueueRepo.EXPECT().SetNextRetry(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
	return env, workspace, entry
}

func veridianSansAttente(t *testing.T) {
	prevA, prevD, prevE := veridianMarqueAttente, veridianMarqueDelaiEssai, veridianDelaiEcriture
	veridianMarqueAttente = 0
	t.Cleanup(func() { veridianMarqueAttente, veridianMarqueDelaiEssai, veridianDelaiEcriture = prevA, prevD, prevE })
}

// Un échec passager du marquage après un envoi réussi : le marquage est repris, le mail part une fois.
func TestMarquageApresEnvoi_ReessaieLeMarquageAvantDeRenoncer(t *testing.T) {
	veridianSansAttente(t)
	env, workspace, entry := veridianMarquageEntree(t, "e-reessai")
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil).Times(1)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e-reessai").Return(errors.New("connexion coupée")).Times(2)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e-reessai").Return(nil).Times(1)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.worker.processEntry(workspace, entry)
}

// Arrêt demandé PENDANT un SMTP lent (3 s) : un seul mail, la ligne est marquée, l'historique est écrit, l'automation est
// prévenue, et l'arrêt n'a pas coupé l'envoi en vol.
func TestMarquageApresEnvoi_ArretPendantSmtpLentUnSeulMail(t *testing.T) {
	veridianSansAttente(t)
	env, workspace, entry := veridianMarquageEntree(t, "e-lent")
	ctx, arret := context.WithCancel(context.Background())
	env.worker.ctx = ctx
	var prevenus int
	env.worker.onEmailSent = func(string, domain.EmailQueueSourceType, string, string, string) { prevenus++ }
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).DoAndReturn(
		func(c context.Context, _ domain.SendEmailProviderRequest, _ bool) error {
			arret()
			time.Sleep(3 * time.Second) // SMTP lent : le faux serveur accepte pendant l'arrêt
			return c.Err()              // nil tant que la grâce n'est pas écoulée
		}).Times(1)
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e-lent").Return(nil).Times(1)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).DoAndReturn(
		func(c context.Context, _ string, _ string, _ *domain.MessageHistory) error {
			if c.Err() != nil {
				return c.Err()
			}
			return nil
		}).Times(1)

	env.worker.processEntry(workspace, entry)
	require.Equal(t, 1, prevenus, "l'automation est prévenue une fois")
}

// Base coupée au-delà du budget du marquage, puis revenue : le mail n'est PAS renvoyé à la reprise.
func TestMarquageApresEnvoi_BaseCoupeePuisRevenueUnSeulMail(t *testing.T) {
	veridianSansAttente(t)
	env, workspace, entry := veridianMarquageEntree(t, "e-coupee")
	env.mockEmailService.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil).Times(1)
	// Premier passage : toutes les tentatives du marquage échouent (base coupée au-delà du budget).
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e-coupee").Return(errors.New("base coupée")).Times(veridianMarqueEssais)
	// Reprise : la base est revenue, le marquage passe ; aucun second envoi.
	env.mockQueueRepo.EXPECT().MarkAsSent(gomock.Any(), "ws-1", "e-coupee").Return(nil).Times(1)
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil).Times(1)

	env.worker.processEntry(workspace, entry)
	env.worker.processEntry(workspace, entry)
}

// Arrêt AVANT l'envoi : aucun mail, et la ligne n'est pas marquée (elle sera reprise).
func TestMarquageApresEnvoi_ArretAvantEnvoiAucunMail(t *testing.T) {
	veridianSansAttente(t)
	env, workspace, entry := veridianMarquageEntree(t, "e-avant")
	ctx, arret := context.WithCancel(context.Background())
	arret()
	env.worker.ctx = ctx
	// Aucun SendEmail ni MarkAsSent attendu : tout appel serait refusé par gomock.
	env.worker.processEntry(workspace, entry)
}

// Budget : l'arrêt demandé, l'envoi en vol (grâce), le marquage et deux écritures tiennent sous les 60 s du conteneur, avec
// de la marge pour le serveur HTTP et la fermeture de la base (45 s au plus).
func TestMarquageApresEnvoi_BudgetSousLArretDuConteneur(t *testing.T) {
	pire := veridianGraceEnvoi
	pire += time.Duration(veridianMarqueEssais) * veridianMarqueDelaiEssai
	attente := veridianMarqueAttente
	for essai := 1; essai < veridianMarqueEssais; essai++ {
		pire += attente
		attente *= 2
	}
	pire += 2 * veridianDelaiEcriture
	require.Less(t, pire, 45*time.Second, "après arrêt, le worker doit finir bien avant les 60 s du conteneur (%v)", pire)
	require.Less(t, veridianGraceEnvoi+time.Duration(veridianMarqueEssais)*veridianMarqueDelaiEssai, 2*time.Minute, "le marquage tient sous la reprise")
}

// En service, l'historique d'un mail parti a le temps d'une base lente ; pendant un arrêt, l'écriture reste courte.
func TestMarquageApresEnvoi_DelaiDEcriture(t *testing.T) {
	reste := func(arret context.Context) time.Duration {
		c, annule := veridianContexteEcriture(arret)
		defer annule()
		fin, ok := c.Deadline()
		require.True(t, ok)
		require.NoError(t, c.Err(), "l'écriture n'est jamais annulée par l'arrêt")
		return time.Until(fin)
	}
	require.Greater(t, reste(context.Background()), 20*time.Second)
	ctx, arret := context.WithCancel(context.Background())
	arret()
	require.LessOrEqual(t, reste(ctx), veridianDelaiEcriture)
}

// Une ligne reprise peut attendre des heures avant de repasser à l'envoi : le souvenir doit encore la couvrir, puis s'effacer.
func TestMarquageApresEnvoi_SouvenirTientLaJournee(t *testing.T) {
	poser := func(age time.Duration) bool {
		veridianSouvenirEnvoi("e-souvenir")
		veridianSouvenirEnvois.mu.Lock()
		veridianSouvenirEnvois.pars["e-souvenir"] = time.Now().Add(-age)
		veridianSouvenirEnvois.mu.Unlock()
		return veridianEnvoiDejaFait("e-souvenir")
	}
	t.Cleanup(func() { veridianSouvenirOublier("e-souvenir") })
	require.True(t, poser(20*time.Hour), "reportée au lendemain : pas de second mail")
	require.False(t, poser(25*time.Hour), "le souvenir ne grossit pas sans fin")
}

package queue

import (
	"context"
	"testing"
	"time"

	"github.com/golang/mock/gomock"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// Passerelles de l'essai de bout en bout de la fiche 134 (paquet queue_test, veridian_retenue_bout_en_bout_test.go). Elles exposent
// la garde, le pipeline et le poller aux seuls tests : ce fichier n'est compilé que pour les tests, et rien de la production ne change.

// RetenueBoutWorker rend un worker de test dont la file, l'automation, l'historique et les réponses sont ceux donnés. Rend aussi la liste
// des adresses écartées par la garde finale.
func RetenueBoutWorker(t *testing.T, queue domain.EmailQueueRepository, autos domain.AutomationRepository, history domain.MessageHistoryRepository, reply domain.VeridianContactReplyRepository) (*EmailQueueWorker, func() []string) {
	t.Helper()
	env := newFMEnv(t)
	env.worker.queueRepo = queue
	env.worker.automationRepo = autos
	env.worker.messageHistoryRepo = history
	env.worker.SetAutomationSendGuard(autos, mocks.NewMockContactListRepository(gomock.NewController(t)), reply)
	return env.worker, func() []string { return env.exits }
}

// RetenueBoutPre joue l'étape Pre (toutes les portes avant la sélection de l'expéditeur).
func RetenueBoutPre(w *EmailQueueWorker, ws *domain.Workspace, e *domain.EmailQueueEntry) bool {
	return (&veridianSendPipeline{w: w}).Pre(&SendContext{Workspace: ws, Entry: e})
}

// RetenueBoutAutorise joue la garde finale, juste avant le fournisseur (réponse reçue, rebond, sortie).
func RetenueBoutAutorise(w *EmailQueueWorker, ws *domain.Workspace, e *domain.EmailQueueEntry) bool {
	return w.veridianAutomationSendAllowed(ws, e)
}

// RetenueBoutPoller rend un poller dont le serveur IMAP porte les UID donnés, et dont les UID vus sont ceux de seen (partagés entre
// redémarrages, comme la base). dialErr, s'il est donné, est l'erreur de connexion du serveur.
func RetenueBoutPoller(t *testing.T, seen map[uint32]bool, uids []uint32, dialErr error, gate VeridianBoxGate, releve MailboxSyncer,
	store domain.VeridianBoxCatchUpStore, consumer domain.VeridianIMAPConsumer) *VeridianIMAPPollerService {
	t.Helper()
	ctrl := gomock.NewController(t)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
	uidRepo.EXPECT().FilterUnseen(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _, _ string, _ uint32, in []uint32) ([]uint32, error) {
			out := []uint32{}
			for _, u := range in {
				if !seen[u] {
					out = append(out, u)
				}
			}
			return out, nil
		}).AnyTimes()
	uidRepo.EXPECT().MarkSeen(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _, _ string, _ uint32, us []uint32) error {
			for _, u := range us {
				seen[u] = true
			}
			return nil
		}).AnyTimes()
	messages := make([]*domain.VeridianIMAPMessage, 0, len(uids))
	for _, u := range uids {
		messages = append(messages, &domain.VeridianIMAPMessage{UID: u})
	}
	p := NewVeridianIMAPPollerService(mocks.NewMockWorkspaceRepository(ctrl), uidRepo, newTestLogger(ctrl), 0, 0)
	p.dialer = &fakeIMAPDialer{client: &fakeIMAPClient{uidValidity: 42, messages: messages}, dialErr: dialErr}
	p.RegisterBoxGate(gate)
	p.RegisterBoxCatchUp(store)
	p.RegisterMailboxSyncer(releve)
	p.RegisterConsumer(consumer)
	return p
}

// RetenueBoutRelève relève une boîte comme le fait la boucle du poller, puis rend si elle a été lue.
func RetenueBoutRelève(p *VeridianIMAPPollerService, ctx context.Context, ws *domain.Workspace, box *domain.Integration) bool {
	return p.pollGated(ctx, ws, box)
}

// RetenueBoutTempsPasse fait comme si le temps avait passé : une minute de cache de l'espace ne retient plus l'ancienne lecture.
func RetenueBoutTempsPasse() {
	retenueCache.Lock()
	retenueCache.byWorkspace = map[string]veridianRetenueSnapshot{}
	retenueCache.Unlock()
}

// RetenueBoutAutomation rend une automation en vie : un premier mail (« j0a ») suivi d'un délai puis d'une relance (« j4 »). La relance
// doit être atteignable depuis le premier mail, comme dans une vraie séquence.
func RetenueBoutAutomation(id string) *domain.Automation {
	suite := func(s string) *string { return &s }
	return &domain.Automation{ID: id, Status: domain.AutomationStatusLive, Nodes: []*domain.AutomationNode{
		{ID: "j0a", Type: domain.NodeTypeEmail, Config: map[string]interface{}{"template_id": "tpl-j0"}, NextNodeID: suite("w1")},
		{ID: "w1", Type: domain.NodeTypeDelay, Config: map[string]interface{}{}, NextNodeID: suite("j4")},
		{ID: "j4", Type: domain.NodeTypeEmail, Config: map[string]interface{}{"template_id": "tpl-relance"}},
	}}
}

// RetenueBoutJ0 rend le premier mail livré d'une séquence, vers le profil « nord ».
func RetenueBoutJ0(automationID string) *domain.MessageHistory {
	sent := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	a := automationID
	return &domain.MessageHistory{ID: "ws-1_j0", AutomationID: &a, Channel: "email", TemplateID: "tpl-j0",
		SentAt: &sent, CreatedAt: sent.Add(-time.Minute), VeridianSenderEmail: "robert@agences-veridian.fr", VeridianProfileID: "nord"}
}

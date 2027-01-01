package queue_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service/queue"
	"github.com/Notifuse/notifuse/internal/veridian/boxpassword"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Essai de bout en bout (fiche 134). Vraie base de workspace (schéma de production et toutes les migrations Veridian), vrai dépôt de
// file, vraie attente de rattrapage, vrai refus posé par le gabarit de la boîte, vrai prédicat de réponse. Faux : le serveur IMAP (il
// porte 150 messages), l'écrivain de relève et le consommateur de réponses (ce que la production fait ailleurs, éprouvé dans leurs
// paquets). Le redémarrage est rejoué : nouveau poller, nouveau worker, cache de l'espace vidé.

const bWS = "ws-1"

func bBase(t *testing.T) *sql.DB {
	t.Helper()
	return testpg.System(t, func(db *sql.DB) error {
		if err := database.InitializeWorkspaceDatabase(db); err != nil {
			return err
		}
		for _, spec := range veridian.Default.List() {
			for _, q := range spec.Workspace {
				if _, err := db.Exec(q); err != nil {
					return fmt.Errorf("V%d : %w", spec.Number, err)
				}
			}
		}
		return nil
	})
}

// bWorkspace : un profil d'envoi « nord » dont les réponses arrivent dans la boîte « box-1 ».
func bWorkspace() *domain.Workspace {
	profile := domain.Integration{ID: "nord", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP, VeridianReturnIMAPIntegrationID: "box-1"}}
	box := domain.Integration{ID: "box-1", Type: domain.IntegrationTypeIMAP, UpdatedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		IMAPSettings: &domain.IMAPSettings{Host: "imap.example.com", Port: 993, Username: "a@example.fr", Password: "p", UseTLS: true, Folder: "INBOX"}}
	return &domain.Workspace{ID: bWS, Integrations: domain.Integrations{profile, box}}
}

// bEntree : une relance en attente de la séquence « auto-1 » pour une personne.
func bEntree(id, email string) *domain.EmailQueueEntry {
	return &domain.EmailQueueEntry{ID: id, SourceType: domain.EmailQueueSourceAutomation, SourceID: "auto-1", ContactEmail: email,
		MessageID: bWS + "_" + id, NodeID: "j4", TemplateID: "tpl-relance", IntegrationID: "nord"}
}

// bReleve : l'écrivain de relève. Un refus écrit l'erreur (la garde la lit) ; une relève réussie l'efface.
type bReleve struct{ db *sql.DB }

func (r bReleve) SyncBox(ctx context.Context, ws *domain.Workspace, integ *domain.Integration) {
	_, _ = r.db.ExecContext(ctx, `INSERT INTO veridian_mail_sync_state (integration_id, folder, uid_validity, last_uid, cursor, last_run_at, last_ok_at, last_error, total_ingested)
		VALUES ($1, 'INBOX', 42, 0, '', now(), now(), '', 0)
		ON CONFLICT ON CONSTRAINT veridian_mail_sync_state_pkey DO UPDATE SET last_run_at = now(), last_ok_at = now(), last_error = ''`, integ.ID)
}

func (r bReleve) SyncWorkspace(context.Context, *domain.Workspace) {}

func (r bReleve) BoxRefused(ctx context.Context, ws *domain.Workspace, integ *domain.Integration, answer string) {
	_, _ = r.db.ExecContext(ctx, `INSERT INTO veridian_mail_sync_state (integration_id, folder, uid_validity, last_uid, cursor, last_run_at, last_ok_at, last_error, total_ingested)
		VALUES ($1, 'INBOX', 42, 0, '', now(), NULL, $2, 0)
		ON CONFLICT ON CONSTRAINT veridian_mail_sync_state_pkey DO UPDATE SET last_run_at = now(), last_error = EXCLUDED.last_error`, integ.ID, answer)
}

// bReponses : le consommateur de réponses. Un message de la personne inscrit une réponse humaine (ce que la production fait à la lecture).
type bReponses struct {
	db      *sql.DB
	auteurs map[uint32]string
}

func (c bReponses) Name() string { return "reponses-bout" }

func (c bReponses) OnNewMessage(msg *domain.VeridianIMAPMessage) error {
	email, ok := c.auteurs[msg.UID]
	if !ok {
		return nil
	}
	_, err := c.db.Exec(`INSERT INTO veridian_contact_reply (contact_email, match_type) VALUES ($1, 'sender') ON CONFLICT DO NOTHING`, email)
	return err
}

func bEtat(t *testing.T, db *sql.DB, id string) (reason string, attempts int, present bool) {
	t.Helper()
	err := db.QueryRow(`SELECT COALESCE(defer_reason, ''), attempts FROM email_queue WHERE id = $1`, id).Scan(&reason, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, false
	}
	require.NoError(t, err)
	return reason, attempts, true
}

func TestRetenueIllisible_BoutEnBout(t *testing.T) {
	t.Setenv("VERIDIAN_RETENUE_ILLISIBLE", "on")
	db := bBase(t)
	ctx := context.Background()
	ctrl := gomock.NewController(t)
	ws := bWorkspace()
	box := &ws.Integrations[1]

	// Le vrai dépôt de file, et deux relances en attente : Ana (a répondu pendant la panne), Bo (n'a pas répondu).
	queueRepo := repository.NewEmailQueueRepositoryWithDB(db)
	require.NoError(t, queueRepo.Enqueue(ctx, bWS, []*domain.EmailQueueEntry{bEntree("q-a", "ana@example.com"), bEntree("q-b", "bo@example.com")}))
	entA, entB := bEntree("q-a", "ana@example.com"), bEntree("q-b", "bo@example.com")

	// Les dépôts de réponse et de relève réels, sur la même base. Le premier mail de chacun est livré (ancre vers « nord »).
	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	wsRepo.EXPECT().GetConnection(gomock.Any(), bWS).Return(db, nil).AnyTimes()
	reply := repository.NewVeridianContactReplyRepository(wsRepo)
	history := mocks.NewMockMessageHistoryRepository(ctrl)
	history.EXPECT().GetByContact(gomock.Any(), bWS, gomock.Any(), gomock.Any(), gomock.Any(), 0).
		DoAndReturn(func(context.Context, string, string, string, int, int) ([]*domain.MessageHistory, int, error) {
			return []*domain.MessageHistory{queue.RetenueBoutJ0("auto-1")}, 1, nil
		}).AnyTimes()
	autos := mocks.NewMockAutomationRepository(ctrl)
	autos.EXPECT().GetByID(gomock.Any(), bWS, "auto-1").Return(queue.RetenueBoutAutomation("auto-1"), nil).AnyTimes()

	store := repository.NewVeridianBoxCatchUpRepositoryWithDB(db)
	queue.SetVeridianRetenueIllisible(store, repository.NewVeridianInboxSyncRepositoryWithDB(db))
	t.Cleanup(func() { queue.SetVeridianRetenueIllisible(nil, nil) })
	releve := bReleve{db: db}
	gate := boxpassword.Pace{DB: func(context.Context, string) (*sql.DB, error) { return db, nil }, Secret: "k", Log: logger.NewLoggerWithLevel("disabled")}
	consumer := bReponses{db: db, auteurs: map[uint32]string{150: "ana@example.com"}}
	var uids []uint32
	for i := uint32(1); i <= 150; i++ {
		uids = append(uids, i)
	}
	seen := map[uint32]bool{}
	errRefus := errors.New("authentification IMAP: imap: NO LOGIN failed")

	// 1) La boîte refuse son mot de passe. Le refus est constaté et l'attente est posée en base.
	w, _ := queue.RetenueBoutWorker(t, queueRepo, autos, history, reply)
	p1 := queue.RetenueBoutPoller(t, seen, uids, errRefus, gate, releve, store, consumer)
	queue.RetenueBoutRelève(p1, ctx, ws, box)
	// Le refus dure depuis deux heures, et le serveur est dû à nouveau.
	_, err := db.Exec(`UPDATE veridian_box_catch_up SET depuis = now() - interval '2 hours';
		UPDATE veridian_box_refusal SET refused_at = now() - interval '2 hours', next_try_at = now() - interval '1 minute'`)
	require.NoError(t, err)
	queue.RetenueBoutTempsPasse()
	// 2) Pendant la panne, les deux relances sont retenues : aucun essai usé, la raison est écrite sur la file.
	require.False(t, queue.RetenueBoutPre(w, ws, entA), "relance d'Ana retenue pendant la panne")
	require.False(t, queue.RetenueBoutPre(w, ws, entB), "relance de Bo retenue pendant la panne")
	for _, id := range []string{"q-a", "q-b"} {
		reason, attempts, present := bEtat(t, db, id)
		require.True(t, present)
		assert.Equal(t, domain.VeridianReasonReplyBoxUnreadable, reason)
		assert.Zero(t, attempts, "aucun essai usé")
	}

	// 3) Le serveur accepte le mot de passe. La boîte est relue, mais le premier lot ne couvre que 100 messages sur 150 : la réponse d'Ana
	// est dans le reste. Le refus est levé, l'attente de rattrapage reste.
	p2 := queue.RetenueBoutPoller(t, seen, uids, nil, gate, releve, store, consumer)
	if queue.RetenueBoutRelève(p2, ctx, ws, box) {
		releve.SyncBox(ctx, ws, box)
	}
	queue.RetenueBoutTempsPasse()
	require.Contains(t, mustAwaiting(t, store), "box-1", "un lot partiel ne rattrape pas la boîte")
	require.False(t, queue.RetenueBoutPre(w, ws, entA), "la boîte est relue, mais pas rattrapée : Ana reste retenue")
	require.False(t, queue.RetenueBoutPre(w, ws, entB), "la boîte est relue, mais pas rattrapée : Bo reste retenue")

	// 4) Redémarrage entre la relecture et le rattrapage : nouveau poller, nouveau worker, cache vidé. L'attente est en base, elle survit.
	w2, exits2 := queue.RetenueBoutWorker(t, queueRepo, autos, history, reply)
	require.Contains(t, mustAwaiting(t, store), "box-1", "l'attente survit au redémarrage")
	require.False(t, queue.RetenueBoutPre(w2, ws, entB), "après redémarrage, Bo reste retenue")
	p3 := queue.RetenueBoutPoller(t, seen, uids, nil, gate, releve, store, consumer)
	if queue.RetenueBoutRelève(p3, ctx, ws, box) {
		releve.SyncBox(ctx, ws, box)
	}
	queue.RetenueBoutTempsPasse()

	// 5) Rattrapage fait : l'attente est levée. Ana, qui a répondu pendant la panne, est écartée ; Bo part une fois.
	require.NotContains(t, mustAwaiting(t, store), "box-1", "le rattrapage lève l'attente")
	require.True(t, queue.RetenueBoutPre(w2, ws, entA), "Ana passe l'étape Pre")
	require.False(t, queue.RetenueBoutAutorise(w2, ws, entA), "Ana a répondu : la garde finale l'écarte")
	_, _, present := bEtat(t, db, "q-a")
	assert.False(t, present, "la relance d'Ana est retirée de la file")
	assert.Contains(t, exits2(), "ana@example.com")

	require.True(t, queue.RetenueBoutPre(w2, ws, entB), "Bo passe l'étape Pre, libérée")
	require.True(t, queue.RetenueBoutAutorise(w2, ws, entB), "Bo n'a pas répondu : sa relance part une fois")
	_, attemptsB, presentB := bEtat(t, db, "q-b")
	assert.True(t, presentB, "la relance de Bo reste en file jusqu'à l'envoi")
	assert.Zero(t, attemptsB)
}

func mustAwaiting(t *testing.T, store domain.VeridianBoxCatchUpStore) map[string]time.Time {
	t.Helper()
	got, err := store.BoxesAwaitingCatchUp(context.Background(), bWS)
	require.NoError(t, err)
	return got
}

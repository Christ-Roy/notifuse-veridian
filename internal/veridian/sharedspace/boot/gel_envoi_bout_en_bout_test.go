package boot_test

// Fiche 128, point 1 : le VRAI worker envoie, sur la vraie base partagée, pendant qu'un gel en deux temps est posé.
// SMTP de 8 s, plus long que la grâce de la vidange : sans l'attente de la file, la phase « gel » serait posée pendant
// l'envoi et le marquage (ou l'historique) serait refusé. Attendu : un seul mail, ligne marquée, historique écrit,
// automation prévenue une fois, gel finalement posé en phase « gel ».
// LIMITE : le gel est demandé avec le superutilisateur du banc (m.admin), pas avec le propriétaire de production ; les
// essais de sharedmove couvrent le propriétaire sans superutilisateur.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service/queue"
	"github.com/Notifuse/notifuse/internal/veridian/sharedmove"
	"github.com/Notifuse/notifuse/internal/veridian/suppression"
)

// transportLent : un SMTP qui met `duree` à répondre. Signale son début une fois, puis compte l'envoi comme un transport normal.
type transportLent struct {
	fauxTransport
	debut chan struct{}
	duree time.Duration
	once  sync.Once
}

func (f *transportLent) SendEmail(ctx context.Context, r domain.SendEmailProviderRequest, marketing bool) error {
	f.once.Do(func() { close(f.debut) })
	time.Sleep(f.duree)
	return f.fauxTransport.SendEmail(ctx, r, marketing)
}

func TestGelEnvoiEnVol_BoutEnBout(t *testing.T) {
	m := monter(t)
	ctx := context.Background()
	const ws = "gel-bout"
	require.NoError(t, m.espace.Create(ctx, &domain.Workspace{ID: ws, Name: ws,
		Settings: domain.WorkspaceSettings{Timezone: "UTC", SecretKey: "secret"},
		Integrations: []domain.Integration{{ID: "smtp", Name: "Profil", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 6000, SMTP: &domain.SMTPSettings{Host: "smtp.exemple.fr", Port: 587, UseTLS: true},
			VeridianProviderClassRates: map[string]float64{"corporate_selfhost": 6000},
			Senders:                    []domain.EmailSender{domain.NewEmailSender("envoi@exemple.fr", "Envoi")}}}}}))
	semer(t, m, ws) // une ligne « envoi » due, sans réponse de confiance qui bloquerait la séquence
	db, err := m.espace.GetConnection(ctx, ws)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE automations SET list_id = 'prospects' WHERE id = 'sequence'`)
	require.NoError(t, err)

	var avant int
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM message_history WHERE workspace_id = $1 AND contact_email = $2`, ws, communMail).Scan(&avant))

	transport := &transportLent{debut: make(chan struct{}), duree: 8 * time.Second}
	cfg := queue.DefaultWorkerConfig()
	cfg.PollInterval = 20 * time.Millisecond
	w := queue.NewEmailQueueWorker(repository.NewEmailQueueRepository(m.espace), m.espace, transport,
		repository.NewMessageHistoryRepository(m.espace), cfg, nouveauJournal())
	w.SetVeridianMXClassifier(domain.NewVeridianMXClassifier(resolveurMXFixe{}))
	w.SetAutomationSendGuard(repository.NewAutomationRepository(m.espace, nil, 0),
		repository.NewContactListRepository(m.espace), repository.NewVeridianContactReplyRepository(m.espace))
	queue.SetVeridianSuppressionChecker(suppression.Checker{WS: m.espace})
	t.Cleanup(func() { queue.SetVeridianSuppressionChecker(nil) })
	var mu sync.Mutex
	var prevenus int
	w.SetCallbacks(func(string, domain.EmailQueueSourceType, string, string, string) {
		mu.Lock()
		prevenus++
		mu.Unlock()
	}, nil)

	wctx, arret := context.WithCancel(context.Background())
	defer arret()
	require.NoError(t, w.Start(wctx))
	defer w.Stop()

	select {
	case <-transport.debut:
	case <-time.After(30 * time.Second):
		t.Fatal("le worker n'a pas commencé l'envoi")
	}

	// Gel demandé pendant le SMTP de 8 s : la vidange attend la fin de l'envoi, puis la grâce, puis la phase « gel ».
	bmax, annuler := context.WithTimeout(ctx, 90*time.Second)
	defer annuler()
	require.NoError(t, sharedmove.PoserGelShared(bmax, m.admin, ws, "outil-bout"), "le gel attend l'envoi en vol")

	// Le worker finit son envoi (marquage, historique, automation) pendant la vidange : on attend qu'il soit au repos.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var reste int
		require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM email_queue WHERE workspace_id = $1 AND id = 'envoi'`, ws).Scan(&reste))
		if reste == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)

	require.Equal(t, 1, transport.fauxTransport.compte(), "le mail part une fois")
	var reste int
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM email_queue WHERE workspace_id = $1 AND id = 'envoi'`, ws).Scan(&reste))
	require.Zero(t, reste, "la ligne est marquée envoyée (supprimée)")
	var apres int
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM message_history WHERE workspace_id = $1 AND contact_email = $2`, ws, communMail).Scan(&apres))
	require.Greater(t, apres, avant, "l'historique de l'envoi est écrit pendant la vidange")
	mu.Lock()
	require.Equal(t, 1, prevenus, "l'automation est prévenue une fois")
	mu.Unlock()
	var phase string
	require.NoError(t, m.admin.QueryRow(`SELECT phase FROM veridian_espace_gel WHERE workspace_id = $1`, ws).Scan(&phase))
	require.Equal(t, "gel", phase, "le gel finit posé en phase gel")
	require.NoError(t, sharedmove.LeverGelShared(ctx, m.admin, ws))
}

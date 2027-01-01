package boot_test

// Fiche 131, parcours réel : une personne opposée ne reçoit ni séquence ni campagne, par le vrai worker de file, sur la
// vraie base d'espace. Un espace et une seule entrée par cas : chaque verdict reste lisible, sans jeton partagé.
// Témoin : sans opposition, l'entrée part. Contre-épreuve : garde retirée, elle part aussi.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service/queue"
	"github.com/Notifuse/notifuse/internal/veridian/opposition"
	"github.com/Notifuse/notifuse/internal/veridian/suppression"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// fauxTransport compte les envois qui sortiraient réellement. Aucun réseau.
type fauxTransport struct {
	mu     sync.Mutex
	appels int
}

func (f *fauxTransport) compte() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.appels
}
func (f *fauxTransport) SendEmail(context.Context, domain.SendEmailProviderRequest, bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appels++
	return nil
}
func (f *fauxTransport) SendEmailForTemplate(context.Context, domain.SendEmailRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appels++
	return nil
}
func (f *fauxTransport) TestEmailProvider(context.Context, string, domain.EmailProvider, string) error {
	return nil
}
func (f *fauxTransport) TestEmailProviderByIntegrationID(context.Context, string, string, string) error {
	return nil
}
func (f *fauxTransport) VisitLink(context.Context, string, string) error { return nil }
func (f *fauxTransport) OpenEmail(context.Context, string, string) error { return nil }

// resolveurMXFixe : tout domaine a un MX. Évite le réseau : le pré-filtre DNS ne rejette plus exemple.fr.
type resolveurMXFixe struct{}

func (resolveurMXFixe) LookupMXHosts(context.Context, string) ([]string, error) {
	return []string{"mx.exemple.invalid"}, nil
}

// journal enregistre les champs et le message de chaque ligne, pour lire le motif d'écart (« reason »).
type journal struct {
	mu     *sync.Mutex
	lignes *[]map[string]interface{}
	msgs   *[]string
	champs map[string]interface{}
}

func nouveauJournal() journal {
	return journal{mu: &sync.Mutex{}, lignes: &[]map[string]interface{}{}, msgs: &[]string{}, champs: map[string]interface{}{}}
}

func (j journal) enregistre(msg string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	l := map[string]interface{}{}
	for k, v := range j.champs {
		l[k] = v
	}
	*j.lignes = append(*j.lignes, l)
	*j.msgs = append(*j.msgs, msg)
}
func (j journal) Debug(string)     {}
func (j journal) Info(msg string)  { j.enregistre(msg) }
func (j journal) Warn(msg string)  { j.enregistre(msg) }
func (j journal) Error(msg string) { j.enregistre(msg) }
func (j journal) Fatal(string)     {}
func (j journal) WithField(k string, v interface{}) logger.Logger {
	return j.WithFields(map[string]interface{}{k: v})
}
func (j journal) WithFields(f map[string]interface{}) logger.Logger {
	c := map[string]interface{}{}
	for k, v := range j.champs {
		c[k] = v
	}
	for k, v := range f {
		c[k] = v
	}
	return journal{mu: j.mu, lignes: j.lignes, msgs: j.msgs, champs: c}
}

// motifs compte les lignes du journal dont reason = r.
func (j journal) motifs(r string) int {
	j.mu.Lock()
	defer j.mu.Unlock()
	n := 0
	for _, l := range *j.lignes {
		if l["reason"] == r {
			n++
		}
	}
	return n
}

var _ logger.Logger = journal{}

// parcoursFile joue la file réelle pour UNE entrée, « sequence » ou « campagne », à la même personne.
// opposee : une opposition active est posée avant. garde : la garde d'opposition est branchée ou non.
// Rend le nombre d'envois sortis et le nombre d'écartés pour contact_opposed.
func parcoursFile(t *testing.T, sujet string, opposee, garde bool) (envois, motifs int) {
	t.Helper()
	m := monter(t)
	const ws = "opposition"
	ctx := context.Background()
	// Même création que deuxJumeaux, avec le débit de classe large posé sur le profil (réglage normal, fiche 03) :
	// le jeton de la classe ne bloque plus l'entrée testée.
	require.NoError(t, m.espace.Create(ctx, &domain.Workspace{ID: ws, Name: ws,
		Settings: domain.WorkspaceSettings{Timezone: "UTC", SecretKey: "secret"},
		Integrations: []domain.Integration{{ID: "smtp", Name: "Profil", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 6000, SMTP: &domain.SMTPSettings{Host: "smtp.exemple.fr", Port: 587, UseTLS: true},
			VeridianProviderClassRates: map[string]float64{"corporate_selfhost": 6000},
			Senders:                    []domain.EmailSender{domain.NewEmailSender("envoi@exemple.fr", "Envoi")}}}}}))
	semer(t, m, ws)
	espace := m.espace
	db, err := espace.GetConnection(ctx, ws)
	require.NoError(t, err)
	// La séquence de semer n'a pas de liste : le dépôt d'automation la lit en texte. Elle vise la liste des prospects.
	_, err = db.ExecContext(ctx, `UPDATE automations SET list_id = 'prospects' WHERE id = 'sequence'`)
	require.NoError(t, err)

	switch sujet {
	case "sequence":
	case "campagne":
		// Un seul cas par espace : on retire la séquence de semer et on met la campagne à sa place.
		_, err := db.ExecContext(ctx, `DELETE FROM email_queue WHERE id = 'envoi'`)
		require.NoError(t, err)
		require.NoError(t, repository.NewEmailQueueRepository(espace).Enqueue(ctx, ws, []*domain.EmailQueueEntry{{
			ID: "campagne", Status: domain.EmailQueueStatusPending, SourceType: domain.EmailQueueSourceBroadcast, SourceID: "campagne-1",
			IntegrationID: "smtp", ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: communMail, MessageID: ws + "-campagne",
			TemplateID: "modele", MaxAttempts: 3, Payload: domain.EmailQueuePayload{ListID: "prospects"},
		}}))
	case "manuel":
		// Mail écrit à la main : même file, source « mail », priorité transactionnelle. Les gardes de séquence et de
		// campagne ne le visent pas : il passe malgré une opposition (choix à valider par Robert, voir le rapport).
		_, err := db.ExecContext(ctx, `DELETE FROM email_queue WHERE id = 'envoi'`)
		require.NoError(t, err)
		require.NoError(t, repository.NewEmailQueueRepository(espace).Enqueue(ctx, ws, []*domain.EmailQueueEntry{{
			ID: "manuel", Status: domain.EmailQueueStatusPending, Priority: domain.EmailQueuePriorityTransactional,
			SourceType: domain.EmailQueueSourceMail, SourceID: "acteur-1",
			IntegrationID: "smtp", ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: communMail, MessageID: ws + "-manuel",
			TemplateID: "modele", MaxAttempts: 3,
		}}))
	default:
		t.Fatalf("sujet inconnu %q", sujet)
	}

	if opposee {
		posee, err := opposition.Record(ctx, db, communMail, "recu", opposition.MotifNePlusEcrire, "phrase-chiffree", time.Now())
		require.NoError(t, err)
		require.True(t, posee)
	}

	transport := &fauxTransport{}
	jr := nouveauJournal()
	cfg := queue.DefaultWorkerConfig()
	cfg.PollInterval = 20 * time.Millisecond
	w := queue.NewEmailQueueWorker(repository.NewEmailQueueRepository(espace), espace, transport,
		repository.NewMessageHistoryRepository(espace), cfg, jr)
	// Le pré-filtre DNS interrogerait le réseau : un résolveur fixe répond « un MX existe ». La garde reste la vraie.
	w.SetVeridianMXClassifier(domain.NewVeridianMXClassifier(resolveurMXFixe{}))
	w.SetAutomationSendGuard(repository.NewAutomationRepository(espace, nil, 0),
		repository.NewContactListRepository(espace), repository.NewVeridianContactReplyRepository(espace))
	if garde {
		queue.SetVeridianSuppressionChecker(suppression.Checker{WS: espace})
	} else {
		queue.SetVeridianSuppressionChecker(nil)
	}
	t.Cleanup(func() { queue.SetVeridianSuppressionChecker(nil) })

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	require.NoError(t, w.Start(runCtx))
	defer w.Stop()

	// Attend le verdict de l'entrée : partie, ou écartée par la garde. Délai : 30 s.
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if garde && opposee && jr.motifs("contact_opposed") >= 1 {
			break
		}
		if transport.compte() >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Diagnostic : l'état réel de la file, et le journal, à chaque verdict (lisibles si un cas échoue).
	rows, err := db.QueryContext(ctx, `SELECT id, status, attempts, last_error, defer_reason, defer_detail, next_retry_at FROM email_queue ORDER BY id`)
	require.NoError(t, err)
	for rows.Next() {
		var id, status string
		var attempts int
		var lastErr, deferReason, deferDetail *string
		var nextRetry *time.Time
		require.NoError(t, rows.Scan(&id, &status, &attempts, &lastErr, &deferReason, &deferDetail, &nextRetry))
		t.Logf("DIAG file : %s status=%s attempts=%d last_error=%v defer_reason=%v defer_detail=%v next_retry_at=%v",
			id, status, attempts, deref(lastErr), deref(deferReason), deref(deferDetail), nextRetry)
	}
	require.NoError(t, rows.Close())
	jr.mu.Lock()
	for i, msg := range *jr.msgs {
		t.Logf("DIAG journal %d : %s %v", i, msg, (*jr.lignes)[i])
	}
	jr.mu.Unlock()
	return transport.compte(), jr.motifs("contact_opposed")
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Témoins : sans opposition, la séquence et la campagne partent (sinon zéro ne prouve rien).
func TestParcoursFile_TemoinSequence(t *testing.T) {
	envois, _ := parcoursFile(t, "sequence", false, true)
	require.Equal(t, 1, envois, "témoin : sans opposition, la séquence doit partir")
}

func TestParcoursFile_TemoinCampagne(t *testing.T) {
	envois, _ := parcoursFile(t, "campagne", false, true)
	require.Equal(t, 1, envois, "témoin : sans opposition, la campagne doit partir")
}

// Opposition, garde branchée : zéro envoi, et l'entrée est écartée pour contact_opposed.
func TestParcoursFile_OppositionBloqueLaSequence(t *testing.T) {
	envois, motifs := parcoursFile(t, "sequence", true, true)
	require.Equal(t, 0, envois, "opposée : la séquence ne doit pas partir")
	require.Equal(t, 1, motifs, "la séquence doit être écartée pour contact_opposed")
}

func TestParcoursFile_OppositionBloqueLaCampagne(t *testing.T) {
	envois, motifs := parcoursFile(t, "campagne", true, true)
	require.Equal(t, 0, envois, "opposée : la campagne ne doit pas partir")
	require.Equal(t, 1, motifs, "la campagne doit être écartée pour contact_opposed")
}

// Contre-épreuve (fiche 132) : même opposition, garde de suppression retirée. Le prédicat Bloque inclut l'opposition :
// la séquence reste bloquée (défense en profondeur), et le motif est « contact_replied » puisque la garde ne répond
// plus « opposed ». La contre-épreuve d'isolement de la garde seule n'existe donc plus ; voir la fiche 132.
func TestParcoursFile_ContreEpreuveGardeRetireeLOppositionBloqueQuandMeme(t *testing.T) {
	envois, motifs := parcoursFile(t, "sequence", true, false)
	require.Equal(t, 0, envois, "garde retirée mais opposée : le prédicat bloque toujours")
	require.Equal(t, 0, motifs, "sans garde de suppression, le motif n'est pas « contact_opposed »")
}

// Mail manuel : passe malgré une opposition posée (les gardes commerciales ne le visent pas).
func TestParcoursFile_MailManuelPasseMalgreOpposition(t *testing.T) {
	envois, motifs := parcoursFile(t, "manuel", true, true)
	require.Equal(t, 1, envois, "mail manuel : la file le fait partir malgré l'opposition")
	require.Equal(t, 0, motifs, "aucune entrée commerciale n'est écartée pour contact_opposed")
}

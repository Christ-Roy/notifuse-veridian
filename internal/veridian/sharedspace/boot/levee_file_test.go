package boot_test

// Fiche 132, parcours réel « Recontacter » : le prédicat d'arrêt et la levée, par le vrai worker de file, sur la vraie
// base d'espace. Un espace par cas. Une levée ne vaut que pour la réponse qu'elle a vue ; une opposition passe avant.

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service/queue"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/module"
	"github.com/Notifuse/notifuse/internal/veridian/opposition"
	"github.com/Notifuse/notifuse/internal/veridian/recontact"
	"github.com/Notifuse/notifuse/internal/veridian/replystop"
	"github.com/Notifuse/notifuse/internal/veridian/suppression"
)

// espaceAvecReponse monte un monde et un espace dont la personne commune a répondu il y a deux heures.
func espaceAvecReponse(t *testing.T, ws string) (*monde, *sql.DB) {
	t.Helper()
	return espaceAvecReponseFuseau(t, ws, "UTC")
}

// espaceAvecReponseFuseau : comme espaceAvecReponse, dans le fuseau donné (le jour de la liste en dépend).
func espaceAvecReponseFuseau(t *testing.T, ws, fuseau string) (*monde, *sql.DB) {
	t.Helper()
	m := monter(t)
	return m, espaceDansMonde(t, m, ws, fuseau)
}

// espaceDansMonde ajoute un espace à un monde déjà monté (monter n'est appelé qu'une fois par test : chaque appel
// réinitialise le gestionnaire de connexions partagé). Un espace porte une personne, une séquence en file et une réponse
// de confiance rangée il y a deux heures.
func espaceDansMonde(t *testing.T, m *monde, ws, fuseau string) *sql.DB {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, m.espace.Create(ctx, &domain.Workspace{ID: ws, Name: ws,
		Settings: domain.WorkspaceSettings{Timezone: fuseau, SecretKey: "secret"},
		Integrations: []domain.Integration{{ID: "smtp", Name: "Profil", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 6000, SMTP: &domain.SMTPSettings{Host: "smtp.exemple.fr", Port: 587, UseTLS: true},
			VeridianProviderClassRates: map[string]float64{"corporate_selfhost": 6000},
			Senders:                    []domain.EmailSender{domain.NewEmailSender("envoi@exemple.fr", "Envoi")}}}}}))
	semer(t, m, ws)
	db, err := m.espace.GetConnection(ctx, ws)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE automations SET list_id = 'prospects' WHERE id = 'sequence'`)
	require.NoError(t, err)
	// La réponse de semer devient une réponse de confiance, reçue il y a deux heures, et rangée dans le signal.
	il := time.Now().UTC().Add(-2 * time.Hour)
	_, err = db.ExecContext(ctx, `UPDATE veridian_mail_message SET link = '{"match_type":"message_id"}', received_at = $1 WHERE id = 'recu'`, il)
	require.NoError(t, err)
	require.NoError(t, repository.NewVeridianContactReplyRepository(m.espace).MarkReplied(ctx, ws, &domain.VeridianContactReply{
		ContactEmail: communMail, RepliedAt: il, MatchType: domain.VeridianReplyMatchMessageID, ReplyType: domain.VeridianReplyTypeHuman}))
	return db
}

// nouvelleReponse ajoute une réponse humaine de confiance, reçue à l'heure `quand` (même chemin que semer).
func nouvelleReponse(t *testing.T, m *monde, ws, id string, quand time.Time) {
	t.Helper()
	_, err := module.NewStore(m.espace).InsertInbound(context.Background(), &mailbox.Message{ID: id, WorkspaceID: ws, Direction: mailbox.DirectionIn,
		Kind: mailbox.KindReplyHuman, MessageID: "<" + id + "@exemple.fr>", ThreadID: "fil-2", ContactEmail: communMail, From: communMail,
		Subject: "Suite", OccurredAt: quand})
	require.NoError(t, err)
	db, err := m.espace.GetConnection(context.Background(), ws)
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(), `UPDATE veridian_mail_message SET link = '{"match_type":"message_id"}', received_at = $2 WHERE id = $1`, id, quand)
	require.NoError(t, err)
}

// envoyer fait tourner le vrai worker jusqu'au verdict de la séquence. Rend les envois sortis et le motif d'écart.
func envoyer(t *testing.T, m *monde, ws string, garde bool) (envois int, motif string) {
	t.Helper()
	jr := nouveauJournal()
	transport := &fauxTransport{}
	cfg := queue.DefaultWorkerConfig()
	cfg.PollInterval = 20 * time.Millisecond
	espace := m.espace
	w := queue.NewEmailQueueWorker(repository.NewEmailQueueRepository(espace), espace, transport,
		repository.NewMessageHistoryRepository(espace), cfg, jr)
	w.SetVeridianMXClassifier(domain.NewVeridianMXClassifier(resolveurMXFixe{}))
	w.SetAutomationSendGuard(repository.NewAutomationRepository(espace, nil, 0),
		repository.NewContactListRepository(espace), repository.NewVeridianContactReplyRepository(espace))
	if garde {
		queue.SetVeridianSuppressionChecker(suppression.Checker{WS: espace})
	} else {
		queue.SetVeridianSuppressionChecker(nil)
	}
	t.Cleanup(func() { queue.SetVeridianSuppressionChecker(nil) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, w.Start(ctx))
	defer w.Stop()
	db, err := espace.GetConnection(context.Background(), ws)
	require.NoError(t, err)
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if transport.compte() >= 1 {
			break
		}
		var reste int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_queue WHERE id = 'envoi'`).Scan(&reste))
		if reste == 0 {
			break // écartée (ligne supprimée par la garde) ou partie
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	motif = ""
	jr.mu.Lock()
	for _, l := range *jr.lignes {
		if r, ok := l["reason"].(string); ok && r != "" {
			motif = r
		}
	}
	jr.mu.Unlock()
	return transport.compte(), motif
}

// Témoin : la réponse de confiance bloque la séquence (sans levée).
func TestLevee_SansLeveeLaSequenceEstBloquee(t *testing.T) {
	m, _ := espaceAvecReponse(t, "levee-a")
	envois, motif := envoyer(t, m, "levee-a", true)
	require.Equal(t, 0, envois, "réponse sans levée : la séquence ne part pas")
	require.Equal(t, "contact_replied", motif)
}

// Levée puis envoi : la séquence part.
func TestLevee_LeveePuisSequencePart(t *testing.T) {
	m, db := espaceAvecReponse(t, "levee-b")
	require.NoError(t, recontact.Lever(context.Background(), db, communMail, "admin@exemple.test", "personne", time.Now()))
	envois, _ := envoyer(t, m, "levee-b", true)
	require.Equal(t, 1, envois, "après levée : la séquence doit partir")
}

// Levée puis nouvelle réponse : plus rien ne part, sans aucune action.
func TestLevee_NouvelleReponseBloqueDeNouveau(t *testing.T) {
	m, db := espaceAvecReponse(t, "levee-c")
	require.NoError(t, recontact.Lever(context.Background(), db, communMail, "admin@exemple.test", "personne", time.Now()))
	nouvelleReponse(t, m, "levee-c", "recu-2", time.Now().UTC().Add(-time.Minute))
	envois, motif := envoyer(t, m, "levee-c", true)
	require.Equal(t, 0, envois, "nouvelle réponse après levée : rien ne part")
	require.Equal(t, "contact_replied", motif)
}

// Levée refusée pour une personne opposée : la levée ne pose rien, la séquence reste bloquée.
func TestLevee_OppositionPasseAvant(t *testing.T) {
	m, db := espaceAvecReponse(t, "levee-d")
	ctx := context.Background()
	posee, err := opposition.Record(ctx, db, communMail, "recu", opposition.MotifNePlusEcrire, "phrase", time.Now())
	require.NoError(t, err)
	require.True(t, posee)
	err = recontact.Lever(ctx, db, communMail, "admin@exemple.test", "personne", time.Now())
	require.ErrorIs(t, err, recontact.ErrOpposee, "une personne opposée ne se lève pas")
	envois, _ := envoyer(t, m, "levee-d", true)
	require.Equal(t, 0, envois, "opposée : rien ne part, levée ou pas")
}

// Pas de réponse enregistrée : levée refusée (code pas_de_reponse).
func TestLevee_SansReponseRefusee(t *testing.T) {
	_, db := espaceAvecReponse(t, "levee-e")
	_, err := db.Exec(`DELETE FROM veridian_contact_reply WHERE contact_email = $1`, communMail)
	require.NoError(t, err)
	err = recontact.Lever(context.Background(), db, communMail, "admin@exemple.test", "personne", time.Now())
	require.ErrorIs(t, err, recontact.ErrPasDeReponse)
}

// Levée d'une personne : l'autre reste bloquée ; replystop ne repose pas la réponse levée.
func TestLevee_UneLeveeNeLibereQueLaPersonne(t *testing.T) {
	m, db := espaceAvecReponse(t, "levee-f")
	ctx := context.Background()
	autre := "autre@exemple.fr"
	require.NoError(t, repository.NewVeridianContactReplyRepository(m.espace).MarkReplied(ctx, "levee-f", &domain.VeridianContactReply{
		ContactEmail: autre, RepliedAt: time.Now().UTC().Add(-3 * time.Hour), MatchType: domain.VeridianReplyMatchMessageID, ReplyType: domain.VeridianReplyTypeHuman}))
	require.NoError(t, recontact.Lever(ctx, db, communMail, "admin@exemple.test", "personne", time.Now()))

	repo := repository.NewVeridianContactReplyRepository(m.espace)
	libre, err := repo.Bloque(ctx, "levee-f", communMail)
	require.NoError(t, err)
	require.False(t, libre, "la personne levée n'est plus bloquée")
	bloquee, err := repo.Bloque(ctx, "levee-f", autre)
	require.NoError(t, err)
	require.True(t, bloquee, "l'autre personne reste bloquée")

	// replystop : la réponse déjà rangée et levée n'est pas reposée comme nouvelle.
	dues, err := replystop.Due(ctx, db)
	require.NoError(t, err)
	for _, d := range dues {
		require.NotEqual(t, communMail, d.Detection.ContactEmail, "replystop ne doit pas reposer une réponse déjà vue")
	}
}

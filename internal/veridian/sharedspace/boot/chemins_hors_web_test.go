package boot_test

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/module"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
)

// Fuite par les chemins qui ne passent pas par une requête web : file d'envoi, relève des boîtes, séquences, webhooks, exports, campagnes,
// réponses, segments (condition de la parente avant la première naissance en production, 01/01/2027).
//
// Deux espaces portent EXACTEMENT les mêmes identifiants. Chaque chemin agit chez beta avec le vrai dépôt ; il rend ce qui a fui : une ligne
// d'alpha lue, ou une ligne d'alpha changée. Le superutilisateur, qui voit tout, juge.

const communMail = "commun@exemple.fr"

// semer pose dans un espace une donnée de chaque sorte. Seule sa marque (le nom de l'espace) distingue alpha de beta.
func semer(t *testing.T, m *monde, ws string) {
	t.Helper()
	ctx := context.Background()
	contacts, listes, membres := repository.NewContactRepository(m.espace), repository.NewListRepository(m.espace), repository.NewContactListRepository(m.espace)
	require.NoError(t, listes.CreateList(ctx, ws, &domain.List{ID: "prospects", Name: ws}))
	_, err := contacts.UpsertContact(ctx, ws, &domain.Contact{Email: communMail, LastName: &domain.NullableString{String: ws}})
	require.NoError(t, err)
	require.NoError(t, membres.AddContactToList(ctx, ws, &domain.ContactList{Email: communMail, ListID: "prospects", Status: domain.ContactListStatusActive}))

	require.NoError(t, repository.NewEmailQueueRepository(m.espace).Enqueue(ctx, ws, []*domain.EmailQueueEntry{{ID: "envoi", Status: domain.EmailQueueStatusPending,
		SourceType: domain.EmailQueueSourceAutomation, SourceID: "sequence", IntegrationID: "smtp", ProviderKind: domain.EmailProviderKindSMTP,
		ContactEmail: communMail, MessageID: ws, TemplateID: "modele", MaxAttempts: 3}}))

	envoye := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, repository.NewMessageHistoryRepository(m.espace).Create(ctx, ws, "secret", &domain.MessageHistory{ID: "message", ContactEmail: communMail,
		TemplateID: ws, TemplateVersion: 1, Channel: "email", MessageData: domain.MessageData{Data: map[string]interface{}{"espace": ws}}, SentAt: &envoye,
		CreatedAt: envoye, UpdatedAt: envoye}))

	db, err := m.espace.GetConnection(ctx, ws)
	require.NoError(t, err)
	for _, q := range []string{
		`INSERT INTO webhook_subscriptions (id, name, url, secret) VALUES ('hub', $1, 'https://exemple.fr', 'whsec_eA==')`,
		`INSERT INTO webhook_deliveries (id, subscription_id, event_type, payload, status, attempts, max_attempts, next_attempt_at)
			VALUES ('livraison', 'hub', 'contact.created', jsonb_build_object('espace', $1::text), 'pending', 0, 10, now() - interval '1 minute')`,
		`INSERT INTO automations (id, workspace_id, name, status, trigger_config, root_node_id, nodes) VALUES ('sequence', $1::text, $1::text, 'live', '{"event_kind":"contact.created","frequency":"once"}', 'debut', '[]')`,
		`INSERT INTO contact_automations (id, automation_id, contact_email, current_node_id, status, scheduled_at, context)
			VALUES ('inscription', 'sequence', 'commun@exemple.fr', 'debut', 'active', now() - interval '1 minute', jsonb_build_object('espace', $1::text))`,
		`INSERT INTO contact_segment_queue (email, queued_at) SELECT 'commun@exemple.fr', now() - interval '1 hour' WHERE $1::text <> ''
			ON CONFLICT ON CONSTRAINT contact_segment_queue_pkey DO UPDATE SET queued_at = EXCLUDED.queued_at`,
	} {
		_, err := db.ExecContext(ctx, q, ws)
		require.NoError(t, err, q)
	}
	_, err = module.NewStore(m.espace).InsertInbound(ctx, &mailbox.Message{ID: "recu", WorkspaceID: ws, Direction: mailbox.DirectionIn, Kind: mailbox.KindReplyHuman,
		MessageID: "<recu@exemple.fr>", ThreadID: "fil", ContactEmail: communMail, From: communMail, Subject: ws, OccurredAt: time.Now().UTC()})
	require.NoError(t, err)
}

// juge : la valeur chez alpha, lue sans filtre.
func juge(t *testing.T, m *monde, q string) string {
	t.Helper()
	var s string
	require.NoError(t, m.admin.QueryRow(`SELECT COALESCE((`+q+` AND workspace_id = 'alpha')::text, 'ABSENT')`).Scan(&s), q)
	return s
}

type chemin struct {
	nom  string
	agir func(ctx context.Context) []string // ce que beta a lu : la marque de chaque ligne
	etat string                             // ce qui ne doit pas bouger chez alpha
}

func chemins(t *testing.T, m *monde) []chemin {
	file, webhooks := repository.NewEmailQueueRepository(m.espace), repository.NewWebhookDeliveryRepository(m.espace)
	contacts, messages := repository.NewContactRepository(m.espace), repository.NewMessageHistoryRepository(m.espace)
	autos := repository.NewAutomationRepository(m.espace, service.NewAutomationTriggerGenerator(service.NewQueryBuilder()), 0)
	reponses, segments := repository.NewVeridianContactReplyRepository(m.espace), repository.NewContactSegmentQueueRepository(m.espace)
	boite := module.NewStore(m.espace)
	nom := func(c *domain.Contact) string {
		if c == nil || c.LastName == nil {
			return "?"
		}
		return c.LastName.String
	}
	// Protection retirée, un geste peut aussi échouer (deux lignes où une seule est attendue) : c'est une fuite vue, pas un essai cassé.
	vu := func(err error) []string {
		if err != nil {
			return []string{"erreur : " + err.Error()}
		}
		return nil
	}
	return []chemin{
		{"file d'envoi, dépilage", func(ctx context.Context) (out []string) {
			l, err := file.FetchPending(ctx, "beta", 50)
			for _, e := range l {
				out = append(out, e.MessageID)
			}
			return append(out, vu(err)...)
		}, `SELECT status FROM email_queue WHERE id = 'envoi'`},
		{"file d'envoi, prise en charge et envoi", func(ctx context.Context) []string {
			out := vu(file.MarkAsProcessing(ctx, "beta", "envoi"))
			return append(out, vu(file.MarkAsSent(ctx, "beta", "envoi"))...)
		}, `SELECT status FROM email_queue WHERE id = 'envoi'`},
		{"relève, lecture de la boîte", func(ctx context.Context) (out []string) {
			l, _, err := boite.List(ctx, "beta", mailbox.Filter{})
			for _, x := range l {
				out = append(out, x.Subject)
			}
			return append(out, vu(err)...)
		}, `SELECT seq FROM veridian_mail_message WHERE id = 'recu'`},
		{"relève, message traité", func(ctx context.Context) []string {
			oui := true
			return vu(boite.Update(ctx, "beta", "recu", &oui, "beta", nil))
		}, `SELECT COALESCE(handled_by, 'personne') FROM veridian_mail_message WHERE id = 'recu'`},
		{"réponse reçue, puis relance chez l'autre", func(ctx context.Context) []string {
			// beta a reçu une réponse, pas alpha : alpha doit pouvoir continuer.
			out := vu(reponses.MarkReplied(ctx, "beta", &domain.VeridianContactReply{ContactEmail: communMail, RepliedAt: time.Now().UTC(),
				MatchType: domain.VeridianReplyMatchSenderFallback, ReplyType: domain.VeridianReplyTypeHuman}))
			oui, err := reponses.HasReplied(ctx, "alpha", communMail)
			if oui {
				out = append(out, "alpha croit avoir une réponse")
			}
			return append(out, vu(err)...)
		}, `SELECT count(*) FROM veridian_contact_reply WHERE contact_email = 'commun@exemple.fr'`},
		{"séquences, inscriptions dues", func(ctx context.Context) (out []string) {
			l, err := autos.GetScheduledContactAutomations(ctx, "beta", time.Now().UTC(), 50)
			for _, x := range l {
				out = append(out, fmt.Sprint(x.Context["espace"]))
			}
			return append(out, vu(err)...)
		}, `SELECT status FROM contact_automations WHERE id = 'inscription'`},
		{"séquences, passage global", func(ctx context.Context) (out []string) {
			l, err := autos.GetScheduledContactAutomationsGlobal(ctx, time.Now().UTC(), 50)
			for _, x := range l { // chacun rendu sous son espace, une seule fois
				if fmt.Sprint(x.Context["espace"]) != x.WorkspaceID {
					out = append(out, fmt.Sprintf("%v rendu chez %s", x.Context["espace"], x.WorkspaceID))
				}
			}
			if len(l) != 2 {
				out = append(out, fmt.Sprintf("%d inscriptions pour deux espaces", len(l)))
			}
			return append(out, vu(err)...)
		}, `SELECT status FROM contact_automations WHERE id = 'inscription'`},
		{"webhooks, livraisons dues", func(ctx context.Context) (out []string) {
			l, err := webhooks.GetPendingForWorkspace(ctx, "beta", 50)
			for _, x := range l {
				if x.ID == "livraison" {
					out = append(out, fmt.Sprint(x.Payload["espace"]))
				}
			}
			return append(out, vu(err)...)
		}, `SELECT count(*) FROM webhook_deliveries WHERE id = 'livraison'`},
		{"webhooks, livraison faite", func(ctx context.Context) []string {
			return vu(webhooks.MarkDelivered(ctx, "beta", "livraison", 200, "ok"))
		}, `SELECT delivered_at IS NULL FROM webhook_deliveries WHERE id = 'livraison'`},
		{"campagne, destinataires", func(ctx context.Context) (out []string) {
			l, err := contacts.GetContactsForBroadcast(ctx, "beta", domain.AudienceSettings{List: "prospects"}, 50, "")
			for _, x := range l {
				out = append(out, nom(x.Contact))
			}
			return append(out, vu(err)...)
		}, `SELECT last_name FROM contacts WHERE email = 'commun@exemple.fr'`},
		{"export des contacts", func(ctx context.Context) (out []string) {
			r, err := contacts.GetContacts(ctx, &domain.GetContactsRequest{WorkspaceID: "beta", Limit: 50})
			if r != nil {
				for _, x := range r.Contacts {
					out = append(out, nom(x))
				}
			}
			return append(out, vu(err)...)
		}, `SELECT last_name FROM contacts WHERE email = 'commun@exemple.fr'`},
		{"export des messages", func(ctx context.Context) (out []string) {
			l, _, err := messages.ListMessages(ctx, "beta", "secret", domain.MessageListParams{Limit: 50})
			for _, x := range l {
				out = append(out, x.TemplateID)
			}
			return append(out, vu(err)...)
		}, `SELECT template_id FROM message_history WHERE id = 'message'`},
		{"segments, file vidée", func(ctx context.Context) []string {
			return vu(segments.RemoveFromQueue(ctx, "beta", communMail))
		}, `SELECT count(*) FROM contact_segment_queue WHERE email = 'commun@exemple.fr'`},
		{"contact supprimé", func(ctx context.Context) []string {
			return vu(contacts.DeleteContact(ctx, "beta", communMail))
		}, `SELECT last_name FROM contacts WHERE email = 'commun@exemple.fr'`},
	}
}

// parcourir joue chaque chemin et rend, par chemin, ce qui a fui.
func parcourir(t *testing.T, m *monde) map[string][]string {
	t.Helper()
	fuites := map[string][]string{}
	for _, c := range chemins(t, m) {
		avant := juge(t, m, c.etat)
		for _, marque := range c.agir(context.Background()) {
			if marque != "beta" {
				fuites[c.nom] = append(fuites[c.nom], "lu : "+marque)
			}
		}
		if apres := juge(t, m, c.etat); apres != avant {
			fuites[c.nom] = append(fuites[c.nom], "changé chez alpha : "+avant+" → "+apres)
		}
	}
	return fuites
}

func deuxJumeaux(t *testing.T) *monde {
	t.Helper()
	m := monter(t)
	for _, ws := range []string{"alpha", "beta"} {
		require.NoError(t, m.espace.Create(context.Background(), &domain.Workspace{ID: ws, Name: ws,
			Settings: domain.WorkspaceSettings{Timezone: "UTC", SecretKey: "secret"},
			Integrations: []domain.Integration{{ID: "smtp", Name: "Profil", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{
				Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 60, SMTP: &domain.SMTPSettings{Host: "smtp.exemple.fr", Port: 587, UseTLS: true},
				Senders: []domain.EmailSender{domain.NewEmailSender("envoi@exemple.fr", "Envoi")}}}}}))
		semer(t, m, ws)
	}
	return m
}

func TestCheminsHorsWeb_AucuneFuite(t *testing.T) {
	require.Empty(t, parcourir(t, deuxJumeaux(t)))
}

// La même épreuve, protection retirée : CHAQUE chemin doit se trahir, sinon il ne prouve rien au test précédent.
func TestCheminsHorsWeb_ProtectionRetiree_ChaqueCheminSeTrahit(t *testing.T) {
	m := deuxJumeaux(t)
	rows, err := m.admin.Query(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND c.relrowsecurity`)
	require.NoError(t, err)
	var tables []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		tables = append(tables, s)
	}
	require.NoError(t, rows.Err())
	require.GreaterOrEqual(t, len(tables), 50)
	for _, tb := range tables {
		_, err := m.admin.Exec(`ALTER TABLE "` + tb + `" DISABLE ROW LEVEL SECURITY`)
		require.NoError(t, err)
	}
	fuites := parcourir(t, m)
	for _, c := range chemins(t, m) {
		require.NotEmpty(t, fuites[c.nom], "%s : protection retirée, rien n'a été vu", c.nom)
	}
}

// Toute connexion PostgreSQL de l'application passe par une porte connue. Un fichier neuf qui en ouvre une contourne peut-être la protection :
// il fait rougir ce test tant que personne n'a écrit ici pourquoi il en a le droit.
var ouvreurs = map[string]string{
	"internal/database/utils.go":             "bases dédiées et base système : création, migrations",
	"internal/database/veridian_open.go":     "ouvre la base système",
	"internal/database/workspace_lock.go":    "verrou, base système",
	"internal/migrations/manager.go":         "migrations amont des bases dédiées",
	"internal/app/veridian_shared.go":        "propriétaire de la base partagée : schéma et partitions, aucune ligne d'espace sans contexte",
	"internal/http/veridian_dbhealth.go":     "sonde de santé, base système",
	"internal/veridian/tenantdb/shared.go":   "la porte elle-même",
	"pkg/database/veridian_shared.go":        "la porte et le propriétaire",
	"pkg/database/veridian_tenant_pool.go":   "bases dédiées, connexion née avec son espace",
	"pkg/pgdial/pgdial.go":                   "l'ouverture commune",
	"internal/veridian/testpg/system.go":     "outil de test",
	"internal/veridian/folders/foldertest/":  "outil de test",
	"internal/veridian/mailbox/mailboxtest/": "outil de test",
	"internal/database/creer_base.go":        "création d'une base dédiée par le chemin normal (ramener) : base neuve, fermée à PUBLIC",
	"cmd/espace/main.go":                     "outil d'exploitation espace : connexions du propriétaire, de la maintenance et du rôle de déplacement",
}

func TestPortes_TouteConnexionEstConnue(t *testing.T) {
	racine := "../../../.."
	ouvre := regexp.MustCompile(`\b(sql\.Open|sql\.OpenDB|pgdial\.Open|pq\.NewConnector|VeridianSharedOwner)\(`)
	var inconnus []string
	vus := map[string]bool{}
	for _, base := range []string{"internal", "pkg", "cmd"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(racine, base), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil || !ouvre.Match(b) {
				return err
			}
			rel, _ := filepath.Rel(racine, p)
			for k := range ouvreurs {
				if rel == k || (strings.HasSuffix(k, "/") && strings.HasPrefix(rel, k)) {
					vus[k] = true
					return nil
				}
			}
			inconnus = append(inconnus, rel)
			return nil
		}))
	}
	sort.Strings(inconnus)
	require.Empty(t, inconnus, "ouvrent une connexion sans raison écrite ici")
	for k := range ouvreurs {
		require.True(t, vus[k], "%s n'ouvre plus de connexion : retirer sa ligne", k)
	}
}

// Un client qui supprime un profil d'envoi ne fait attendre que lui. L'amont verrouille la table de la file : commune ici, elle arrêterait tous
// les envois de tous les clients pendant ce geste.
func TestSuppressionDUnProfil_NArretePasLesAutres(t *testing.T) {
	m := deuxJumeaux(t)
	unEmpruntParEspace(t)
	verifieSansDouble(t)
	ctx := context.Background()
	file := repository.NewEmailQueueRepository(m.espace)
	_, err := m.admin.Exec(`DELETE FROM email_queue`) // un profil qui a des envois en attente ne se supprime pas
	require.NoError(t, err)
	entree := func(id string) []*domain.EmailQueueEntry {
		return []*domain.EmailQueueEntry{{ID: id, Status: domain.EmailQueueStatusPending, SourceType: domain.EmailQueueSourceAutomation, SourceID: "sequence",
			IntegrationID: "smtp", ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: communMail, MessageID: id, TemplateID: "modele", MaxAttempts: 3}}
	}
	require.NoError(t, file.Enqueue(ctx, "beta", entree("b1")))

	dedans, lacher, fini := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		fini <- file.WithIntegrationQueueIdle(ctx, "alpha", "smtp", func() error { close(dedans); <-lacher; return nil })
	}()
	select {
	case <-dedans:
	case err := <-fini:
		t.Fatalf("la suppression n'a pas commencé : %v", err)
	}
	court, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	require.NoError(t, file.Enqueue(court, "beta", entree("b2")), "beta met en file pendant la suppression chez alpha")
	require.NoError(t, file.MarkAsProcessing(court, "beta", "b1"), "et prend un envoi en charge")
	require.NoError(t, file.MarkAsSent(court, "beta", "b1"))

	// Chez alpha, le verrou tient toujours : sa mise en file attend la fin de la suppression.
	bref, stop2 := context.WithTimeout(ctx, 500*time.Millisecond)
	defer stop2()
	// Double VOULU : l'essai veut voir alpha attendre son propre verrou pendant que sa transaction tient une connexion.
	require.Error(t, file.Enqueue(tenantdb.AutoriseDoubleEmpruntPourEssai(bref), "alpha", entree("a1")), "alpha attend son propre verrou")
	close(lacher)
	require.NoError(t, <-fini)
	require.NoError(t, file.Enqueue(ctx, "alpha", entree("a2")))
}

// Un verrou de table entière arrête tous les clients de la base partagée : chacun est connu, avec sa raison.
func TestVerrousDeTable_TousConnus(t *testing.T) {
	racine := "../../../.."
	verrou := regexp.MustCompile("(?i)`\\s*LOCK (TABLE )?[a-z_]+")
	connus := map[string]string{
		"internal/repository/veridian_queue_lock.go": "bases dédiées seulement ; verrou par espace dans la base partagée",
		"internal/veridian/sharedmove/deplacer.go":   "gel d'une base dédiée : la file (email_queue) seulement, jamais la partagée",
	}
	require.NoError(t, filepath.WalkDir(filepath.Join(racine, "internal"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil || !verrou.Match(b) {
			return err
		}
		rel, _ := filepath.Rel(racine, p)
		require.Contains(t, connus, rel, "verrouille une table entière : qui attend, dans la base partagée ?")
		delete(connus, rel)
		return nil
	}))
	require.Empty(t, connus, "ne verrouillent plus de table : retirer leur ligne")
}

// Classe de défaut (propriétaire sous RLS forcée) : le propriétaire de production lit zéro ligne sans app.workspace_id.
// Toute requête de sharedmove sur le propriétaire passe par avecEspace ou avecProprietaire (espace_tx.go) ; une requête
// directe sur un nom de propriétaire, ailleurs, fait échouer ce test.
func TestSharedmoveNePasteAdminNu(t *testing.T) {
	dir := filepath.Join("../../../..", "internal/veridian/sharedmove")
	nu := regexp.MustCompile(`\b(db|admin|Admin|prop|proprio|owner)\.(Query|QueryContext|QueryRowContext|Exec|ExecContext|Begin|BeginTx|Prepare)\(`)
	var trouves []string
	require.NoError(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, "espace_tx.go") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for n, l := range strings.Split(string(b), "\n") {
			if nu.MatchString(l) {
				trouves = append(trouves, fmt.Sprintf("%s:%d", filepath.Base(p), n+1))
			}
		}
		return nil
	}))
	require.Empty(t, trouves, "requête directe sur le propriétaire hors avecEspace / avecProprietaire")
}

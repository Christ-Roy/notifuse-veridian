package corbeille_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/corbeille"
	"github.com/Notifuse/notifuse/internal/veridian/refus"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/Notifuse/notifuse/pkg/logger"
)

const ws, mail = "ws", "jeanne.martin@exemple.fr"

type espace struct {
	domain.WorkspaceRepository
	db *sql.DB
}

func (e espace) GetConnection(context.Context, string) (*sql.DB, error) { return e.db, nil }

// personne : un membre dont les droits se règlent.
type personne struct {
	domain.AuthService
	droits domain.UserPermissions
}

func (p personne) AuthenticateUserForWorkspace(ctx context.Context, id string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
	if id != ws {
		return ctx, nil, nil, fmt.Errorf("pas membre")
	}
	u := &domain.User{ID: "u", Email: "robert@exemple.fr"}
	return context.WithValue(ctx, domain.WorkspaceUserKey(id), u), u, &domain.UserWorkspace{UserID: "u", WorkspaceID: id, Role: "member", Permissions: p.droits}, nil
}

type banc struct {
	t        *testing.T
	db       *sql.DB
	contacts *service.ContactService
}

func monter(t *testing.T) *banc {
	t.Helper()
	dsn := testpg.DSN(t)
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	nom := fmt.Sprintf("corbeille_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + pq.QuoteIdentifier(nom))
	require.NoError(t, err)
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	u.Path = "/" + nom
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE " + pq.QuoteIdentifier(nom) + " WITH (FORCE)")
		_ = admin.Close()
	})
	require.NoError(t, database.InitializeWorkspaceDatabase(db))
	_, err = veridianmig.Default.ApplyWorkspace(context.Background(), db, ws)
	require.NoError(t, err)
	e := espace{db: db}
	b := &banc{t: t, db: db, contacts: service.NewContactService(repository.NewContactRepository(e), e, personne{droits: domain.FullPermissions},
		repository.NewMessageHistoryRepository(e), repository.NewInboundWebhookEventRepository(e), repository.NewContactListRepository(e),
		repository.NewContactTimelineRepository(e), logger.NewLoggerWithLevel("error"))}
	service.SetVeridianGardienRefus(corbeille.Gardien{Gardien: refus.Gardien{WS: e}})
	t.Cleanup(func() { service.SetVeridianGardienRefus(nil) })
	return b
}

func (b *banc) exec(q string, a ...any) {
	b.t.Helper()
	_, err := b.db.Exec(q, a...)
	require.NoError(b.t, err, q)
}

func (b *banc) nombre(q string, a ...any) (n int) {
	b.t.Helper()
	require.NoError(b.t, b.db.QueryRow(q, a...).Scan(&n), q)
	return n
}

// photo : tout ce que l'espace sait de cette adresse, ligne par ligne.
func (b *banc) photo() map[string]string {
	b.t.Helper()
	out := map[string]string{}
	for table, col := range map[string]string{"contacts": "email", "contact_lists": "email", "contact_segments": "email", "contact_timeline": "email",
		"message_history": "contact_email", "inbound_webhook_events": "recipient_email", "veridian_contact_reply": "contact_email",
		"veridian_contact_opposition": "contact_email", "veridian_contact_levee": "contact_email", "veridian_contact_recontact": "contact_email",
		"veridian_liste_origine": "email"} {
		var s string
		require.NoError(b.t, b.db.QueryRow(`SELECT COALESCE(jsonb_agg(to_jsonb(x) - 'updated_at' ORDER BY to_jsonb(x)::text)::text, '') FROM `+table+` x WHERE `+col+` = $1`, mail).Scan(&s), table)
		out[table] = s
	}
	return out
}

func (b *banc) remplir() {
	for _, q := range []string{
		`INSERT INTO lists (id, name, is_double_optin, is_public) VALUES ('l1','l1',false,false), ('l2','l2',false,false)`,
		`INSERT INTO contacts (email, first_name, last_name, custom_string_1, created_at, updated_at) VALUES ('` + mail + `','Jeanne','Martin','Blog',NOW() - interval '90 days',NOW())`,
		`INSERT INTO contact_lists (email, list_id, status) VALUES ('` + mail + `','l1','active'), ('` + mail + `','l2','unsubscribed')`,
		`INSERT INTO veridian_liste_origine (email, list_id, app, reference) VALUES ('` + mail + `','l1','prospection','123456789')`,
		`INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, sent_at) VALUES ('m1','` + mail + `','t',1,'email','{}',NOW())`,
		`INSERT INTO veridian_contact_reply (contact_email, match_type, reply_type) VALUES ('` + mail + `','message_id','human')`,
		`INSERT INTO email_queue (id, status, source_type, source_id, integration_id, provider_kind, contact_email, message_id, template_id, payload) VALUES
			(gen_random_uuid()::text,'pending','automation','a','i','smtp','` + mail + `','m2','t','{}')`,
	} {
		b.exec(q)
	}
}

func TestCorbeille_ContactRenduTelQuel(t *testing.T) {
	ctx := context.Background()
	b := monter(t)
	b.remplir()
	avant := b.photo()
	require.Contains(t, avant["contact_timeline"], "list.subscribed", "le témoin : l'historique n'est pas vide")
	require.NoError(t, b.contacts.DeleteContact(ctx, ws, mail))
	for table, lignes := range b.photo() {
		require.Empty(t, lignes, "%s garde le contact supprimé", table)
	}
	l, err := corbeille.Liste(ctx, b.db, corbeille.Contact, "martin", 0)
	require.NoError(t, err)
	require.Len(t, l, 1)
	require.Equal(t, "Jeanne Martin", l[0].Titre)
	require.Equal(t, "robert@exemple.fr", l[0].SupprimePar)
	require.Greater(t, time.Until(l[0].GardeAuMoins), 29*24*time.Hour)

	lignesAvant, fileAvant := b.nombre(`SELECT count(*) FROM contact_timeline`), b.nombre(`SELECT count(*) FROM email_queue`)
	_, err = corbeille.Restaurer(ctx, b.db, l[0].ID, "robert@exemple.fr")
	require.NoError(t, err)
	require.Equal(t, avant, b.photo())
	require.Equal(t, lignesAvant, b.nombre(`SELECT count(*) FROM contact_timeline`), "aucune ligne ajoutée à la chronologie : aucune séquence ne démarre")
	require.Equal(t, fileAvant, b.nombre(`SELECT count(*) FROM email_queue`), "aucun mail remis en file")
	require.Zero(t, b.nombre(`SELECT count(*) FROM veridian_refus`), "la fiche porte de nouveau ses refus")
	require.Zero(t, b.nombre(`SELECT count(*) FROM veridian_corbeille WHERE contenu <> '{}'`), "la corbeille ne garde pas de double")
	_, err = corbeille.Restaurer(ctx, b.db, l[0].ID, "")
	require.ErrorIs(t, err, corbeille.ErrDejaRestauree)

	// Le silence ne dure que la transaction : la suite s'inscrit normalement.
	b.exec(`UPDATE contact_lists SET status = 'active' WHERE email = $1 AND list_id = 'l2'`, mail)
	require.Equal(t, lignesAvant+1, b.nombre(`SELECT count(*) FROM contact_timeline`))
}

// Supprimée, réimportée, elle se plaint, puis est supprimée de nouveau. Restaurer la PREMIÈRE suppression n'efface pas la plainte.
func TestCorbeille_RestaurerNEffacePasUnRefusPlusRecent(t *testing.T) {
	ctx := context.Background()
	b := monter(t)
	b.remplir()
	require.NoError(t, b.contacts.DeleteContact(ctx, ws, mail))
	premiere, err := corbeille.Liste(ctx, b.db, corbeille.Contact, "", 0)
	require.NoError(t, err)
	b.exec(`INSERT INTO contacts (email) VALUES ($1)`, mail)
	b.exec(`INSERT INTO contact_lists (email, list_id, status) VALUES ($1, 'l1', 'complained')`, mail)
	require.NoError(t, b.contacts.DeleteContact(ctx, ws, mail))
	_, err = corbeille.Restaurer(ctx, b.db, premiere[0].ID, "")
	require.NoError(t, err)
	require.Equal(t, 1, b.nombre(`SELECT count(*) FROM veridian_refus WHERE motif = 'plainte'`))
	require.Equal(t, 1, b.nombre(`SELECT count(*) FROM contact_lists WHERE email = $1 AND list_id = 'l1' AND status = 'complained'`, mail))
}

// Recréée entre-temps : sa fiche d'aujourd'hui fait foi.
func TestCorbeille_RestaurerNEcrasePasUneFicheRecreee(t *testing.T) {
	ctx := context.Background()
	b := monter(t)
	b.remplir()
	require.NoError(t, b.contacts.DeleteContact(ctx, ws, mail))
	b.exec(`INSERT INTO contacts (email, first_name) VALUES ($1, 'Nouvelle')`, mail)
	l, err := corbeille.Liste(ctx, b.db, corbeille.Contact, "", 0)
	require.NoError(t, err)
	_, err = corbeille.Restaurer(ctx, b.db, l[0].ID, "")
	require.NoError(t, err)
	require.Equal(t, 1, b.nombre(`SELECT count(*) FROM contacts WHERE email = $1 AND first_name = 'Nouvelle'`, mail))
}

func TestCorbeille_Vider(t *testing.T) {
	ctx := context.Background()
	b := monter(t)
	b.remplir()
	require.NoError(t, b.contacts.DeleteContact(ctx, ws, mail))
	l, err := corbeille.Liste(ctx, b.db, corbeille.Contact, "", 0)
	require.NoError(t, err)
	require.NoError(t, corbeille.Vider(ctx, b.db, l[0].ID))
	require.Zero(t, b.nombre(`SELECT count(*) FROM veridian_corbeille`))
	require.Zero(t, b.nombre(`SELECT count(*) FROM contact_timeline WHERE email LIKE 'corbeille:%'`))
	require.NotZero(t, b.nombre(`SELECT count(*) FROM veridian_refus`), "les refus, eux, restent")
	require.ErrorIs(t, corbeille.Vider(ctx, b.db, l[0].ID), corbeille.ErrIntrouvable)
}

func TestCorbeille_CampagneNeRepartPas(t *testing.T) {
	ctx := context.Background()
	b := monter(t)
	for statut, attendu := range map[string]string{"draft": "draft", "scheduled": "draft", "paused": "cancelled", "processed": "processed", "cancelled": "cancelled"} {
		var debut any
		if statut == "paused" || statut == "processed" {
			debut = time.Now()
		}
		b.exec(`INSERT INTO broadcasts (id, workspace_id, name, status, audience, schedule, test_settings, created_at, updated_at, started_at)
			VALUES ($1, 'ws', $1, $2, '{"list":"l"}', '{"is_scheduled":true,"scheduled_date":"2027-02-01"}', '{}', now(), now(), $3)`, "c-"+statut, statut, debut)
		require.NoError(t, corbeille.JeterCampagne(ctx, b.db, "c-"+statut, "robert@exemple.fr"))
		b.exec(`DELETE FROM broadcasts WHERE id = $1`, "c-"+statut)
		l, err := corbeille.Liste(ctx, b.db, corbeille.Campagne, "c-"+statut, 0)
		require.NoError(t, err)
		require.Len(t, l, 1)
		_, err = corbeille.Restaurer(ctx, b.db, l[0].ID, "")
		require.NoError(t, err)
		require.Equal(t, 1, b.nombre(`SELECT count(*) FROM broadcasts WHERE id = $1 AND status = $2 AND audience->>'list' = 'l'
			AND (status <> 'draft' OR schedule->>'is_scheduled' = 'false')`, "c-"+statut, attendu), statut)
	}
}

func TestCorbeille_RoutesEtDroits(t *testing.T) {
	ctx := context.Background()
	b := monter(t)
	b.remplir()
	require.NoError(t, b.contacts.DeleteContact(ctx, ws, mail))
	appel := func(droits domain.UserPermissions, methode, route, corps string) (int, map[string]any) {
		mux := http.NewServeMux()
		(&corbeille.Handler{WS: espace{db: b.db}, Auth: personne{droits: droits}, Log: logger.NewLoggerWithLevel("error")}).Mount(mux, func(h http.Handler) http.Handler { return h })
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(methode, route, strings.NewReader(corps)))
		var v map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		return rec.Code, v
	}
	lecture := domain.UserPermissions{domain.PermissionResourceContacts: {Read: true}}
	campagnes := domain.UserPermissions{domain.PermissionResourceBroadcasts: {Read: true, Write: true}}
	code, v := appel(lecture, "GET", "/api/veridian/corbeille.list?workspace_id=ws&genre=contact", "")
	require.Equal(t, 200, code)
	id := v["entrees"].([]any)[0].(map[string]any)["id"].(string)
	corps := `{"workspace_id":"ws","id":"` + id + `"}`
	for _, c := range []struct {
		quoi           string
		droits         domain.UserPermissions
		methode, route string
		corps          string
		veut           int
	}{
		{"lire sans le droit contacts", campagnes, "GET", "/api/veridian/corbeille.list?workspace_id=ws&genre=contact", "", 403},
		{"genre inventé", lecture, "GET", "/api/veridian/corbeille.list?workspace_id=ws&genre=x", "", 400},
		{"autre espace", domain.FullPermissions, "POST", "/api/veridian/corbeille.restaurer", `{"workspace_id":"autre","id":"` + id + `"}`, 403},
		{"restaurer en lecture seule", lecture, "POST", "/api/veridian/corbeille.restaurer", corps, 403},
		{"restaurer un contact avec le droit campagnes", campagnes, "POST", "/api/veridian/corbeille.restaurer", corps, 403},
		{"vider sans confirmer", domain.FullPermissions, "POST", "/api/veridian/corbeille.vider", corps, 400},
		{"entrée inconnue", domain.FullPermissions, "POST", "/api/veridian/corbeille.restaurer", `{"workspace_id":"ws","id":"x"}`, 404},
		{"restaurer", domain.FullPermissions, "POST", "/api/veridian/corbeille.restaurer", corps, 200},
		{"restaurer deux fois", domain.FullPermissions, "POST", "/api/veridian/corbeille.restaurer", corps, 409},
	} {
		code, v := appel(c.droits, c.methode, c.route, c.corps)
		require.Equal(t, c.veut, code, "%s : %v", c.quoi, v)
	}
}

// La marque de restauration ne sert que dans sa transaction : jamais posée après coup, et une restauration arrêtée en route la rend avec le reste.
// Hors restauration, la chronologie s'écrit normalement, même pour une adresse qui dort dans la corbeille.
func TestCorbeille_LaMarqueNeSortPasDeLaTransaction(t *testing.T) {
	b := monter(t)
	b.remplir()
	ctx := context.Background()
	require.NoError(t, b.contacts.DeleteContact(ctx, ws, mail))
	l, err := corbeille.Liste(ctx, b.db, corbeille.Contact, "", 0)
	require.NoError(t, err)
	b.exec(`INSERT INTO contacts (email) VALUES ($1)`, mail)
	require.NotZero(t, b.nombre(`SELECT count(*) FROM contact_timeline WHERE email = $1`, mail), "recréée à la main, l'adresse a sa chronologie")
	b.exec(`DELETE FROM contact_timeline WHERE email = $1`, mail)
	b.exec(`DELETE FROM contacts WHERE email = $1`, mail)

	// Arrêt en route : une contrainte refuse la dernière écriture.
	b.exec(`ALTER TABLE veridian_corbeille ADD CONSTRAINT arret CHECK (restaure_le IS NULL)`)
	_, err = corbeille.Restaurer(ctx, b.db, l[0].ID, "u")
	require.Error(t, err)
	require.Zero(t, b.nombre(`SELECT count(*) FROM veridian_corbeille WHERE en_cours`))
	require.Zero(t, b.nombre(`SELECT count(*) FROM contacts WHERE email = $1`, mail), "rien n'est revenu à moitié")
	b.exec(`ALTER TABLE veridian_corbeille DROP CONSTRAINT arret`)
	_, err = corbeille.Restaurer(ctx, b.db, l[0].ID, "u")
	require.NoError(t, err)
	require.Zero(t, b.nombre(`SELECT count(*) FROM veridian_corbeille WHERE en_cours`))
	require.Equal(t, 1, b.nombre(`SELECT count(*) FROM contacts WHERE email = $1`, mail))
}

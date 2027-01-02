package refus_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/adressesmortes"
	"github.com/Notifuse/notifuse/internal/veridian/opposition"
	"github.com/Notifuse/notifuse/internal/veridian/recontact"
	"github.com/Notifuse/notifuse/internal/veridian/refus"
	"github.com/Notifuse/notifuse/internal/veridian/reservoir"
	"github.com/Notifuse/notifuse/internal/veridian/suppression"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/Notifuse/notifuse/pkg/logger"
)

const ws, liste, autreListe, mail = "ws", "l1", "l2", "jeanne.martin@exemple.fr"

type espace struct {
	domain.WorkspaceRepository
	db *sql.DB
}

func (e espace) GetConnection(context.Context, string) (*sql.DB, error) { return e.db, nil }

type proprietaire struct{ domain.AuthService }

func (proprietaire) AuthenticateUserForWorkspace(ctx context.Context, id string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
	return ctx, &domain.User{ID: "u"}, &domain.UserWorkspace{UserID: "u", WorkspaceID: id, Role: "owner", Permissions: domain.FullPermissions}, nil
}

type banc struct {
	t        *testing.T
	db       *sql.DB
	e        espace
	contacts *service.ContactService
	listes   domain.ContactListRepository
	fiches   domain.ContactRepository
	reponses domain.VeridianContactReplyRepository
}

func monter(t *testing.T) *banc {
	t.Helper()
	dsn := testpg.DSN(t)
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	nom := fmt.Sprintf("refus_test_%d", time.Now().UnixNano())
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
	b := &banc{t: t, db: db, e: e, listes: repository.NewContactListRepository(e), fiches: repository.NewContactRepository(e),
		reponses: repository.NewVeridianContactReplyRepository(e)}
	b.contacts = service.NewContactService(b.fiches, e, proprietaire{}, repository.NewMessageHistoryRepository(e),
		repository.NewInboundWebhookEventRepository(e), b.listes, repository.NewContactTimelineRepository(e), logger.NewLoggerWithLevel("error"))
	service.SetVeridianGardienRefus(refus.Gardien{WS: e})
	t.Cleanup(func() { service.SetVeridianGardienRefus(nil) })
	for _, l := range []string{liste, autreListe} {
		b.exec(`INSERT INTO lists (id, name, is_double_optin, is_public) VALUES ($1, $1, false, false)`, l)
	}
	return b
}

func (b *banc) exec(q string, a ...any) {
	b.t.Helper()
	_, err := b.db.Exec(q, a...)
	require.NoError(b.t, err, q)
}

func (b *banc) fiche(email string) {
	b.t.Helper()
	_, err := b.fiches.UpsertContact(context.Background(), ws, &domain.Contact{Email: email})
	require.NoError(b.t, err)
}

func (b *banc) statut(email, l string) string {
	b.t.Helper()
	var s string
	err := b.db.QueryRow(`SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2 AND deleted_at IS NULL`, email, l).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	require.NoError(b.t, err)
	return s
}

func (b *banc) bloque(email string) bool {
	b.t.Helper()
	x, err := b.reponses.Bloque(context.Background(), ws, email)
	require.NoError(b.t, err)
	return x
}

func (b *banc) supprimee(email string) string {
	b.t.Helper()
	s, err := suppression.Checker{WS: b.e}.Suppressed(context.Background(), ws, email)
	require.NoError(b.t, err)
	return s
}

// Les voies par lesquelles une adresse revient.
var retours = map[string]func(b *banc, email, l string) error{
	"une par une (console, API)": func(b *banc, email, l string) error {
		return b.listes.AddContactToList(context.Background(), ws, &domain.ContactList{Email: email, ListID: l, Status: domain.ContactListStatusActive})
	},
	"import en masse": func(b *banc, email, l string) error {
		return b.listes.BulkAddContactsToLists(context.Background(), ws, []string{"voisin@exemple.fr", email}, []string{l}, domain.ContactListStatusActive)
	},
	"réservoir (Prospection)": func(b *banc, email, l string) error {
		_, err := (&reservoir.Store{WS: b.e}).Subscribe(context.Background(), ws, []string{email}, []string{l})
		return err
	},
}

func TestRefus_SurvitALEffacement(t *testing.T) {
	message := func(b *banc, champs string) {
		b.exec(`INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, sent_at, ` + champs)
	}
	cas := []struct {
		nom               string
		refuser           func(b *banc)
		statut, autre     string // statut rendu dans la liste d'origine, puis dans une autre
		bloque            bool
		supprimee, compte string
	}{
		{"rien refusé", func(*banc) {}, "active", "active", false, "", "contactable"},
		{"désinscrite", func(b *banc) { b.exec(`UPDATE contact_lists SET status = 'unsubscribed' WHERE email = $1`, mail) },
			"unsubscribed", "active", false, "", "desinscrit"},
		{"désinscrite puis retirée de la liste", func(b *banc) {
			b.exec(`UPDATE contact_lists SET status = 'unsubscribed', deleted_at = now() WHERE email = $1`, mail)
		}, "unsubscribed", "active", false, "", "desinscrit"},
		{"plainte", func(b *banc) {
			message(b, `complained_at) VALUES ('m1', '`+mail+`', 't', 1, 'email', '{}', now(), now())`)
		}, "complained", "complained", false, "complained", "plainte"},
		{"rebond définitif", func(b *banc) {
			message(b, `bounced_at, bounce_type) VALUES ('m1', '`+mail+`', 't', 1, 'email', '{}', now(), now(), 'HardBounce')`)
		}, "bounced", "bounced", false, "bounced", "rebond"},
		{"rebond passager", func(b *banc) {
			message(b, `bounced_at, bounce_type) VALUES ('m1', '`+mail+`', 't', 1, 'email', '{}', now(), now(), 'SoftBounce')`)
		}, "active", "active", false, "", "contactable"},
		{"réponse humaine", func(b *banc) {
			b.exec(`INSERT INTO veridian_contact_reply (contact_email, match_type, reply_type) VALUES ($1, 'message_id', 'human')`, mail)
		}, "active", "active", true, "", "repondu"},
		{"réponse automatique", func(b *banc) {
			b.exec(`INSERT INTO veridian_contact_reply (contact_email, match_type, reply_type) VALUES ($1, 'message_id', 'auto')`, mail)
		}, "active", "active", false, "", "contactable"},
		{"« ne m'écrivez plus »", func(b *banc) {
			_, err := opposition.Record(context.Background(), b.db, mail, "m", "stop", "chiffre", time.Now())
			require.NoError(b.t, err)
		}, "active", "active", true, "opposed", "desinscrit"},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			b := monter(t)
			for voie, revenir := range retours {
				b.exec(`DELETE FROM veridian_refus`)
				b.exec(`DELETE FROM message_history`)
				b.fiche(mail)
				b.exec(`DELETE FROM contact_lists WHERE email = $1`, mail)
				require.NoError(t, retours["une par une (console, API)"](b, mail, liste))
				c.refuser(b)
				require.NoError(t, b.contacts.DeleteContact(context.Background(), ws, mail), voie)

				// Aucune adresse ne reste dans ce que l'empreinte remplace.
				for _, table := range []string{"veridian_refus", "veridian_contact_reply", "veridian_contact_opposition", "veridian_contact_levee", "contacts", "contact_lists", "message_history"} {
					var n int
					require.NoError(t, b.db.QueryRow(`SELECT count(*) FROM `+table+` x WHERE to_jsonb(x)::text ILIKE '%jeanne.martin%'`).Scan(&n))
					require.Zero(t, n, "%s garde l'adresse", table)
				}

				b.fiche(mail)
				require.NoError(t, revenir(b, mail, liste), voie)
				require.NoError(t, revenir(b, mail, autreListe), voie)
				require.Equal(t, c.statut, b.statut(mail, liste), voie)
				require.Equal(t, c.autre, b.statut(mail, autreListe), voie)
				require.Equal(t, c.bloque, b.bloque(mail), voie)
				require.Equal(t, c.supprimee, b.supprimee(mail), voie)
				etats, err := (&reservoir.Store{WS: b.e}).ContactStates(context.Background(), ws, []string{mail})
				require.NoError(t, err)
				etat := "contactable"
				if etats[0].Blocked != "" {
					etat = etats[0].Blocked
				} else if etats[0].Replied {
					etat = "repondu"
				}
				require.Equal(t, c.compte, etat, voie)
				require.False(t, b.bloque("voisin@exemple.fr"), "un autre contact n'est pas touché")
				b.exec(`DELETE FROM veridian_contact_reply`)
			}
		})
	}
}

// Sans le gardien, l'effacement perdrait le refus : l'échec du gardien doit donc arrêter l'effacement, fiche intacte.
func TestRefus_EffacementRefuseSiLeRefusNePeutPasEtreGarde(t *testing.T) {
	b := monter(t)
	b.fiche(mail)
	require.NoError(t, retours["une par une (console, API)"](b, mail, liste))
	b.exec(`UPDATE contact_lists SET status = 'unsubscribed' WHERE email = $1`, mail)
	b.exec(`ALTER TABLE veridian_refus RENAME TO veridian_refus_absente`)
	require.Error(t, b.contacts.DeleteContact(context.Background(), ws, mail))
	require.Equal(t, "unsubscribed", b.statut(mail, liste))
}

func TestRefus_UnePersonneLeve(t *testing.T) {
	ctx := context.Background()
	b := monter(t)
	b.fiche(mail)
	b.exec(`INSERT INTO veridian_contact_reply (contact_email, match_type, reply_type) VALUES ($1, 'message_id', 'human')`, mail)
	require.NoError(t, b.contacts.DeleteContact(ctx, ws, mail))
	b.fiche(mail)
	arret, err := recontact.ArretDe(ctx, b.db, mail)
	require.NoError(t, err)
	require.NotNil(t, arret, "la fiche dit que la personne a écrit")
	require.NoError(t, recontact.Lever(ctx, b.db, mail, "robert@exemple.fr", "personne", time.Now()))
	require.False(t, b.bloque(mail))
	arret, err = recontact.ArretDe(ctx, b.db, mail)
	require.NoError(t, err)
	require.Nil(t, arret)

	// Une opposition gardée se voit et s'annule de la même façon ; tant qu'elle tient, « reprendre » est refusé.
	_, err = opposition.Record(ctx, b.db, mail, "m", "stop", "", time.Now())
	require.NoError(t, err)
	require.NoError(t, b.contacts.DeleteContact(ctx, ws, mail))
	b.fiche(mail)
	o, err := opposition.Get(ctx, b.db, mail)
	require.NoError(t, err)
	require.Equal(t, opposition.MotifGarde, o.Motif)
	require.ErrorIs(t, recontact.Lever(ctx, b.db, mail, "robert@exemple.fr", "personne", time.Now()), recontact.ErrOpposee)
	ok, err := opposition.Annuler(ctx, b.db, mail, "robert@exemple.fr", time.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.False(t, b.bloque(mail))
}

// La personne se réinscrit elle-même : elle confirme, puis un second effacement ne ressuscite pas l'ancienne désinscription.
func TestRefus_ReinscriptionConfirmee(t *testing.T) {
	ctx := context.Background()
	b := monter(t)
	b.fiche(mail)
	require.NoError(t, retours["une par une (console, API)"](b, mail, liste))
	b.exec(`UPDATE contact_lists SET status = 'unsubscribed' WHERE email = $1`, mail)
	require.NoError(t, b.contacts.DeleteContact(ctx, ws, mail))
	statut, err := refus.Gardien{WS: b.e}.Inscription(ctx, ws, mail, liste)
	require.NoError(t, err)
	require.Equal(t, domain.ContactListStatusUnsubscribed, statut)
	b.fiche(mail)
	pose := func(s domain.ContactListStatus) {
		require.NoError(t, b.listes.AddContactToList(ctx, ws, &domain.ContactList{Email: mail, ListID: liste, Status: s}))
	}
	pose(domain.ContactListStatusPending)
	require.Equal(t, "pending", b.statut(mail, liste))
	pose(domain.ContactListStatusActive) // clic de confirmation
	require.Equal(t, "active", b.statut(mail, liste))
	require.NoError(t, b.contacts.DeleteContact(ctx, ws, mail))
	b.fiche(mail)
	pose(domain.ContactListStatusActive)
	require.Equal(t, "active", b.statut(mail, liste))
}

// Une réponse humaine arrête les deux adresses : celle qu'on a contactée et celle qui a répondu.
func TestReponseDUneAutreAdresse(t *testing.T) {
	ctx := context.Background()
	b := monter(t)
	recu := func(id, de, contact, nature, lien string, le time.Time) {
		b.exec(`INSERT INTO veridian_mail_message (id, direction, kind, message_id, thread_id, contact_email, from_addr, subject, occurred_at, received_at, link)
			VALUES ($1, 'in', $3, $1, 'f', $4, $2, 's', $6, $6, jsonb_build_object('match_type', $5::text))`, id, de, nature, contact, lien, le)
	}
	hier := time.Now().Add(-24 * time.Hour)
	recu("r1", "perso@exemple.fr", "contact@blog.fr", "reply_human", "message_id", hier)
	recu("r2", "absente@exemple.fr", "contact@blog.fr", "reply_auto", "message_id", hier)
	recu("r3", "devine@exemple.fr", "contact@blog.fr", "reply_human", "sender", hier)
	require.True(t, b.bloque("perso@exemple.fr"))
	require.False(t, b.bloque("absente@exemple.fr"), "une réponse automatique n'arrête rien")
	require.False(t, b.bloque("devine@exemple.fr"), "sans citation de notre mail, on ne conclut pas")
	require.NoError(t, recontact.Lever(ctx, b.db, "perso@exemple.fr", "robert@exemple.fr", "personne", time.Now()))
	require.False(t, b.bloque("perso@exemple.fr"))
	recu("r4", "perso@exemple.fr", "contact@blog.fr", "reply_human", "message_id", time.Now())
	require.True(t, b.bloque("perso@exemple.fr"), "un message plus récent arrête de nouveau")
}

func TestEmpreinte_IdentiqueEnSQL(t *testing.T) {
	b := monter(t)
	for _, a := range []string{mail, " Jeanne.Martin@Exemple.FR\r\n", "\tx+y@exemple.fr "} {
		var s string
		require.NoError(t, b.db.QueryRow(`SELECT `+refus.EmpreinteSQL("$1::text"), a).Scan(&s))
		require.Equal(t, adressesmortes.Empreinte(a), s, "%q", a)
	}
}

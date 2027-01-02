package boot_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/adresseprouvee"
	"github.com/Notifuse/notifuse/internal/veridian/effacement"
	"github.com/Notifuse/notifuse/internal/veridian/opposition"
	"github.com/Notifuse/notifuse/internal/veridian/refussociete"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// espaceDejaParti : la suppression de l'amont, qui ne retrouve plus l'enregistrement retiré juste avant. C'est ce qu'elle répond en service.
type espaceDejaParti struct {
	domain.WorkspaceServiceInterface
}

func (espaceDejaParti) DeleteWorkspace(context.Context, string) error {
	return &domain.ErrWorkspaceNotFound{WorkspaceID: "x"}
}

// L'effacement immédiat par les vrais dépôts et de vraies bases (fiche 139) : la base de l'espace disparaît, rien ne reste dans la base système, un
// arrêt en route se rejoue, un espace de la base partagée n'est pas annoncé effacé avant que ses lignes soient parties. Le voisin ne bouge pas.
func TestEffacementImmediat(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	for _, mig := range migrations.GetRegisteredMigrations() { // les tables du fork nées avant les migrations veridian (jetons, plan, membres gelés)
		if mig.GetMajorVersion() >= 33 && mig.HasSystemUpdate() {
			require.NoError(t, mig.UpdateSystem(ctx, &config.Config{}, m.sys))
		}
	}
	t.Setenv("VERIDIAN_SHARED_NEW", "")
	m.naitre(t, "dedie1")
	m.naitre(t, "voisin1")
	t.Setenv("VERIDIAN_SHARED_NEW", "on")
	m.naitre(t, "partage1")
	const u1, h1 = "11111111-1111-4111-8111-111111111111", "aaaaaaaa-1111-4111-8111-111111111111"
	const u2, h2 = "22222222-2222-4222-8222-222222222222", "aaaaaaaa-2222-4222-8222-222222222222"
	for _, q := range []string{
		`INSERT INTO users (id,type,email,name,hub_user_id,created_at,updated_at) VALUES ('` + u1 + `','user','un@client.fr','1','` + h1 + `',NOW(),NOW()), ('` + u2 + `','user','deux@client.fr','2','` + h2 + `',NOW(),NOW())`,
		`INSERT INTO user_workspaces (user_id,workspace_id,role,permissions,created_at,updated_at) VALUES ('` + u1 + `','dedie1','owner','{}',NOW(),NOW()), ('` + u1 + `','partage1','owner','{}',NOW(),NOW()), ('` + u2 + `','voisin1','owner','{}',NOW(),NOW())`,
		`INSERT INTO veridian_plan (workspace_id) VALUES ('dedie1'), ('voisin1'), ('partage1') ON CONFLICT DO NOTHING`,
		`INSERT INTO veridian_organisation (workspace_id, hub_tenant_id, version) SELECT w, gen_random_uuid(), 1 FROM unnest(ARRAY['dedie1','voisin1','partage1']) w`,
	} {
		_, err := m.sys.Exec(q)
		require.NoError(t, err, q)
	}
	svc := service.NewVeridianService(espaceDejaParti{}, m.espace, nil, repository.NewUserRepository(m.sys), repository.NewVeridianPlanRepository(m.sys), nil,
		"", "racine@exemple.fr", "https://mail.exemple.fr", "secret-du-hub-pour-les-essais-32c", logger.NewLoggerWithLevel("error"))
	svc.(interface{ ConfigureWorkspaceDBCleanup(string) }).ConfigureWorkspaceDBCleanup(m.cfg.Prefix)
	svc.(interface{ ConfigureEffacement(*sql.DB) }).ConfigureEffacement(m.sys)
	efface := func(ws, hub string) error {
		return svc.(interface {
			EffacerEspace(context.Context, string, effacement.Signal) error
		}).EffacerEspace(ctx, ws, effacement.Signal{Cause: effacement.CompteEfface, Effacement: "immediat", HubUserID: hub})
	}
	base := func(ws string) int {
		return un(t, m.sys, `SELECT count(*) FROM pg_database WHERE datname = $1`, repository.VeridianWorkspaceDBName(m.cfg.Prefix, ws))
	}
	r := &effacement.Registre{DB: m.sys}
	reste := func(ws string) []string {
		l, err := r.Reste(ctx, ws)
		require.NoError(t, err)
		return l
	}
	voisin := reste("voisin1")
	require.Equal(t, []int{1, 1}, []int{base("dedie1"), base("voisin1")}, "départ : chacun sa base")

	require.ErrorIs(t, efface("voisin1", h1), effacement.ErrPartage)
	require.ErrorIs(t, efface("canaryfree", h1), effacement.ErrProtege)
	require.ErrorIs(t, efface("jamaisvu", h1), effacement.ErrAbsent)
	require.Equal(t, voisin, reste("voisin1"), "refusé : rien n'est écrit")
	require.Zero(t, un(t, m.sys, `SELECT count(*) FROM veridian_plan WHERE workspace_id = 'voisin1' AND deleted_at IS NOT NULL`))

	// Arrêt en route : un retrait refusé par la base. Rien n'est annoncé, la ligne de plan reste, l'espace est déjà fermé, et le rappel finit.
	for _, q := range []string{
		`CREATE FUNCTION arret() RETURNS TRIGGER AS $$ BEGIN RAISE EXCEPTION 'arrêt'; END; $$ LANGUAGE plpgsql`,
		`CREATE TRIGGER arret BEFORE DELETE ON veridian_organisation FOR EACH ROW EXECUTE FUNCTION arret()`,
	} {
		_, err := m.sys.Exec(q)
		require.NoError(t, err)
	}
	require.ErrorContains(t, efface("dedie1", h1), "arrêt")
	require.Equal(t, 1, un(t, m.sys, `SELECT count(*) FROM veridian_plan WHERE workspace_id = 'dedie1' AND deleted_at IS NOT NULL`))
	_, err := m.sys.Exec(`DROP TRIGGER arret ON veridian_organisation`)
	require.NoError(t, err)
	require.NoError(t, efface("dedie1", h1))
	require.Zero(t, base("dedie1"), "sa base n'existe plus")
	require.Empty(t, reste("dedie1"))
	require.ErrorIs(t, efface("dedie1", h1), effacement.ErrAbsent, "rappelé : déjà fait")

	// Base partagée : fermé tout de suite, annoncé quand le balai a fini.
	require.ErrorIs(t, efface("partage1", h1), effacement.ErrEnCours)
	require.Empty(t, reste("partage1"))
	require.ErrorIs(t, efface("partage1", h1), effacement.ErrEnCours, "rappelé trop tôt : toujours pas « fait »")
	_, err = m.sys.Exec(`DELETE FROM veridian_espace_partage WHERE workspace_id = 'partage1'`)
	require.NoError(t, err)
	require.ErrorIs(t, efface("partage1", h1), effacement.ErrAbsent)

	require.Equal(t, voisin, reste("voisin1"))
	require.Equal(t, 1, base("voisin1"))
}

// La société efface son compte, puis en rouvre un et réimporte le même fichier : qui lui avait dit non n'est pas recontacté (fiche 139). Une autre société
// n'hérite de rien, un refus levé par la personne ne revient pas, et un compte d'essai ne laisse rien.
func TestRefus_SurviventAuCompte(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	for _, mig := range migrations.GetRegisteredMigrations() {
		if mig.GetMajorVersion() >= 33 && mig.HasSystemUpdate() {
			require.NoError(t, mig.UpdateSystem(ctx, &config.Config{}, m.sys))
		}
	}
	t.Setenv("VERIDIAN_SHARED_NEW", "")
	n := 0
	personne := func(ws, email string) string {
		n++
		id, hub := fmt.Sprintf("11111111-1111-4111-8111-%012d", n), fmt.Sprintf("aaaaaaaa-1111-4111-8111-%012d", n)
		for _, q := range []string{
			`INSERT INTO users (id,type,email,name,hub_user_id,created_at,updated_at) VALUES ('` + id + `','user','` + email + `','x','` + hub + `',NOW(),NOW())`,
			`INSERT INTO user_workspaces (user_id,workspace_id,role,permissions,created_at,updated_at) VALUES ('` + id + `','` + ws + `','owner','{}',NOW(),NOW())`,
			`INSERT INTO veridian_plan (workspace_id) VALUES ('` + ws + `') ON CONFLICT DO NOTHING`,
		} {
			_, err := m.sys.Exec(q)
			require.NoError(t, err, q)
		}
		return hub
	}
	base := func(ws string) *sql.DB {
		db, err := m.espace.GetConnection(ctx, ws)
		require.NoError(t, err)
		return db
	}
	svc := service.NewVeridianService(espaceDejaParti{}, m.espace, nil, repository.NewUserRepository(m.sys), repository.NewVeridianPlanRepository(m.sys), nil,
		"", "racine@exemple.fr", "https://mail.exemple.fr", "secret-du-hub-pour-les-essais-32c", logger.NewLoggerWithLevel("error"))
	svc.(interface{ ConfigureWorkspaceDBCleanup(string) }).ConfigureWorkspaceDBCleanup(m.cfg.Prefix)
	svc.(interface{ ConfigureEffacement(*sql.DB) }).ConfigureEffacement(m.sys)
	efface := func(ws, cause, hub string) {
		t.Helper()
		require.NoError(t, svc.(interface {
			EffacerEspace(context.Context, string, effacement.Signal) error
		}).EffacerEspace(ctx, ws, effacement.Signal{Cause: cause, Effacement: "immediat", HubUserID: hub}))
	}
	oppose := func(ws, email string) bool {
		t.Helper()
		b, err := opposition.Active(ctx, base(ws), email)
		require.NoError(t, err)
		return b
	}

	m.naitre(t, "avant1")
	hub := personne("avant1", "paul@societe.example")
	atteste := func(email string) {
		t.Helper()
		var id string
		require.NoError(t, m.sys.QueryRow(`SELECT id FROM users WHERE email = $1`, email).Scan(&id))
		require.NoError(t, adresseprouvee.Noter(ctx, m.sys, id, " "+strings.ToUpper(email)))
	}
	atteste("paul@societe.example")
	for _, q := range []string{
		`INSERT INTO lists (id, name, is_double_optin, is_public) VALUES ('l', 'l', false, false)`,
		`INSERT INTO contacts (email) VALUES ('desinscrite@p.example'), ('opposee@p.example'), ('plaignante@p.example'), ('rebond@p.example'), ('contente@p.example')`,
		`INSERT INTO contact_lists (email, list_id, status) VALUES ('desinscrite@p.example','l','unsubscribed'), ('plaignante@p.example','l','complained'), ('rebond@p.example','l','bounced'), ('contente@p.example','l','active')`,
		`INSERT INTO veridian_contact_opposition (contact_email, opposed_at, source_message_id, motif, phrase_chiffree) VALUES ('opposee@p.example', NOW(), 'm', 'ne_plus_ecrire', '')`,
	} {
		_, err := base("avant1").Exec(q)
		require.NoError(t, err, q)
	}
	m.naitre(t, "essai1")
	hubEssai := personne("essai1", "e2e-sso-1-a@veridian.site")
	_, err := base("essai1").Exec(`INSERT INTO veridian_refus (empreinte, motif, constate_le) VALUES ('x', 'opposition', NOW())`)
	require.NoError(t, err)

	// Sa boîte d'envoi porte un domaine qui n'est pas à nous : sans la règle sur la cause, ses refus d'essai passeraient pour ceux d'une société.
	maintenant := time.Now().UTC()
	essai, err := m.espace.GetByID(ctx, "essai1")
	require.NoError(t, err)
	essai.Integrations = append(essai.Integrations, domain.Integration{ID: "b", Name: "b", Type: domain.IntegrationTypeEmail,
		EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, VeridianTransportVerifiedAt: &maintenant, RateLimitPerMinute: 1,
			SMTP:    &domain.SMTPSettings{Host: "smtp.office365.com", Port: 587, UseTLS: true, Username: "essai@boite.example", Password: "x"},
			Senders: []domain.EmailSender{{ID: "s", Email: "essai@boite.example", Name: "e"}}}})
	require.NoError(t, m.espace.Update(ctx, essai))
	efface("essai1", effacement.CompteEpreuve, hubEssai)
	require.Zero(t, un(t, m.sys, `SELECT count(*) FROM veridian_refus_societe`), "un compte d'essai ne laisse rien")
	efface("avant1", effacement.CompteEfface, hub)
	require.Equal(t, 6, un(t, m.sys, `SELECT count(*) FROM veridian_refus_societe`), "trois refus sous deux clés : l'adresse et le domaine")
	require.Zero(t, un(t, m.sys, `SELECT count(*) FROM veridian_refus_societe WHERE cle LIKE '%@%' OR empreinte LIKE '%@%'`), "aucune adresse")

	m.naitre(t, "apres1")
	personne("apres1", "anne@societe.example")
	atteste("anne@societe.example")
	m.naitre(t, "saisi1")
	personne("saisi1", "luc@societe.example") // ouvert par l'administration, avant sa première connexion
	m.naitre(t, "autre1")
	personne("autre1", "paul@ailleurs.example")
	personne("autre1", "anne2@societe.example") // invitée chez une autre société : elle n'y apporte pas les refus de la sienne
	_, err = m.sys.Exec(`UPDATE user_workspaces SET role = 'member' WHERE user_id = (SELECT id FROM users WHERE email = 'anne2@societe.example')`)
	require.NoError(t, err)
	r := &refussociete.Rendeur{Systeme: m.sys, Espaces: m.espace, Maison: []string{"racine@exemple.fr"}, Log: logger.NewLoggerWithLevel("error")}
	require.NoError(t, r.Passer(ctx))
	require.True(t, oppose("apres1", "opposee@p.example"))
	require.True(t, oppose("apres1", "Desinscrite@p.example"))
	require.False(t, oppose("apres1", "contente@p.example"), "le témoin reste joignable")
	require.False(t, oppose("apres1", "rebond@p.example"), "un rebond n'est pas un refus")
	require.Zero(t, un(t, base("autre1"), `SELECT count(*) FROM veridian_refus`), "une autre société n'hérite de rien")
	require.Zero(t, un(t, base("saisi1"), `SELECT count(*) FROM veridian_refus`), "adresse non attestée : rien tant que la personne n'est pas entrée")
	atteste("luc@societe.example")
	require.NoError(t, r.Passer(ctx))
	require.Equal(t, 3, un(t, base("saisi1"), `SELECT count(*) FROM veridian_refus`), "entrée par le Hub, ses refus arrivent")
	_, err = m.sys.Exec(`UPDATE users SET email = 'luc@ailleurs.example' WHERE email = 'luc@societe.example'`)
	require.NoError(t, err)
	require.Zero(t, un(t, m.sys, `SELECT count(*) FROM users u `+adresseprouvee.JointureSQL+` WHERE u.email = 'luc@ailleurs.example' AND p.user_id IS NOT NULL`), "une adresse changée n'est plus attestée")
	avant := un(t, m.sys, `SELECT count(*) FROM veridian_adresse_prouvee`)
	_, err = m.sys.Exec(`DELETE FROM users WHERE email = 'luc@ailleurs.example'`)
	require.NoError(t, err)
	require.Equal(t, avant-1, un(t, m.sys, `SELECT count(*) FROM veridian_adresse_prouvee`), "l'attestation part avec la personne")
	for _, q := range []string{`INSERT INTO lists (id, name, is_double_optin, is_public) VALUES ('n', 'n', false, false)`, `INSERT INTO contacts (email) VALUES ('plaignante@p.example')`,
		`INSERT INTO contact_lists (email, list_id, status) VALUES ('plaignante@p.example','n','active')`} {
		_, err := base("apres1").Exec(q)
		require.NoError(t, err, q)
	}
	require.Equal(t, 1, un(t, base("apres1"), `SELECT count(*) FROM contact_lists WHERE status = 'complained'`), "réimportée, la plaignante le reste")

	leve, err := opposition.Annuler(ctx, base("apres1"), "opposee@p.example", "anne", time.Now())
	require.NoError(t, err)
	require.True(t, leve)
	require.NoError(t, r.Passer(ctx))
	require.False(t, oppose("apres1", "opposee@p.example"), "levé par une personne, le refus ne revient pas au passage suivant")
}

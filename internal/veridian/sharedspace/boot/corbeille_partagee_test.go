package boot_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/corbeille"
	"github.com/Notifuse/notifuse/internal/veridian/refus"
	"github.com/Notifuse/notifuse/pkg/logger"
)

type proprietaireCorbeille struct{ domain.AuthService }

func (proprietaireCorbeille) AuthenticateUserForWorkspace(ctx context.Context, id string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
	u := &domain.User{ID: "u", Email: "proprietaire@exemple.fr"}
	return context.WithValue(ctx, domain.WorkspaceUserKey(id), u), u, &domain.UserWorkspace{UserID: "u", WorkspaceID: id, Role: "owner", Permissions: domain.FullPermissions}, nil
}

// La corbeille par la porte de la base partagée, avec le vrai service d'effacement (fiche 137) : effacer, rendre, vider, et garder le refus. Le
// voisin porte la MÊME adresse : pas une de ses lignes ne bouge. Le 02/01/2027, effacer un contact rendait une erreur ici, et seulement ici.
func TestCorbeille_DansLaBasePartagee(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	const ws, voisin, mail = "corb1", "corb2", "jeanne@exemple.fr"
	dbs := map[string]*sql.DB{}
	for _, id := range []string{ws, voisin} {
		m.naitre(t, id)
		db, err := m.espace.GetConnection(ctx, id)
		require.NoError(t, err)
		dbs[id] = db
		for _, q := range []string{
			`INSERT INTO lists (id, name, is_double_optin, is_public) VALUES ('l', 'l', false, false)`,
			`INSERT INTO contacts (email, first_name, custom_json_1) VALUES ('` + mail + `', 'Jeanne', '{"siren":"123456789"}')`,
			`INSERT INTO contact_lists (email, list_id, status) VALUES ('` + mail + `', 'l', 'unsubscribed')`,
		} {
			_, err := db.ExecContext(ctx, q)
			require.NoError(t, err, q)
		}
	}
	photo := func(id string) (out map[string]string) {
		out = map[string]string{}
		for _, table := range []string{"contacts", "contact_lists", "contact_timeline", "veridian_corbeille", "veridian_refus"} {
			var s string
			require.NoError(t, m.admin.QueryRow(`SELECT COALESCE(jsonb_agg(to_jsonb(x) - 'updated_at' ORDER BY to_jsonb(x)::text)::text, '') FROM `+table+` x WHERE workspace_id = $1`, id).Scan(&s), table)
			out[table] = s
		}
		return out
	}
	contacts := service.NewContactService(repository.NewContactRepository(m.espace), m.espace, proprietaireCorbeille{}, repository.NewMessageHistoryRepository(m.espace),
		repository.NewInboundWebhookEventRepository(m.espace), repository.NewContactListRepository(m.espace), repository.NewContactTimelineRepository(m.espace), logger.NewLoggerWithLevel("error"))
	service.SetVeridianGardienRefus(corbeille.Gardien{Gardien: refus.Gardien{WS: m.espace}})
	t.Cleanup(func() { service.SetVeridianGardienRefus(nil) })
	avant, autre := photo(ws), photo(voisin)
	require.NotEmpty(t, avant["contact_timeline"])
	effacer := func() string {
		t.Helper()
		require.NoError(t, contacts.DeleteContact(ctx, ws, mail))
		require.Empty(t, photo(ws)["contacts"])
		require.NotEmpty(t, photo(ws)["veridian_refus"], "la désinscription survit à l'effacement")
		l, err := corbeille.Liste(ctx, dbs[ws], corbeille.Contact, "", 0)
		require.NoError(t, err)
		require.Len(t, l, 1)
		return l[0].ID
	}

	id := effacer()
	_, err := corbeille.Restaurer(ctx, dbs[voisin], id, "voisin")
	require.ErrorIs(t, err, corbeille.ErrIntrouvable, "le voisin ne voit pas cette corbeille")
	_, err = corbeille.Restaurer(ctx, dbs[ws], id, "proprietaire")
	require.NoError(t, err)
	rendu := photo(ws)
	for _, table := range []string{"contacts", "contact_lists", "contact_timeline", "veridian_refus"} {
		require.Equal(t, avant[table], rendu[table], "%s rendu à l'identique", table)
	}

	id = effacer()
	require.NoError(t, corbeille.Vider(ctx, dbs[ws], id))
	require.Empty(t, photo(ws)["contact_timeline"])
	require.NotEmpty(t, photo(ws)["veridian_refus"], "vider ne lève aucun refus")
	require.Equal(t, autre, photo(voisin), "pas une ligne du voisin n'a bougé")
}

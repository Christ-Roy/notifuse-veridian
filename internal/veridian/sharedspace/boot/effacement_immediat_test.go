package boot_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/effacement"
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

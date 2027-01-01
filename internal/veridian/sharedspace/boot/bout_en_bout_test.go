package boot_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/sharedmove"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace/boot"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	pkgDatabase "github.com/Notifuse/notifuse/pkg/database"
	"github.com/stretchr/testify/require"
)

// monde : une base système et une base partagée neuves, montées par le même code que la production, et les vrais dépôts.
type monde struct {
	sys    *sql.DB
	admin  *sql.DB // la base partagée vue par le superutilisateur : il voit tout, c'est lui qui juge
	cfg    *config.DatabaseConfig
	cm     pkgDatabase.ConnectionManager
	espace domain.WorkspaceRepository
}

func monter(t *testing.T) *monde {
	t.Helper()
	ctx := context.Background()
	u, err := url.Parse(testpg.DSN(t))
	require.NoError(t, err)
	port, _ := strconv.Atoi(u.Port())
	pass, _ := u.User.Password()
	sys := testpg.System(t, func(db *sql.DB) error {
		if err := database.InitializeDatabase(db, "racine@exemple.fr"); err != nil {
			return err
		}
		_, err := veridianmig.Default.ApplySystem(ctx, db)
		return err
	})
	admin := testpg.System(t, func(*sql.DB) error { return nil })
	var sysName, name string
	require.NoError(t, sys.QueryRow(`SELECT current_database()`).Scan(&sysName))
	require.NoError(t, admin.QueryRow(`SELECT current_database()`).Scan(&name))
	// Les deux rôles de la production : un propriétaire ordinaire, un rôle applicatif sans aucun privilège.
	n := time.Now().UnixNano()
	owner, app := fmt.Sprintf("proprio_%d", n), fmt.Sprintf("appli_%d", n)
	for _, q := range []string{
		`CREATE ROLE ` + owner + ` LOGIN PASSWORD 'x'`, `CREATE ROLE ` + app + ` LOGIN PASSWORD 'x'`,
		`ALTER DATABASE "` + name + `" OWNER TO ` + owner, `ALTER SCHEMA public OWNER TO ` + owner,
	} {
		_, err := admin.Exec(q)
		require.NoError(t, err, q)
	}
	fermerRole(t, admin, owner)
	t.Cleanup(func() {
		_, _ = admin.Exec(`REASSIGN OWNED BY ` + owner + ` TO CURRENT_USER`)
		_, _ = admin.Exec(`DROP OWNED BY ` + owner + `, ` + app)
		_, _ = admin.Exec(`DROP ROLE ` + owner + `, ` + app)
	})
	t.Setenv("VERIDIAN_SHARED_DB", name)
	t.Setenv("VERIDIAN_SHARED_DB_USER", app)
	t.Setenv("VERIDIAN_SHARED_DB_PASSWORD", "x")
	t.Setenv("VERIDIAN_SHARED_MAX_CONNECTIONS", "6")
	t.Setenv("VERIDIAN_SHARED_NEW", "on")

	ocfg := &config.DatabaseConfig{Host: u.Hostname(), Port: port, User: owner, Password: "x", SSLMode: "disable"}
	preparer := func() boot.Result {
		db, err := pkgDatabase.VeridianSharedOwner(ocfg)
		require.NoError(t, err)
		defer db.Close()
		ids, err := sharedspace.Living(ctx, sys)
		require.NoError(t, err)
		res, err := boot.Prepare(ctx, db, app, veridianmig.Default, ids)
		require.NoError(t, err)
		return res
	}
	require.True(t, preparer().Created)
	again := preparer()
	require.False(t, again.Created, "rejouable")
	require.Empty(t, again.Played)

	cfg := &config.DatabaseConfig{Host: u.Hostname(), Port: port, User: u.User.Username(), Password: pass, SSLMode: "disable", DBName: sysName,
		Prefix: fmt.Sprintf("bb%d", n%1e9), MaxConnections: 40, MaxConnectionsPerDB: 2, ConnectionMaxLifetime: time.Minute, ConnectionMaxIdleTime: 30 * time.Second}
	if cfg.Password == "" {
		cfg.Password = "x"
	}
	pkgDatabase.ResetConnectionManager()
	require.NoError(t, pkgDatabase.InitializeConnectionManager(&config.Config{Database: *cfg}, sys))
	t.Cleanup(pkgDatabase.ResetConnectionManager)
	cm, err := pkgDatabase.GetConnectionManager()
	require.NoError(t, err)
	return &monde{sys: sys, admin: admin, cfg: cfg, cm: cm, espace: repository.NewWorkspaceRepository(sys, cfg, "cle-de-test-cle-de-test-cle-de-te", cm)}
}

func (m *monde) naitre(t *testing.T, id string) {
	t.Helper()
	require.NoError(t, m.espace.Create(context.Background(), &domain.Workspace{ID: id, Name: id,
		Settings: domain.WorkspaceSettings{Timezone: "UTC", SecretKey: "secret"}}))
}

func un(t *testing.T, db *sql.DB, q string, args ...any) (n int) {
	t.Helper()
	require.NoError(t, db.QueryRow(q, args...).Scan(&n), q)
	return n
}

func TestUnEspaceVitDansLaBasePartagee(t *testing.T) {
	m := monter(t)
	ctx := context.Background()
	m.naitre(t, "alpha")
	m.naitre(t, "beta")
	require.Zero(t, un(t, m.sys, `SELECT COUNT(*) FROM pg_database WHERE datname LIKE $1`, m.cfg.Prefix+`_ws_%`), "aucune base créée")

	contacts, listes := repository.NewContactRepository(m.espace), repository.NewListRepository(m.espace)
	membres := repository.NewContactListRepository(m.espace)
	autos := repository.NewAutomationRepository(m.espace, service.NewAutomationTriggerGenerator(service.NewQueryBuilder()), 0)

	// Le même identifiant de liste, la même automation et la même adresse chez deux clients.
	for _, ws := range []string{"alpha", "beta"} {
		require.NoError(t, listes.CreateList(ctx, ws, &domain.List{ID: "prospects", Name: "Prospects " + ws}))
		liste := "prospects"
		a := &domain.Automation{ID: "sequence", WorkspaceID: ws, Name: "Séquence", Status: domain.AutomationStatusDraft, ListID: liste, RootNodeID: "debut",
			Trigger: &domain.TimelineTriggerConfig{EventKind: "list.subscribed", ListID: &liste, Frequency: domain.TriggerFrequencyOnce},
			Nodes:   []*domain.AutomationNode{{ID: "debut", AutomationID: "sequence", Type: domain.NodeTypeTrigger, Config: map[string]interface{}{}}}}
		require.NoError(t, autos.Create(ctx, ws, a))
		if ws == "alpha" { // active chez alpha seulement
			require.NoError(t, autos.CreateAutomationTrigger(ctx, ws, a))
			require.NoError(t, autos.CreateAutomationTrigger(ctx, ws, a), "réactiver remplace")
		}
	}
	for _, ws := range []string{"alpha", "beta"} {
		for _, mail := range []string{"commun@exemple.fr", ws + "@exemple.fr"} {
			_, err := contacts.UpsertContact(ctx, ws, &domain.Contact{Email: mail})
			require.NoError(t, err)
			require.NoError(t, membres.AddContactToList(ctx, ws, &domain.ContactList{Email: mail, ListID: "prospects", Status: domain.ContactListStatusActive}))
		}
	}
	for _, ws := range []string{"alpha", "beta"} {
		db, err := m.espace.GetConnection(ctx, ws)
		require.NoError(t, err)
		require.Equal(t, 2, un(t, db, `SELECT COUNT(*) FROM contacts`))
		require.Equal(t, 1, un(t, db, `SELECT COUNT(*) FROM contacts WHERE email = $1`, ws+"@exemple.fr"))
	}
	inscrits := func(ws string) int {
		return un(t, m.admin, `SELECT COUNT(*) FROM contact_automations WHERE workspace_id = $1`, ws)
	}
	require.Equal(t, 2, inscrits("alpha"), "le déclencheur commun inscrit les contacts de la séquence active")
	require.Zero(t, inscrits("beta"), "la même séquence, inactive chez beta, n'inscrit personne")

	require.NoError(t, autos.DropAutomationTrigger(ctx, "alpha", "sequence"))
	_, err := contacts.UpsertContact(ctx, "alpha", &domain.Contact{Email: "apres@exemple.fr"})
	require.NoError(t, err)
	require.NoError(t, membres.AddContactToList(ctx, "alpha", &domain.ContactList{Email: "apres@exemple.fr", ListID: "prospects", Status: domain.ContactListStatusActive}))
	require.Equal(t, 2, inscrits("alpha"), "désactivée : plus d'inscription")

	// Suppression : plus aucune connexion, puis plus aucune ligne, dans aucune table ; l'autre espace intact.
	avant := lignes(t, m.admin, "beta")
	require.NotEmpty(t, lignes(t, m.admin, "alpha"))
	require.NoError(t, m.espace.Delete(ctx, "alpha"))
	require.Eventually(t, func() bool { _, err := m.espace.GetConnection(ctx, "alpha"); return err != nil }, 2*sharedspace.Refresh, 200*time.Millisecond)
	effacer := m.cm.(interface {
		VeridianSharedEraseRows(context.Context, string) (int64, error)
	}).VeridianSharedEraseRows
	_, err = effacer(ctx, "beta")
	require.Error(t, err, "un espace vivant ne s'efface pas")
	for i := 0; i < 2; i++ {
		_, err = m.sys.Exec(`UPDATE veridian_espace_partage SET efface_le = efface_le - interval '5 minutes', vide_le = vide_le - interval '5 minutes'`)
		require.NoError(t, err)
		_, err = sharedspace.Sweep(ctx, m.sys, effacer)
		require.NoError(t, err)
	}
	require.Empty(t, lignes(t, m.admin, "alpha"))
	require.Equal(t, avant, lignes(t, m.admin, "beta"))
	require.Equal(t, 1, un(t, m.sys, `SELECT COUNT(*) FROM veridian_espace_partage`), "l'identifiant est libre")
}

// lignes compte ce qu'un espace possède dans CHAQUE table de la base partagée, lue au catalogue.
func lignes(t *testing.T, admin *sql.DB, ws string) map[string]int {
	t.Helper()
	rows, err := admin.Query(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND NOT c.relispartition AND c.relname NOT IN ('veridian_migrations', 'veridian_espace_gel')`)
	require.NoError(t, err)
	var tables []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		tables = append(tables, s)
	}
	require.NoError(t, rows.Err())
	require.GreaterOrEqual(t, len(tables), 50, "toutes les tables du catalogue sont lues")
	out := map[string]int{}
	for _, tb := range tables {
		if n := un(t, admin, `SELECT COUNT(*) FROM "`+tb+`" WHERE workspace_id = $1`, ws); n > 0 {
			out[tb] = n
		}
	}
	return out
}

// Deux cents espaces : le nombre de connexions ne bouge pas, et chacun lit le sien.
func TestDeuxCentsEspaces_ConnexionsStables(t *testing.T) {
	m := monter(t)
	ctx := context.Background()
	const total = 200
	contacts := repository.NewContactRepository(m.espace)
	var wg sync.WaitGroup
	places := make(chan struct{}, 16)
	for i := 0; i < total; i++ {
		wg.Add(1)
		places <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-places }()
			ws := fmt.Sprintf("espace%03d", i)
			if err := m.espace.Create(ctx, &domain.Workspace{ID: ws, Name: ws, Settings: domain.WorkspaceSettings{Timezone: "UTC", SecretKey: "s"}}); err != nil {
				t.Errorf("%s : %v", ws, err)
				return
			}
			if _, err := contacts.UpsertContact(ctx, ws, &domain.Contact{Email: ws + "@exemple.fr"}); err != nil {
				t.Errorf("%s : %v", ws, err)
			}
		}()
	}
	wg.Wait()
	stats, ok := m.cm.(interface {
		VeridianSharedStats() (sql.DBStats, bool)
	}).VeridianSharedStats()
	require.True(t, ok)
	require.LessOrEqual(t, stats.OpenConnections, 6)
	require.Zero(t, stats.InUse)
	for i := 0; i < total; i++ {
		ws := fmt.Sprintf("espace%03d", i)
		db, err := m.espace.GetConnection(ctx, ws)
		require.NoError(t, err)
		var n int
		var mail string
		require.NoError(t, db.QueryRow(`SELECT COUNT(*), MIN(email) FROM contacts`).Scan(&n, &mail))
		require.Equal(t, 1, n)
		require.Equal(t, ws+"@exemple.fr", mail)
	}
	require.Equal(t, total, un(t, m.admin, `SELECT COUNT(DISTINCT workspace_id) FROM contacts`))
}

// Un espace GELÉ (retour en cours ou gel resté) puis marqué supprimé : la porte d'effacement le REFUSE tant que le gel tient,
// en le disant (ErrEspaceGele), sans rien effacer ; une fois le gel levé par le propriétaire, il s'efface entièrement.
// Par la vraie porte : sharedspace.Sweep avec VeridianSharedEraseRows (rôle applicatif).
func TestEffacementGeleParLaPorte(t *testing.T) {
	m := monter(t)
	ctx := context.Background()
	m.naitre(t, "gamma")
	require.NoError(t, repository.NewListRepository(m.espace).CreateList(ctx, "gamma", &domain.List{ID: "liste", Name: "Liste gamma"}))
	require.NotEmpty(t, lignes(t, m.admin, "gamma"))

	// Le propriétaire pose le gel, comme le fait le retour.
	_, err := m.admin.ExecContext(ctx, `INSERT INTO veridian_espace_gel (workspace_id, outil) VALUES ('gamma', 'retour-essai')`)
	require.NoError(t, err)
	require.NoError(t, m.espace.Delete(ctx, "gamma"))
	require.Eventually(t, func() bool { _, err := m.espace.GetConnection(ctx, "gamma"); return err != nil }, 2*sharedspace.Refresh, 200*time.Millisecond)
	effacer := m.cm.(interface {
		VeridianSharedEraseRows(context.Context, string) (int64, error)
	}).VeridianSharedEraseRows
	vieillir := func() {
		_, verr := m.sys.Exec(`UPDATE veridian_espace_partage SET efface_le = efface_le - interval '5 minutes', vide_le = vide_le - interval '5 minutes'`)
		require.NoError(t, verr)
	}

	vieillir()
	_, err = sharedspace.Sweep(ctx, m.sys, effacer)
	require.Error(t, err, "un espace gelé ne s'efface pas tant que le gel tient")
	require.ErrorContains(t, err, "gelé", "le refus dit que l'espace est gelé, pas un droit manquant")
	require.NotEmpty(t, lignes(t, m.admin, "gamma"), "rien n'est effacé sous gel")

	// Le propriétaire lève le gel (la fonction de l'entretien, avant l'effacement) : l'espace part entièrement.
	require.NoError(t, sharedmove.LeverGelEffacement(ctx, m.admin, m.sys, "gamma"))
	for i := 0; i < 2; i++ {
		vieillir()
		_, err = sharedspace.Sweep(ctx, m.sys, effacer)
		require.NoError(t, err)
	}
	require.Empty(t, lignes(t, m.admin, "gamma"), "l'espace gelé puis supprimé ne laisse aucune ligne")
	require.Zero(t, un(t, m.admin, `SELECT COUNT(*) FROM veridian_espace_gel WHERE workspace_id = 'gamma'`), "la ligne de gel part avec lui")
}

package sharedschema_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/sharedmove"
	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace/boot"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// monter : base partagée montée par le code de production (boot.Prepare), rôle de déplacement avec les droits de table
// et le seul droit SET sur session_replication_role, et la porte de ce rôle.
func monter(t *testing.T) (*sql.DB, *tenantdb.Pool) {
	t.Helper()
	ctx := context.Background()
	base, err := url.Parse(testpg.DSN(t))
	require.NoError(t, err)
	admin := testpg.System(t, func(*sql.DB) error { return nil })
	var name string
	require.NoError(t, admin.QueryRow(`SELECT current_database()`).Scan(&name))
	n := time.Now().UnixNano()
	owner, deplace := fmt.Sprintf("proprio_%d", n), fmt.Sprintf("deplace_%d", n)
	t.Cleanup(func() {
		_, _ = admin.Exec(`REASSIGN OWNED BY ` + owner + ` TO CURRENT_USER`)
		_, _ = admin.Exec(`DROP OWNED BY ` + owner + `, ` + deplace)
		_, _ = admin.Exec(`DROP ROLE ` + owner + `, ` + deplace)
	})
	for _, q := range []string{
		`CREATE ROLE ` + owner + ` LOGIN PASSWORD 'x'`,
		`CREATE ROLE ` + deplace + ` LOGIN PASSWORD 'x' NOSUPERUSER NOBYPASSRLS NOINHERIT`,
		`ALTER DATABASE "` + name + `" OWNER TO ` + owner, `ALTER SCHEMA public OWNER TO ` + owner,
	} {
		_, err := admin.Exec(q)
		require.NoError(t, err, q)
	}
	dsn := func(user string) string {
		return fmt.Sprintf("postgres://%s:x@%s/%s?sslmode=disable", user, base.Host, name)
	}
	ownerDB, err := sql.Open("postgres", dsn(owner))
	require.NoError(t, err)
	ownerDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = ownerDB.Close() })
	require.NoError(t, testpg.FermerPublic(ctx, admin, owner, sharedschema.FonctionsFermees))
	_, err = boot.Prepare(ctx, ownerDB, deplace, veridianmig.Default, nil)
	require.NoError(t, err)
	require.NoError(t, sharedmove.GrantRestore(ctx, admin, deplace))
	c, err := pq.NewConnector(dsn(deplace))
	require.NoError(t, err)
	pool := tenantdb.NewPool(c, 10, 5, time.Minute, 30*time.Second)
	t.Cleanup(func() { _ = pool.Close() })
	return admin, pool
}

// lignesEspace : total des lignes d'un espace dans la base partagée, lu au catalogue.
func lignesEspace(t *testing.T, admin *sql.DB, ws string) int64 {
	t.Helper()
	tables, err := sharedmove.Catalogue(context.Background(), admin)
	require.NoError(t, err)
	var total int64
	for _, tb := range tables {
		if !tb.HasWS {
			continue
		}
		var n int64
		require.NoError(t, admin.QueryRow(`SELECT COUNT(*) FROM "public"."`+tb.Name+`" WHERE workspace_id = $1`, ws).Scan(&n))
		total += n
	}
	return total
}

// Aller-retour sur les 55 tables : un espace dédié rempli par le générateur de la suite, copié vers la base partagée
// à côté d'un second espace déjà rempli, avec les mêmes identifiants. Le second espace ne bouge pas ; la comparaison
// par clé égale. Valeurs difficiles posées par UPDATE, sur des colonnes SANS CHECK (email_queue.payload, jsonb).
func TestAllerRetourSur55Tables(t *testing.T) {
	ctx := context.Background()
	admin, pool := monter(t)

	beta := func(ws string) *sql.DB {
		db, err := pool.Workspace(ws)
		require.NoError(t, err)
		return db
	}
	nBeta, err := sharedschema.RemplirEspace(ctx, admin, beta, "beta")
	require.NoError(t, err)
	require.Greater(t, nBeta, 50, "beta est rempli dans toutes les tables")
	betaAvant := lignesEspace(t, admin, "beta")
	require.Greater(t, betaAvant, int64(0))

	dedie := testpg.System(t, func(db *sql.DB) error {
		if err := database.InitializeWorkspaceDatabase(db); err != nil {
			return err
		}
		return veridianmig.ApplyToNewWorkspace(db, "plateforme")
	})
	// Une base dédiée porte encore workspace_id (automations, etc., NOT NULL) : son défaut devient l'espace.
	rows, err := dedie.QueryContext(ctx, `SELECT table_name::text FROM information_schema.columns
		WHERE table_schema = 'public' AND column_name = 'workspace_id'`)
	require.NoError(t, err)
	var avecWS []string
	for rows.Next() {
		var nom string
		require.NoError(t, rows.Scan(&nom))
		avecWS = append(avecWS, nom)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	for _, nom := range avecWS {
		_, err := dedie.ExecContext(ctx, `ALTER TABLE "public"."`+nom+`" ALTER COLUMN workspace_id SET DEFAULT 'alpha'`)
		require.NoError(t, err, nom)
	}
	// Le générateur insère par la porte normale : les déclencheurs rempliraient déjà les tables suivantes.
	// Réplique pour la seule base dédiée de ce test (comme la restauration).
	// Une seule connexion, réglée : les sessions ouvertes avant un ALTER DATABASE gardent leurs déclencheurs.
	dedie.SetMaxOpenConns(1)
	dedie.SetMaxIdleConns(1)
	_, err = dedie.ExecContext(ctx, `SET session_replication_role = replica`)
	require.NoError(t, err)
	nAlpha, err := sharedschema.RemplirEspace(ctx, dedie, func(string) *sql.DB { return dedie }, "alpha")
	require.NoError(t, err)
	require.Greater(t, nAlpha, 50, "alpha est rempli dans toutes les tables")

	difficile := `{"é":"l'O'Brien \"x\" \\ ✓","vide":"","nul":null,"tab":[1,2,null],"long":"` +
		string(bytes.Repeat([]byte("aé'"), 400)) + `"}`
	_, err = dedie.ExecContext(ctx, `UPDATE email_queue SET payload = $1`, difficile)
	require.NoError(t, err)

	var buf bytes.Buffer
	man, err := sharedmove.Exporter(ctx, dedie, "gamma", sharedmove.SourceDediee, &buf)
	require.NoError(t, err)
	var version int64
	require.NoError(t, admin.QueryRow(`SELECT COALESCE(MAX(number), 0)::bigint FROM veridian_migrations`).Scan(&version))
	// Le propriétaire restaure : la porte n'accepte pas les réglages de session de la restauration.
	bilan, err := sharedmove.Restaurer(ctx, admin, "gamma", bytes.NewReader(buf.Bytes()), sharedmove.Options{Version: version})
	if err != nil {
		t.Logf("version de l'archive %d, base partagée %d", man.Version, version)
	}
	require.NoError(t, err)
	require.Equal(t, man.Lignes, bilan.Lignes)

	// La destination est lue comme le fait l'outil : transaction du propriétaire, contexte de l'espace posé (RLS forcée).
	ctrl, err := admin.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = ctrl.ExecContext(ctx, `SET LOCAL `+sharedschema.SettingName+` = 'gamma'`)
	require.NoError(t, err)
	rep, err := sharedmove.Comparer(ctx, dedie, "", ctrl, "gamma")
	require.NoError(t, err)
	require.NoError(t, ctrl.Rollback())
	require.Equal(t, sharedmove.Identique, rep.Verdict, fmt.Sprintf("%+v", rep.Ecarts))
	require.Equal(t, betaAvant, lignesEspace(t, admin, "beta"), "le second espace est intact")
}

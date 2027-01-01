package sharedmove

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace/boot"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// archiveTest : dossier d'archive hors /tmp et hors dépôt (le dossier personnel), nettoyé à la fin du test.
func archiveTest(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	dir, err := os.MkdirTemp(home, "espace-test-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "archive.jsonl")
}

func seqDe(t *testing.T, db *sql.DB, table, col string) string {
	t.Helper()
	var s string
	require.NoError(t, db.QueryRow(`SELECT pg_get_serial_sequence($1, $2)`, "public."+table, col).Scan(&s))
	require.NotEmpty(t, s, "%s.%s a une séquence", table, col)
	return s
}

// Curseurs (a) : séquence commune à 500, espace importé jusqu'à 20000, consommateur au curseur 20000 : un message neuf
// est vu, une seule fois, et sa valeur est au-dessus du curseur.
func TestCurseurNeSautePas(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	commune := seqDe(t, m.admin, "veridian_mail_message", "seq")
	_, err := m.admin.ExecContext(ctx, `SELECT setval($1, 500)`, commune)
	require.NoError(t, err)

	src := dedie(t)
	_, err = src.ExecContext(ctx, `SELECT setval($1, 19998)`, seqDe(t, src, "veridian_mail_message", "seq"))
	require.NoError(t, err)
	remplir(t, src, "", 2, "veridian_mail_message") // messages 19999 et 20000
	var buf bytes.Buffer
	man, err := Exporter(ctx, src, "alpha", SourceDediee, &buf)
	require.NoError(t, err)
	alpha, err := m.pool.Workspace("alpha")
	require.NoError(t, err)
	_, err = Restaurer(ctx, alpha, "alpha", bytes.NewReader(buf.Bytes()), Options{Version: man.Version})
	require.NoError(t, err)

	const curseur = 20000
	var avant int64
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message WHERE workspace_id = 'alpha' AND seq > $1`, curseur).Scan(&avant))
	require.Zero(t, avant, "rien au-delà du curseur avant le message neuf")
	require.NoError(t, copieLigne(alpha, "alpha", "veridian_mail_message"))
	var apres int64
	var neuf int64
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*), COALESCE(MAX(seq), 0) FROM veridian_mail_message WHERE workspace_id = 'alpha' AND seq > $1`, curseur).Scan(&apres, &neuf))
	require.Equal(t, int64(1), apres, "le message neuf est vu une fois")
	require.Greater(t, neuf, int64(curseur))
}

// Curseurs (b) : séquence commune à 50000, espace importé jusqu'à 199 : la séquence ne recule pas.
func TestSequenceNeRecullePas(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	commune := seqDe(t, m.admin, "veridian_mail_message", "seq")
	_, err := m.admin.ExecContext(ctx, `SELECT setval($1, 50000)`, commune)
	require.NoError(t, err)
	src := dedie(t)
	_, err = src.ExecContext(ctx, `SELECT setval($1, 197)`, seqDe(t, src, "veridian_mail_message", "seq"))
	require.NoError(t, err)
	remplir(t, src, "", 2, "veridian_mail_message")
	var buf bytes.Buffer
	man, err := Exporter(ctx, src, "beta", SourceDediee, &buf)
	require.NoError(t, err)
	beta, err := m.pool.Workspace("beta")
	require.NoError(t, err)
	_, err = Restaurer(ctx, beta, "beta", bytes.NewReader(buf.Bytes()), Options{Version: man.Version})
	require.NoError(t, err)
	var suivant int64
	require.NoError(t, m.admin.QueryRow(`SELECT nextval($1)`, commune).Scan(&suivant))
	require.Greater(t, suivant, int64(50000), "la séquence commune n'a pas reculé")
}

// Curseurs (c) : deux espaces portent les mêmes numéros ; chacun garde ses lignes, la comparaison reste stricte.
func TestDeuxEspacesMemesSeq(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	for _, ws := range []string{"gamma1", "gamma2"} {
		src := dedie(t)
		_, err := src.ExecContext(ctx, `SELECT setval($1, 19998)`, seqDe(t, src, "veridian_mail_message", "seq"))
		require.NoError(t, err)
		remplir(t, src, "", 2, "veridian_mail_message")
		var buf bytes.Buffer
		man, err := Exporter(ctx, src, ws, SourceDediee, &buf)
		require.NoError(t, err)
		db, err := m.pool.Workspace(ws)
		require.NoError(t, err)
		_, err = Restaurer(ctx, db, ws, bytes.NewReader(buf.Bytes()), Options{Version: man.Version})
		require.NoError(t, err)
		rep, err := Comparer(ctx, src, "", db, ws)
		require.NoError(t, err)
		require.Equal(t, Identique, rep.Verdict, "%s : %+v", ws, rep.Ecarts)
	}
}

// Curseurs (d) : une insertion concurrente d'un autre espace pendant l'avancée : aucune erreur, aucune collision dans
// un même espace, aucun recul.
func TestInsertionConcurrenteDuSetval(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	_, err := src.ExecContext(ctx, `SELECT setval($1, 19998)`, seqDe(t, src, "veridian_mail_message", "seq"))
	require.NoError(t, err)
	remplir(t, src, "", 2, "veridian_mail_message")
	var buf bytes.Buffer
	man, err := Exporter(ctx, src, "delta2", SourceDediee, &buf)
	require.NoError(t, err)
	beta, err := m.pool.Workspace("beta2")
	require.NoError(t, err)
	remplir(t, beta, "beta2", 2, "veridian_mail_message")

	errs := make(chan error, 40)
	go func() {
		for i := 0; i < 30; i++ {
			errs <- copieLigne(beta, "beta2", "veridian_mail_message")
		}
		close(errs)
	}()
	delta, err := m.pool.Workspace("delta2")
	require.NoError(t, err)
	_, err = Restaurer(ctx, delta, "delta2", bytes.NewReader(buf.Bytes()), Options{Version: man.Version})
	require.NoError(t, err)
	for e := range errs {
		require.NoError(t, e)
	}
	for _, ws := range []string{"beta2", "delta2"} {
		var doublons int64
		require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) - COUNT(DISTINCT seq) FROM veridian_mail_message WHERE workspace_id = $1`, ws).Scan(&doublons))
		require.Zero(t, doublons, "%s : aucune collision de numéro dans un espace", ws)
	}
	var plusGrand, suivant int64
	require.NoError(t, m.admin.QueryRow(`SELECT MAX(seq) FROM veridian_mail_message`).Scan(&plusGrand))
	require.NoError(t, m.admin.QueryRow(`SELECT nextval($1)`, seqDe(t, m.admin, "veridian_mail_message", "seq")).Scan(&suivant))
	require.Greater(t, suivant, plusGrand, "la séquence est au-delà de tout numéro donné")
}

// Clé unique : dans la base partagée, toute contrainte ou index unique qui porte une colonne à séquence porte aussi
// workspace_id. Lu au catalogue, toutes les tables.
func TestSerieDansCleUniqueAvecWorkspace(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	tables, err := Catalogue(ctx, m.admin)
	require.NoError(t, err)
	serie := map[string]bool{}
	for _, tb := range tables {
		for _, c := range tb.Columns {
			if c.Serial {
				serie[tb.Name+"."+c.Name] = true
			}
		}
	}
	require.NotEmpty(t, serie)
	rows, err := m.admin.QueryContext(ctx, `SELECT c.relname::text, ARRAY(SELECT a.attname::text FROM unnest(i.indkey::int2[]) k(n)
		JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.n)
		FROM pg_index i JOIN pg_class c ON c.oid = i.indrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND i.indisunique`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var table string
		var cols pq.StringArray
		require.NoError(t, rows.Scan(&table, &cols))
		porte := false
		for _, c := range cols {
			if serie[table+"."+c] {
				porte = true
			}
		}
		if porte {
			require.True(t, contient(cols, WorkspaceColumn), "%s : unique %v porte une séquence sans workspace_id", table, cols)
		}
	}
	require.NoError(t, rows.Err())
}

// Gel qui se lève seul : l'outil meurt après le gel. Le gel tient tant que le bail vit, puis tombe à l'échéance.
func TestGelSeLeveSeul(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	remplir(t, src, "", 2, "email_queue")
	nom, err := nomBase(ctx, src)
	require.NoError(t, err)
	_, err = Deplacer(ctx, Deplacement{Ws: "omega", Dediee: src, DedieeAdm: src, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: archiveTest(t), Duree: time.Second,
		etape: func(n string) bool { return n == "apres_gel" }})
	require.Error(t, err)
	_, err = src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.Error(t, err, "outil mort : le gel tient encore")
	time.Sleep(2 * time.Second)
	levés, err := LeverGelsExpires(ctx, m.sys, func(string) (*sql.DB, error) { return src, nil })
	require.NoError(t, err)
	require.Equal(t, []string{nom}, levés)
	_, err = src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.NoError(t, err, "gel levé à l'échéance : la base dédiée réécrit")
}

// Outil lent : un bail expiré ne bascule jamais, même si l'outil est encore vivant. Rien n'est placé, rien ne reste
// copié, la base dédiée reprend ses écritures.
func TestBailPerduRefuseLaBascule(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	remplir(t, src, "", 2, "email_queue")
	_, err := Deplacer(ctx, Deplacement{Ws: "psi", Dediee: src, DedieeAdm: src, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: archiveTest(t), Duree: time.Second,
		etape: func(n string) bool {
			if n == "avant_bascule" {
				_, _ = m.sys.ExecContext(ctx, `UPDATE veridian_espace_bail SET echeance = now() - interval '1 second' WHERE workspace_id = 'psi'`)
				time.Sleep(700 * time.Millisecond)
			}
			return false
		}})
	require.ErrorIs(t, err, ErrBailPerdu)
	var place int
	require.NoError(t, m.sys.QueryRow(`SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = 'psi'`).Scan(&place))
	require.Zero(t, place, "aucun placement posé")
	require.Zero(t, compteurs(t, m.admin, "psi", true)["contacts"], "la copie partielle est effacée")
	_, err = src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.NoError(t, err, "l'échec rend la base dédiée écrivable")
}

// Déplacement complet : gel, copie, contrôles, bascule, base dédiée gelée après coup.
func TestDeplacerAller(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	remplir(t, src, "", 2)
	res, err := Deplacer(ctx, Deplacement{Ws: "theta", Dediee: src, DedieeAdm: src, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: archiveTest(t)})
	require.NoError(t, err)
	require.Equal(t, Identique, res.Verdict)
	require.NotEmpty(t, res.Retour)
	var place int
	require.NoError(t, m.sys.QueryRow(`SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = 'theta'`).Scan(&place))
	require.Equal(t, 1, place)
	_, err = src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.Error(t, err, "après bascule, la base dédiée reste gelée")
}

// copieLigne : une ligne de la table, copiée avec une clé texte changée ; la colonne à séquence revient à sa valeur
// par défaut (nextval). Retourne l'erreur (utilisable depuis une goroutine).
func copieLigne(db Querier, ws, table string) error {
	ctx := context.Background()
	tables, err := Catalogue(ctx, db)
	if err != nil {
		return err
	}
	var tb Table
	for _, t := range tables {
		if t.Name == table {
			tb = t
		}
	}
	if tb.Name == "" || len(tb.PK) == 0 {
		return fmt.Errorf("table %s introuvable ou sans clé", table)
	}
	var cols, sel []string
	for _, c := range tb.Columns {
		if c.Serial {
			continue
		}
		cols = append(cols, pq.QuoteIdentifier(c.Name))
		if contient(tb.PK, c.Name) {
			if !isTexte(c.Type) {
				return fmt.Errorf("%s.%s : clé non textuelle", table, c.Name)
			}
			sel = append(sel, pq.QuoteIdentifier(c.Name)+` || '-c' || md5(random()::text)`)
		} else {
			sel = append(sel, pq.QuoteIdentifier(c.Name))
		}
	}
	q := `INSERT INTO ` + quoteTable(table) + ` (` + strings.Join(append(cols, wsCol(tb)...), ", ") + `) SELECT ` +
		strings.Join(append(sel, wsVal(tb)...), ", ") + ` FROM ` + quoteTable(table)
	var args []any
	if tb.HasWS {
		q += ` WHERE ` + pq.QuoteIdentifier(WorkspaceColumn) + ` = $1`
		args = append(args, ws)
	}
	_, err = db.ExecContext(ctx, q+` LIMIT 1`, args...)
	return err
}

func wsCol(tb Table) []string {
	if tb.HasWS {
		return []string{pq.QuoteIdentifier(WorkspaceColumn)}
	}
	return nil
}

func wsVal(tb Table) []string {
	if tb.HasWS {
		return []string{"$1"}
	}
	return nil
}

// monde : une base partagée montée par le code de production (boot.Prepare, droits du rôle applicatif, droit SET sur
// session_replication_role), un rôle propriétaire et un rôle applicatif, et une base système de placement.
type monde struct {
	admin   *sql.DB        // base partagée, superutilisateur : il voit tout, c'est lui qui juge
	pool    *tenantdb.Pool // rôle de déplacement (notifuse_deplace) : seul rôle qui peut suspendre les déclencheurs
	appPool *tenantdb.Pool // rôle qui sert les clients (notifuse_app) : ne doit jamais pouvoir suspendre
	sys     *sql.DB
	app     string
	deplace string
}

func monter(t *testing.T) *monde {
	t.Helper()
	ctx := context.Background()
	base, err := url.Parse(testpg.DSN(t))
	require.NoError(t, err)
	admin := testpg.System(t, func(*sql.DB) error { return nil })
	var name string
	require.NoError(t, admin.QueryRow(`SELECT current_database()`).Scan(&name))
	n := time.Now().UnixNano()
	owner, app, deplace := fmt.Sprintf("proprio_%d", n), fmt.Sprintf("appli_%d", n), fmt.Sprintf("deplace_%d", n)
	t.Cleanup(func() {
		_, _ = admin.Exec(`REASSIGN OWNED BY ` + owner + ` TO CURRENT_USER`)
		_, _ = admin.Exec(`DROP OWNED BY ` + owner + `, ` + app + `, ` + deplace)
		_, _ = admin.Exec(`DROP ROLE ` + owner + `, ` + app + `, ` + deplace)
	})
	for _, q := range []string{
		`CREATE ROLE ` + owner + ` LOGIN PASSWORD 'x'`, `CREATE ROLE ` + app + ` LOGIN PASSWORD 'x'`,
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
	ownerDB.SetMaxOpenConns(1) // comme VeridianSharedOwner : le verrou de session tient sur une seule connexion
	t.Cleanup(func() { _ = ownerDB.Close() })
	_, err = boot.Prepare(ctx, ownerDB, app, veridianmig.Default, nil)
	require.NoError(t, err)
	// Le rôle de déplacement reçoit les droits de table comme le rôle applicatif, et le seul droit SET.
	require.NoError(t, sharedschema.GrantAppRole(ctx, ownerDB, deplace))
	require.NoError(t, GrantRestore(ctx, admin, deplace))
	_, err = admin.ExecContext(ctx, `REVOKE SET ON PARAMETER session_replication_role FROM `+pq.QuoteIdentifier(app))
	require.NoError(t, err)

	c, err := pq.NewConnector(dsn(deplace))
	require.NoError(t, err)
	pool := tenantdb.NewPool(c, 10, 5, time.Minute, 30*time.Second)
	t.Cleanup(func() { _ = pool.Close() })
	ca, err := pq.NewConnector(dsn(app))
	require.NoError(t, err)
	appPool := tenantdb.NewPool(ca, 4, 2, time.Minute, 30*time.Second)
	t.Cleanup(func() { _ = appPool.Close() })

	sys := testpg.System(t, func(db *sql.DB) error {
		for _, s := range sharedspace.Statements {
			if _, err := db.Exec(s); err != nil {
				return err
			}
		}
		return nil
	})
	return &monde{admin: admin, pool: pool, appPool: appPool, sys: sys, app: app, deplace: deplace}
}

// dedie : la base d'un espace à lui, montée par le code de production des bases dédiées, et vide.
func dedie(t *testing.T) *sql.DB {
	t.Helper()
	return testpg.System(t, func(db *sql.DB) error {
		if err := database.InitializeWorkspaceDatabase(db); err != nil {
			return err
		}
		return veridianmig.ApplyToNewWorkspace(db, "plateforme")
	})
}

func version(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var v int64
	require.NoError(t, db.QueryRow(`SELECT COALESCE(MAX(number), 0)::bigint FROM veridian_migrations`).Scan(&v))
	return v
}

func somme[V int | int64](m map[string]V) int64 {
	var n int64
	for _, v := range m {
		n += int64(v)
	}
	return n
}

// coupure : un lecteur qui échoue après `limite` octets, comme une connexion qui tombe au milieu de la copie.
type coupure struct {
	r      io.Reader
	limite int
	lu     int
}

func (c *coupure) Read(p []byte) (int, error) {
	if c.lu >= c.limite {
		return 0, errors.New("coupure simulée au milieu de la copie")
	}
	if rest := c.limite - c.lu; len(p) > rest {
		p = p[:rest]
	}
	n, err := c.r.Read(p)
	c.lu += n
	return n, err
}

// Aller-retour : un espace dédié rempli dans TOUTES les tables lues au catalogue, copié vers la base partagée à côté d'un
// second espace déjà là, avec les mêmes identifiants. Le second espace ne bouge pas ; la comparaison par clé égale.
func TestAllerRetourComplet(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	inseres := remplir(t, src, "", 2)
	require.Greater(t, len(inseres), 50, "la base a toutes ses tables")
	for table, n := range inseres {
		require.Equal(t, 2, n, table)
	}
	beta, err := m.pool.Workspace("beta")
	require.NoError(t, err)
	remplir(t, beta, "beta", 2)
	betaAvant := compteurs(t, m.admin, "beta", true)

	var buf bytes.Buffer
	man, err := Exporter(ctx, src, "alpha", SourceDediee, &buf)
	require.NoError(t, err)
	require.Equal(t, somme(inseres), man.Lignes)
	require.Equal(t, version(t, src), man.Version, "la version du schéma voyage dans l'archive")

	alpha, err := m.pool.Workspace("alpha")
	require.NoError(t, err)
	bilan, err := Restaurer(ctx, alpha, "alpha", bytes.NewReader(buf.Bytes()), Options{Version: version(t, m.admin)})
	require.NoError(t, err)
	require.Equal(t, man.Lignes, bilan.Lignes)

	rep, err := Comparer(ctx, src, "", alpha, "alpha")
	require.NoError(t, err)
	require.Equal(t, Identique, rep.Verdict, fmt.Sprintf("%+v", rep.Ecarts))
	require.Equal(t, man.Lignes, rep.Lignes)

	require.Equal(t, betaAvant, compteurs(t, m.admin, "beta", true), "le second espace est intact")
	require.Equal(t, somme(compteurs(t, src, "", false)), man.Lignes)
}

// Coupure au milieu puis reprise : la restauration échoue net ; la reprise saute les tables complètes, refait les autres,
// et la comparaison égale (pas de doublon, pas de trou).
func TestCoupureEtReprise(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	remplir(t, src, "", 2)
	var buf bytes.Buffer
	man, err := Exporter(ctx, src, "gamma", SourceDediee, &buf)
	require.NoError(t, err)

	gamma, err := m.pool.Workspace("gamma")
	require.NoError(t, err)
	_, err = Restaurer(ctx, gamma, "gamma", &coupure{r: bytes.NewReader(buf.Bytes()), limite: buf.Len() * 2 / 3}, Options{Version: man.Version})
	require.Error(t, err, "une copie coupée ne réussit pas")

	bilan, err := Restaurer(ctx, gamma, "gamma", bytes.NewReader(buf.Bytes()), Options{Version: man.Version, Reprendre: true})
	require.NoError(t, err)
	sautees := 0
	for _, r := range bilan.Tables {
		if r.Sautee {
			sautees++
		}
	}
	require.Greater(t, sautees, 0, "les tables complètes avant la coupure sont sautées")
	require.Less(t, sautees, len(bilan.Tables), "la coupure a touché une table en cours")

	rep, err := Comparer(ctx, src, "", gamma, "gamma")
	require.NoError(t, err)
	require.Equal(t, Identique, rep.Verdict, fmt.Sprintf("%+v", rep.Ecarts))

	// Sans reprise, un espace non vide est refusé : rien n'est écrit par-dessus.
	_, err = Restaurer(ctx, gamma, "gamma", bytes.NewReader(buf.Bytes()), Options{Version: man.Version})
	require.Error(t, err)
}

// Déclencheurs : la restauration ne fait naître ni événement, ni webhook, ni inscription. Témoin négatif : sans la
// suspension, la même copie en fait naître. Et sans le droit SET, la restauration refuse net.
func TestTriggersNeTirentPas(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	remplir(t, src, "", 2)
	srcCompte := compteurs(t, src, "", false)

	var buf bytes.Buffer
	man, err := Exporter(ctx, src, "delta", SourceDediee, &buf)
	require.NoError(t, err)
	delta, err := m.pool.Workspace("delta")
	require.NoError(t, err)

	// Sans le droit SET sur session_replication_role : refus, et aucune ligne écrite.
	_, err = m.admin.ExecContext(ctx, `REVOKE SET ON PARAMETER session_replication_role FROM `+pq.QuoteIdentifier(m.deplace))
	require.NoError(t, err)
	_, err = Restaurer(ctx, delta, "delta", bytes.NewReader(buf.Bytes()), Options{Version: man.Version})
	require.Error(t, err, "sans le droit de suspendre les déclencheurs, rien ne se copie")
	require.Zero(t, compteurs(t, m.admin, "delta", true)["contacts"], "refus net : aucune ligne écrite")
	require.NoError(t, GrantRestore(ctx, m.admin, m.deplace))

	// Le rôle qui sert les clients ne peut pas suspendre les déclencheurs, même dans une transaction.
	atx, err := m.appPool.Workspace("delta")
	require.NoError(t, err)
	_, err = atx.ExecContext(ctx, `SELECT 1`)
	require.NoError(t, err)
	tx, err := atx.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, Suppression)
	require.Error(t, err, "notifuse_app ne peut pas suspendre les déclencheurs")
	_ = tx.Rollback()

	// Avec le droit : aucun événement, webhook ni inscription en trop.
	_, err = Restaurer(ctx, delta, "delta", bytes.NewReader(buf.Bytes()), Options{Version: man.Version})
	require.NoError(t, err)

	apres := compteurs(t, m.admin, "delta", true)
	for _, table := range []string{"contact_timeline", "webhook_deliveries", "contact_automations", "contacts"} {
		require.Equal(t, srcCompte[table], apres[table], "%s : aucune ligne en trop", table)
	}
	rep, err := Comparer(ctx, src, "", delta, "delta")
	require.NoError(t, err)
	require.Equal(t, Identique, rep.Verdict, fmt.Sprintf("%+v", rep.Ecarts))

	// Témoin négatif : sans la suspension, les inscriptions de contacts font naître des événements en trop.
	var buf2 bytes.Buffer
	_, err = Exporter(ctx, src, "temoin", SourceDediee, &buf2)
	require.NoError(t, err)
	sans := Suppression
	Suppression = ""
	defer func() { Suppression = sans }()
	temoin, err := m.pool.Workspace("temoin")
	require.NoError(t, err)
	_, err = Restaurer(ctx, temoin, "temoin", bytes.NewReader(buf2.Bytes()), Options{Version: man.Version})
	require.NoError(t, err)
	tem := compteurs(t, m.admin, "temoin", true)
	require.Greater(t, tem["contact_timeline"], srcCompte["contact_timeline"],
		"témoin : sans suspension, la copie fait naître des événements : le test sait voir l'effet")

	// RLS sous replica : dans le contexte de delta, aucune ligne de temoin n'est vue ni modifiée.
	vu, err := m.pool.Workspace("delta")
	require.NoError(t, err)
	rtx, err := vu.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = rtx.ExecContext(ctx, Suppression)
	require.NoError(t, err)
	var visibles int64
	require.NoError(t, rtx.QueryRowContext(ctx, `SELECT COUNT(*) FROM contacts WHERE workspace_id = 'temoin'`).Scan(&visibles))
	require.NotZero(t, tem["contacts"], "temoin a des lignes à protéger")
	require.Zero(t, visibles, "replica ne contourne pas la protection par ligne")
	_, err = rtx.ExecContext(ctx, `UPDATE contacts SET first_name = 'pirate' WHERE workspace_id = 'temoin'`)
	require.NoError(t, err)
	require.NoError(t, rtx.Commit())
	var pirates int64
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM contacts WHERE first_name = 'pirate'`).Scan(&pirates))
	require.Zero(t, pirates, "la mise à jour sous replica n'a touché aucune ligne d'un autre espace")
}

// Comparaison rouge : une ligne retirée, une valeur changée, une ligne en trop. Chacune est vue, et le verdict est 1.
func TestComparaisonRouge(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	remplir(t, src, "", 2)
	var buf bytes.Buffer
	man, err := Exporter(ctx, src, "epsilon", SourceDediee, &buf)
	require.NoError(t, err)
	db, err := m.pool.Workspace("epsilon")
	require.NoError(t, err)
	_, err = Restaurer(ctx, db, "epsilon", bytes.NewReader(buf.Bytes()), Options{Version: man.Version})
	require.NoError(t, err)

	rep, err := Comparer(ctx, src, "", db, "epsilon")
	require.NoError(t, err)
	require.Equal(t, Identique, rep.Verdict, "avant la casse : vert")

	// Une feuille (table que personne ne référence) : on retire une ligne.
	tables, err := Catalogue(ctx, db)
	require.NoError(t, err)
	referencee := map[string]bool{}
	for _, tb := range tables {
		for _, f := range tb.FKs {
			referencee[f.Parent] = true
		}
	}
	feuille := ""
	for _, tb := range tables {
		if !referencee[tb.Name] && tb.Name != "contacts" && compteurs(t, m.admin, "epsilon", true)[tb.Name] > 0 {
			feuille = tb.Name
			break
		}
	}
	require.NotEmpty(t, feuille, "il existe une feuille à casser")
	_, err = db.ExecContext(ctx, `DELETE FROM `+quoteTable(feuille)+` WHERE ctid IN (SELECT ctid FROM `+quoteTable(feuille)+` WHERE workspace_id = $1 LIMIT 1)`, "epsilon")
	require.NoError(t, err)

	// Une valeur changée.
	_, err = db.ExecContext(ctx, `UPDATE contacts SET first_name = 'modifié' WHERE workspace_id = $1 AND email = (SELECT MIN(email) FROM contacts WHERE workspace_id = $1)`, "epsilon")
	require.NoError(t, err)

	// Une ligne en trop : une copie de contacts avec une autre adresse.
	cols := []string{}
	sel := []string{}
	for _, c := range tables {
		if c.Name != "contacts" {
			continue
		}
		for _, col := range c.Columns {
			cols = append(cols, pq.QuoteIdentifier(col.Name))
			if col.Name == "email" {
				sel = append(sel, "'nouveau@exemple.fr'")
			} else {
				sel = append(sel, pq.QuoteIdentifier(col.Name))
			}
		}
	}
	cols = append(cols, pq.QuoteIdentifier(WorkspaceColumn))
	sel = append(sel, "$1")
	_, err = db.ExecContext(ctx, `INSERT INTO contacts (`+joinComma(cols)+`) SELECT `+joinComma(sel)+` FROM contacts WHERE workspace_id = $1 AND email = (SELECT MIN(email) FROM contacts WHERE workspace_id = $1)`, "epsilon")
	require.NoError(t, err)

	rep, err = Comparer(ctx, src, "", db, "epsilon")
	require.NoError(t, err)
	require.Equal(t, Different, rep.Verdict)
	var retirees, enTrop, changees int64
	for _, e := range rep.Ecarts {
		retirees += e.Manquantes
		enTrop += e.EnTrop
		changees += e.Differentes
	}
	require.GreaterOrEqual(t, retirees, int64(1), "la ligne retirée se voit")
	require.GreaterOrEqual(t, enTrop, int64(1), "la ligne en trop se voit")
	require.GreaterOrEqual(t, changees, int64(1), "la valeur changée se voit")
	var nomme bool
	for _, e := range rep.Ecarts {
		for _, x := range e.Exemples {
			if bytes.Contains([]byte(x), []byte("first_name")) {
				nomme = true
			}
		}
	}
	require.True(t, nomme, "l'écart nomme la colonne changée")
}

func joinComma(s []string) string {
	out := ""
	for i, v := range s {
		if i > 0 {
			out += ", "
		}
		out += v
	}
	return out
}

// Chemin : relatif refusé, dossier temporaire refusé (données personnelles).
func TestCheminArchive(t *testing.T) {
	_, err := CheminArchive("archive.jsonl")
	require.Error(t, err)
	_, err = CheminArchive(filepath.Join(t.TempDir(), "archive.jsonl"))
	require.Error(t, err, "jamais dans le dossier temporaire")
	_, err = CheminArchive("")
	require.Error(t, err)
}

// Déplacement refusé pendant un envoi : rien n'est copié, rien n'est placé.
func TestDeplacerRefuseLEnvoi(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	remplir(t, src, "", 2)
	_, err := src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.NoError(t, err)
	res, err := Deplacer(ctx, Deplacement{Ws: "zeta", Dediee: src, DedieeAdm: src, Partagee: m.pool, Systeme: m.sys,
		Admin: m.admin, Archive: "/home/archive-inexistante-zeta.jsonl"})
	require.ErrorIs(t, err, ErrEnEnvoi)
	require.Equal(t, NonAbouti, res.Verdict)
	var place int
	require.NoError(t, m.sys.QueryRow(`SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = 'zeta'`).Scan(&place))
	require.Zero(t, place)
}

// Gel réel : la base dédiée refuse les écritures une fois gelée (y compris pour les connexions existantes), et le dégel
// les rend à nouveau possibles.
func TestGelReel(t *testing.T) {
	ctx := context.Background()
	src := dedie(t)
	remplir(t, src, "", 2)
	nom, err := nomBase(ctx, src)
	require.NoError(t, err)
	liberer, err := geler(ctx, src, nom)
	require.NoError(t, err)
	require.NoError(t, liberer())
	_, err = src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.Error(t, err, "gelée : une écriture doit échouer")
	require.NoError(t, degeler(ctx, src, nom))
	_, err = src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.NoError(t, err, "dégelée : l'écriture repasse")
}

// Clés étrangères : la restauration ne les fait pas respecter (replica les coupe) ; le contrôle d'orphelins les voit.
func TestOrphelinsRougissent(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	remplir(t, src, "", 2)
	var buf bytes.Buffer
	man, err := Exporter(ctx, src, "kappa", SourceDediee, &buf)
	require.NoError(t, err)
	kappa, err := m.pool.Workspace("kappa")
	require.NoError(t, err)
	_, err = Restaurer(ctx, kappa, "kappa", bytes.NewReader(buf.Bytes()), Options{Version: man.Version})
	require.NoError(t, err)

	orph, total, err := Orphelins(ctx, kappa, "kappa")
	require.NoError(t, err)
	require.Zero(t, total, "après une copie saine : aucun orphelin, %v", orph)

	// Casse : un parent supprimé sous replica (contrôles de clés coupés), alors que ses enfants le référencent.
	tables, err := Catalogue(ctx, m.admin)
	require.NoError(t, err)
	cassé := false
	for _, tb := range tables {
		for _, f := range tb.FKs {
			if cassé || !tb.HasWS || f.Parent == tb.Name {
				continue
			}
			var parent Table
			for _, p := range tables {
				if p.Name == f.Parent {
					parent = p
				}
			}
			cols := []string{}
			for _, c := range f.ParentCol {
				cols = append(cols, pq.QuoteIdentifier(c))
			}
			childCols := []string{}
			for _, c := range f.Cols {
				childCols = append(childCols, pq.QuoteIdentifier(c))
			}
			tx, err := m.admin.BeginTx(ctx, nil)
			require.NoError(t, err)
			_, err = tx.ExecContext(ctx, `SET LOCAL session_replication_role = 'replica'`)
			require.NoError(t, err)
			res, err := tx.ExecContext(ctx, `DELETE FROM `+quoteTable(parent.Name)+` WHERE (`+joinComma(cols)+`) IN (SELECT `+joinComma(childCols)+` FROM `+quoteTable(tb.Name)+` WHERE workspace_id = 'kappa')`)
			require.NoError(t, err)
			n, _ := res.RowsAffected()
			require.NoError(t, tx.Commit())
			if n > 0 {
				cassé = true
			}
		}
	}
	require.True(t, cassé, "une clé étrangère a pu être cassée pour le test")
	_, total, err = Orphelins(ctx, kappa, "kappa")
	require.NoError(t, err)
	require.Greater(t, total, int64(0), "le contrôle d'orphelins voit la clé cassée")
}

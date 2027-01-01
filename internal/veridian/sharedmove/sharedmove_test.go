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
	messagesManuels(t, src, "", "src", 2) // messages 19999 et 20000
	var buf bytes.Buffer
	man, err := Exporter(ctx, src, "alpha", SourceDediee, &buf)
	require.NoError(t, err)
	alpha, err := m.pool.Workspace("alpha")
	require.NoError(t, err)
	_, err = Restaurer(ctx, m.proprio, "alpha", bytes.NewReader(buf.Bytes()), Options{Version: man.Version, Ecriture: m.deplaceDB})
	require.NoError(t, err)

	const curseur = 20000
	var avant int64
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message WHERE workspace_id = 'alpha' AND seq > $1`, curseur).Scan(&avant))
	require.Zero(t, avant, "rien au-delà du curseur avant le message neuf")
	require.NoError(t, insereMessage(alpha, "alpha", "neuf-1"))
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
	messagesManuels(t, src, "", "src", 2)
	var buf bytes.Buffer
	man, err := Exporter(ctx, src, "beta", SourceDediee, &buf)
	require.NoError(t, err)
	beta, err := m.pool.Workspace("beta")
	require.NoError(t, err)
	_, err = Restaurer(ctx, m.proprio, "beta", bytes.NewReader(buf.Bytes()), Options{Version: man.Version, Ecriture: m.deplaceDB})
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
		messagesManuels(t, src, "", ws+"-src", 2)
		var buf bytes.Buffer
		man, err := Exporter(ctx, src, ws, SourceDediee, &buf)
		require.NoError(t, err)
		db, err := m.pool.Workspace(ws)
		require.NoError(t, err)
		_, err = Restaurer(ctx, m.proprio, ws, bytes.NewReader(buf.Bytes()), Options{Version: man.Version, Ecriture: m.deplaceDB})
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
	messagesManuels(t, src, "", "src", 2)
	var buf bytes.Buffer
	man, err := Exporter(ctx, src, "delta2", SourceDediee, &buf)
	require.NoError(t, err)
	beta, err := m.pool.Workspace("beta2")
	require.NoError(t, err)
	messagesManuels(t, beta, "beta2", "beta", 2)

	errs := make(chan error, 40)
	go func() {
		for i := 0; i < 30; i++ {
			errs <- insereMessage(beta, "beta2", fmt.Sprintf("conc-%03d", i))
		}
		close(errs)
	}()
	delta, err := m.pool.Workspace("delta2")
	require.NoError(t, err)
	_, err = Restaurer(ctx, m.proprio, "delta2", bytes.NewReader(buf.Bytes()), Options{Version: man.Version, Ecriture: m.deplaceDB})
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
	fileManuelle(t, src, 2)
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
	// une ligne : l'espace n'est pas vide (un espace vide est refusé avant le bail). La file reste vide : le bail seul est en cause.
	require.NoError(t, insereMessage(src, "", "src-bail"))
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
	// deplaceDB : le rôle de déplacement, connexion directe (ni la porte) : écrit les restaurations dans la partagée.
	deplaceDB *sql.DB
	// proprio : le propriétaire COMME EN PRODUCTION (ni superutilisateur, ni BYPASSRLS) : la RLS forcée le
	// s'applique. Il sert à l'outil ; admin ne sert qu'à juger.
	proprio *sql.DB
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
	require.NoError(t, testpg.FermerPublic(ctx, admin, owner, sharedschema.FonctionsFermees)) // le rôle applicatif ferme, comme en production
	_, err = boot.Prepare(ctx, ownerDB, app, veridianmig.Default, nil)
	require.NoError(t, err)
	// Le rôle de déplacement reçoit les droits de table comme le rôle applicatif, et le seul droit SET.
	require.NoError(t, sharedschema.GrantAppRole(ctx, ownerDB, deplace))
	require.NoError(t, GrantRestore(ctx, admin, deplace))
	// Le propriétaire n'a PAS le droit SET : la restauration passe par le rôle de déplacement (fiche 128).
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
		for _, s := range append(append(append([]string{}, sharedspace.Statements...), BailStatements...), RetourStatements...) {
			if _, err := db.Exec(s); err != nil {
				return err
			}
		}
		return nil
	})
	proprioDB, err := sql.Open("postgres", dsn(owner))
	require.NoError(t, err)
	t.Cleanup(func() { _ = proprioDB.Close() })
	deplaceDB, err := sql.Open("postgres", dsn(deplace))
	require.NoError(t, err)
	t.Cleanup(func() { _ = deplaceDB.Close() })
	return &monde{admin: admin, pool: pool, appPool: appPool, sys: sys, app: app, deplace: deplace, proprio: proprioDB, deplaceDB: deplaceDB}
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
	fileManuelle(t, src, 2)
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
	fileManuelle(t, src, 2)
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

// Dégel : une session ouverte PENDANT le gel ne doit plus servir après le dégel (elle garde la lecture seule et
// ferait repartir un message). Vu rouge avec un dégel qui se contente du RESET.
func TestDegelCoupeLesSessions(t *testing.T) {
	ctx := context.Background()
	src := dedie(t)
	nom, err := nomBase(ctx, src)
	require.NoError(t, err)
	liberer, err := geler(ctx, src, nom)
	require.NoError(t, err)
	require.NoError(t, liberer())
	garde, err := src.Conn(ctx) // ouverte pendant le gel : lecture seule à l'ouverture
	require.NoError(t, err)
	defer func() { _ = garde.Close() }()
	require.NoError(t, degeler(ctx, src, nom))
	var un int
	require.Error(t, garde.QueryRowContext(ctx, `SELECT 1`).Scan(&un), "après dégel, la session ouverte pendant le gel ne sert plus")
	_, err = src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.NoError(t, err, "le pool écrit après dégel")
}

// Octets : tous les octets de 0 à 255 dans une pièce jointe, plus une valeur qui ressemble à de l'hexadécimal, sont
// copiés à l'identique (la restauration lit le texte au type bytea, sans double encodage).
func TestOctetsDansPieceJointe(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	tous := make([]byte, 256)
	for i := range tous {
		tous[i] = byte(i)
	}
	_, err := src.ExecContext(ctx, `INSERT INTO message_attachments (checksum, content, content_type, size_bytes) VALUES ($1, $2, 'application/octet-stream', 256)`, "octets-0", tous)
	require.NoError(t, err)
	hexa := []byte(`\x5c783030`)
	_, err = src.ExecContext(ctx, `INSERT INTO message_attachments (checksum, content, content_type, size_bytes) VALUES ($1, $2, 'text/plain', $3)`, "hexa-1", hexa, len(hexa))
	require.NoError(t, err)
	var buf bytes.Buffer
	man, err := Exporter(ctx, src, "pj", SourceDediee, &buf)
	require.NoError(t, err)
	pj, err := m.pool.Workspace("pj")
	require.NoError(t, err)
	_, err = Restaurer(ctx, m.proprio, "pj", bytes.NewReader(buf.Bytes()), Options{Version: man.Version, Ecriture: m.deplaceDB})
	require.NoError(t, err)
	var recu []byte
	require.NoError(t, m.admin.QueryRow(`SELECT content FROM message_attachments WHERE workspace_id = 'pj' AND checksum = 'octets-0'`).Scan(&recu))
	require.Equal(t, tous, recu, "les 256 octets sont identiques")
	require.NoError(t, m.admin.QueryRow(`SELECT content FROM message_attachments WHERE workspace_id = 'pj' AND checksum = 'hexa-1'`).Scan(&recu))
	require.Equal(t, hexa, recu, "une valeur qui ressemble à de l'hexadécimal n'est pas réécrite")
}

// degelerAncien : l'ancien dégel (RESET seul, sans verrou ni coupure). Gardé ici pour reproduire le défaut.
func degelerAncien(ctx context.Context, admin *sql.DB, nom string) error {
	c, err := admin.Conn(ctx)
	if err != nil {
		return err
	}
	defer jeter(c)
	if _, err := c.ExecContext(ctx, `SET default_transaction_read_only = off`); err != nil {
		return err
	}
	_, err = c.ExecContext(ctx, `ALTER DATABASE `+quoteIdent(nom)+` RESET default_transaction_read_only`)
	return err
}

// Sensibilité : avec l'ancien dégel, la session ouverte pendant le gel SERT ENCORE : le défaut est reproduit.
func TestDegelAncienOrdreReproduitLeDefaut(t *testing.T) {
	ctx := context.Background()
	src := dedie(t)
	nom, err := nomBase(ctx, src)
	require.NoError(t, err)
	liberer, err := geler(ctx, src, nom)
	require.NoError(t, err)
	require.NoError(t, liberer())
	garde, err := src.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = garde.Close() }()
	require.NoError(t, degelerAncien(ctx, src, nom))
	var un int
	require.NoError(t, garde.QueryRowContext(ctx, `SELECT 1`).Scan(&un), "l'ancien dégel laisse la session servir")
}

// Sensibilité : un paramètre nu (chaîne Go) dans une colonne bytea est encodé en octets bruts par lib/pq : le texte
// exporté `\x…` est alors écrit deux fois. Le défaut est reproduit tel quel.
func TestParametreNuDoubleEncodage(t *testing.T) {
	ctx := context.Background()
	src := dedie(t)
	texte := `\x5c783030`
	_, err := src.ExecContext(ctx, `INSERT INTO message_attachments (checksum, content, size_bytes) VALUES ($1, $2, 1)`, "nu-1", texte)
	require.NoError(t, err)
	var recu []byte
	require.NoError(t, src.QueryRowContext(ctx, `SELECT content FROM message_attachments WHERE checksum = 'nu-1'`).Scan(&recu))
	require.Equal(t, []byte(texte), recu, "un paramètre nu écrit les octets du texte (le défaut que le cast évite)")
}

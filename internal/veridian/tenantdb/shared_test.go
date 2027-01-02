package tenantdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/Notifuse/notifuse/pkg/pgdial"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// partagee : une table isolée par la sécurité par ligne, lue par un rôle ordinaire à travers un pool de taille max.
// nu : la même base vue par l'administrateur.
func partagee(t *testing.T, max int) (pool *Pool, nu *sql.DB, espace func(string) *sql.DB) {
	t.Helper()
	role := fmt.Sprintf("appli_%d", time.Now().UnixNano())
	nu = testpg.System(t, func(db *sql.DB) error {
		_, err := db.Exec(`CREATE TABLE c (workspace_id TEXT NOT NULL DEFAULT NULLIF(current_setting('app.workspace_id', true), ''),
				email TEXT NOT NULL, n INT NOT NULL DEFAULT 0, auteur TEXT, CONSTRAINT c_pkey PRIMARY KEY (workspace_id, email),
				CONSTRAINT c_n CHECK (n < 100), CONSTRAINT c_d UNIQUE (workspace_id, email, n) DEFERRABLE INITIALLY DEFERRED);
			ALTER TABLE c ENABLE ROW LEVEL SECURITY; ALTER TABLE c FORCE ROW LEVEL SECURITY;
			CREATE POLICY p ON c USING (workspace_id = NULLIF(current_setting('app.workspace_id', true), ''));
			CREATE ROLE ` + role + ` LOGIN PASSWORD 'x'; GRANT SELECT, INSERT, UPDATE, DELETE ON c TO ` + role)
		return err
	})
	var name string
	require.NoError(t, nu.QueryRow(`SELECT current_database()`).Scan(&name))
	dsn := testpg.DSN(t)
	hote, options, _ := strings.Cut(dsn[strings.LastIndex(dsn, "@")+1:], "?")
	c, err := pgdial.Connector("postgres://" + role + ":x@" + hote[:strings.LastIndex(hote, "/")+1] + name + "?" + options)
	require.NoError(t, err)
	pool = NewPool(c, max, max, time.Minute, time.Minute)
	t.Cleanup(func() {
		_ = pool.Close()
		_, _ = nu.Exec(`DROP OWNED BY ` + role + `; DROP ROLE ` + role)
	})
	return pool, nu, func(ws string) *sql.DB {
		db, err := pool.Workspace(ws)
		require.NoError(t, err)
		db.SetMaxOpenConns(2)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
}

// Une seule vraie connexion, deux espaces qui alternent : chaque façon d'interroger lit le bon.
func TestBasePartagee_ChaqueFaconDInterrogerPorteSonEspace(t *testing.T) {
	_, _, espace := partagee(t, 1)
	a, b := espace("espace-a"), espace("espace-b")
	ctx := context.Background()
	lire := map[string]func(*sql.DB) (string, error){
		"sans argument": func(d *sql.DB) (v string, err error) { err = d.QueryRow(readCtx).Scan(&v); return },
		"avec argument": func(d *sql.DB) (v string, err error) {
			err = d.QueryRow(readCtx+` WHERE $1 = 1`, 1).Scan(&v)
			return
		},
		"préparée": func(d *sql.DB) (v string, err error) {
			s, err := d.PrepareContext(ctx, readCtx+` WHERE $1 = 1`)
			if err != nil {
				return "", err
			}
			defer s.Close()
			err = s.QueryRow(1).Scan(&v)
			return
		},
		"transaction": func(d *sql.DB) (v string, err error) {
			x, err := d.Begin()
			if err != nil {
				return "", err
			}
			defer func() { _ = x.Rollback() }()
			err = x.QueryRow(readCtx).Scan(&v)
			return
		},
		"transaction, préparée": func(d *sql.DB) (v string, err error) {
			x, err := d.Begin()
			if err != nil {
				return "", err
			}
			defer func() { _ = x.Rollback() }()
			s, err := x.Prepare(readCtx + ` WHERE $1 = 1`)
			if err != nil {
				return "", err
			}
			defer s.Close()
			err = s.QueryRow(1).Scan(&v)
			return
		},
		"connexion réservée": func(d *sql.DB) (v string, err error) {
			c, err := d.Conn(ctx)
			if err != nil {
				return "", err
			}
			defer c.Close()
			err = c.QueryRowContext(ctx, readCtx).Scan(&v)
			return
		},
	}
	for nom, f := range lire {
		for i, d := range []*sql.DB{a, b, b, a} {
			v, err := f(d)
			require.NoError(t, err, nom)
			require.Equal(t, []string{"espace-a", "espace-b", "espace-b", "espace-a"}[i], v, nom)
		}
	}
}

func TestBasePartagee_DeuxEspacesNeSeVoientPas(t *testing.T) {
	_, nu, espace := partagee(t, 1)
	a, b := espace("a"), espace("b")
	const ajoute = `INSERT INTO c (email) VALUES ($1) ON CONFLICT ON CONSTRAINT c_pkey DO UPDATE SET n = c.n + 1`
	for _, db := range []*sql.DB{a, b, a} {
		_, err := db.Exec(ajoute, "x@exemple.fr")
		require.NoError(t, err)
	}
	require.Equal(t, 1, count(t, a, `SELECT n FROM c WHERE email = $1`, "x@exemple.fr"))
	require.Equal(t, 0, count(t, b, `SELECT n FROM c WHERE email = $1`, "x@exemple.fr"))
	require.Equal(t, 1, count(t, b, `SELECT COUNT(*) FROM c`))

	r, err := b.Exec(`DELETE FROM c WHERE workspace_id = 'a'`)
	require.NoError(t, err)
	n, _ := r.RowsAffected()
	require.Zero(t, n)
	_, err = b.Exec(`INSERT INTO c (workspace_id, email) VALUES ('a', 'intrus')`)
	require.ErrorContains(t, err, "row-level security")
	_, err = b.Exec(`UPDATE c SET workspace_id = 'a', email = 'intrus'`)
	require.ErrorContains(t, err, "row-level security")
	require.Equal(t, 2, count(t, nu, `SELECT COUNT(*) FROM c`))
}

// Cent espaces, quatre connexions : aucune n'est tenue au repos, et chacun lit le sien.
func TestBasePartagee_CentEspacesPeuDeConnexions(t *testing.T) {
	pool, _, espace := partagee(t, 4)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		ws := fmt.Sprintf("ws-%d", i)
		db := espace(ws)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 5; k++ {
				if _, err := db.Exec(`INSERT INTO c (email) VALUES ($1)`, fmt.Sprint(k)); err != nil {
					t.Error(err)
					return
				}
			}
			var n int
			var vu string
			if err := db.QueryRow(`SELECT COUNT(*), MIN(workspace_id) FROM c`).Scan(&n, &vu); err != nil || n != 5 || vu != ws {
				t.Errorf("%s lit %d lignes de %q (%v)", ws, n, vu, err)
			}
		}()
	}
	wg.Wait()
	s := pool.Stats()
	require.LessOrEqual(t, s.OpenConnections, 4)
	require.Zero(t, s.InUse)
}

// Après chaque fin possible, la connexion est rendue, aucune transaction ne reste ouverte, et l'espace suivant lit le sien.
func TestBasePartagee_ConnexionToujoursRendue(t *testing.T) {
	pool, nu, espace := partagee(t, 1)
	a, b := espace("a"), espace("b")
	ctx := context.Background()
	fins := map[string]func(){
		"erreur de requête":  func() { _, _ = a.Exec(`SELECT 1/0`) },
		"erreur de lecture":  func() { var n int; _ = a.QueryRow(`SELECT 1/(3-g) FROM generate_series(1,5) g OFFSET 2`).Scan(&n) },
		"lecture abandonnée": func() { r, _ := a.Query(`SELECT generate_series(1, 5000)`); r.Next(); _ = r.Close() },
		"annulation": func() {
			c, stop := context.WithTimeout(ctx, 100*time.Millisecond)
			defer stop()
			_, _ = a.ExecContext(c, `SELECT pg_sleep(5)`)
		},
		"annulation en pleine lecture": func() {
			c, stop := context.WithCancel(ctx)
			r, _ := a.QueryContext(c, `SELECT generate_series(1, 100000)`)
			r.Next()
			stop()
			for r.Next() {
			}
			_ = r.Close()
		},
		"transaction validée": func() { x, _ := a.Begin(); _, _ = x.Exec(`SELECT 1`); _ = x.Commit() },
		"transaction en erreur": func() {
			x, _ := a.Begin()
			_, _ = x.Exec(`SELECT 1/0`)
			_ = x.Commit()
		},
		"transaction annulée par son contexte": func() {
			c, stop := context.WithCancel(ctx)
			x, _ := a.BeginTx(c, nil)
			_, _ = x.Exec(`SELECT 1`)
			stop()
			_ = x.Rollback()
		},
		"connexion réservée": func() {
			c, _ := a.Conn(ctx)
			_, _ = c.ExecContext(ctx, `SELECT 1`)
			_ = c.Close()
		},
		"ping": func() { _ = a.Ping() },
	}
	for nom, f := range fins {
		f()
		require.Eventually(t, func() bool { return pool.Stats().InUse == 0 }, 5*time.Second, 5*time.Millisecond, nom)
		require.Equal(t, 0, count(t, nu, `SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND state LIKE 'idle in transaction%'`), nom)
		var v string
		require.NoError(t, b.QueryRow(readCtx).Scan(&v), nom)
		require.Equal(t, "b", v, nom)
	}
}

// Une requête isolée reste un autocommit ordinaire, et l'erreur PostgreSQL d'origine remonte, COMMIT refusé compris.
func TestBasePartagee_ErreursEtTransactions(t *testing.T) {
	_, nu, espace := partagee(t, 1)
	a := espace("a")
	_, err := a.Exec(`INSERT INTO c (email) VALUES ('x'), ('x')`)
	var pe *pq.Error
	require.ErrorAs(t, err, &pe)
	require.Equal(t, "23505", string(pe.Code))
	require.Equal(t, 0, count(t, nu, `SELECT COUNT(*) FROM c`))
	var email string
	require.NoError(t, a.QueryRow(`INSERT INTO c (email) VALUES ('y') RETURNING email`).Scan(&email))
	require.ErrorIs(t, a.QueryRow(`SELECT email FROM c WHERE email = 'rien'`).Scan(&email), sql.ErrNoRows)

	x, err := a.Begin()
	require.NoError(t, err)
	_, err = x.Exec(`INSERT INTO c (email) VALUES ('z')`)
	require.NoError(t, err)
	require.NoError(t, x.Rollback())
	require.Equal(t, 1, count(t, a, `SELECT COUNT(*) FROM c`))

	// COPY … FROM : la porte le refuse, comme tout ce qui n'est ni lecture ni écriture (PostgreSQL le refuserait aussi sur une table protégée).
	x, err = a.Begin()
	require.NoError(t, err)
	_, err = x.Prepare(pq.CopyIn("c", "email"))
	require.ErrorIs(t, err, ErrSession)
	require.NoError(t, x.Rollback())
	require.Equal(t, 1, count(t, nu, `SELECT COUNT(*) FROM c`))
}

// Piège b (fiche 119) : une lecture ouverte pendant un envoi ne tient AUCUNE transaction, seulement une connexion.
func TestBasePartagee_LectureOuvertePendantUnEnvoi(t *testing.T) {
	pool, nu, espace := partagee(t, 2)
	a := espace("a")
	ouvertes := func() int {
		return count(t, nu, `SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND state LIKE 'idle in transaction%'`)
	}
	r, err := a.Query(`SELECT generate_series(1, 3)`)
	require.NoError(t, err)
	require.True(t, r.Next())
	time.Sleep(100 * time.Millisecond) // « l'envoi SMTP »
	require.Equal(t, 0, ouvertes())
	require.Equal(t, 1, pool.Stats().InUse)
	for r.Next() {
	}
	require.NoError(t, r.Err())
	require.Equal(t, 0, pool.Stats().InUse, "lue jusqu'au bout, elle ne tient plus rien")

	x, err := a.Begin() // la mesure sait voir une transaction ouverte
	require.NoError(t, err)
	require.Eventually(t, func() bool { return ouvertes() == 1 }, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, x.Rollback())
}

// Pool épuisé : une erreur, jamais une attente sans fin ni une requête partie sans espace.
func TestBasePartagee_PoolEpuise(t *testing.T) {
	pool, _, espace := partagee(t, 1)
	a := espace("a")
	h, err := pool.db.Conn(context.Background())
	require.NoError(t, err)
	c, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer stop()
	_, err = a.ExecContext(c, `INSERT INTO c (email) VALUES ('x')`)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, h.Close())
	require.Equal(t, 0, count(t, a, `SELECT COUNT(*) FROM c`))
}

// Bascule de la base : toutes les connexions au repos meurent d'un coup, la requête suivante passe quand même.
func TestBasePartagee_RepartApresUneBascule(t *testing.T) {
	pool, nu, espace := partagee(t, 10)
	var tenues []*sql.Conn
	for i := 0; i < 10; i++ {
		c, err := pool.db.Conn(context.Background())
		require.NoError(t, err)
		tenues = append(tenues, c)
	}
	for _, c := range tenues {
		require.NoError(t, c.Close())
	}
	require.Equal(t, 10, pool.Stats().Idle)
	couper := func() {
		_, err := nu.Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`)
		require.NoError(t, err)
	}
	couper()
	a := espace("a")
	require.Equal(t, 0, count(t, a, `SELECT COUNT(*) FROM c`), "aucune erreur pour l'appelant : le réglage perdu se rejoue")

	// La connexion portait déjà l'espace : la requête elle-même est perdue, on ne sait pas si elle a agi, l'erreur remonte. Une fois.
	couper()
	erreurs := 0
	for i := 0; i < 10; i++ {
		var n int
		if a.QueryRow(`SELECT COUNT(*) FROM c`).Scan(&n) != nil {
			erreurs++
		}
	}
	require.LessOrEqual(t, erreurs, 1)
}

// --- Pilote factice : ce que PostgreSQL ne sait pas provoquer à la demande, et le compte des allers-retours.

type faux struct {
	mu      sync.Mutex
	journal []string
	echec   map[string]error
	ouverts int
	fermes  int
}

func (f *faux) note(q string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.journal = append(f.journal, q)
	return f.echec[q]
}
func (f *faux) lu() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	j := f.journal
	f.journal = nil
	// Les deux réglages de délai posés à l'ouverture de chaque connexion physique (fiche 119, voisins) ne sont pas
	// des allers-retours de l'appelant : le relevé les écarte.
	var sans []string
	for _, q := range j {
		if !strings.HasPrefix(q, "SET statement_timeout = ") && !strings.HasPrefix(q, "SET lock_timeout = ") {
			sans = append(sans, q)
		}
	}
	return sans
}

func (f *faux) Connect(context.Context) (driver.Conn, error) { f.ouverts++; return &fauxConn{f}, nil }
func (f *faux) Driver() driver.Driver                        { return nil }

type fauxConn struct{ f *faux }

func (c *fauxConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("non") }
func (c *fauxConn) PrepareContext(context.Context, string) (driver.Stmt, error) {
	return nil, errors.New("non")
}
func (c *fauxConn) Close() error                       { c.f.fermes++; return nil }
func (c *fauxConn) Begin() (driver.Tx, error)          { return nil, errors.New("non") }
func (c *fauxConn) Ping(context.Context) error         { return nil }
func (c *fauxConn) ResetSession(context.Context) error { return nil }
func (c *fauxConn) IsValid() bool                      { return true }
func (c *fauxConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return fauxTx(*c), c.f.note("BEGIN")
}
func (c *fauxConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(1), c.f.note(q)
}
func (c *fauxConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	return fauxRows{}, c.f.note(q)
}

type fauxTx struct{ f *faux }

func (x fauxTx) Commit() error   { return x.f.note("COMMIT") }
func (x fauxTx) Rollback() error { return x.f.note("ROLLBACK") }

type fauxRows struct{}

func (fauxRows) Columns() []string         { return []string{"a"} }
func (fauxRows) Close() error              { return nil }
func (fauxRows) Next([]driver.Value) error { return io.EOF }

func fauxPool(t *testing.T, f *faux) (a, b *sql.DB, p *Pool) {
	t.Helper()
	p = NewPool(f, 1, 1, 0, 0)
	a, err := p.Workspace("a")
	require.NoError(t, err)
	b, err = p.Workspace("b")
	require.NoError(t, err)
	return a, b, p
}

// Contrat de coût : rien de plus quand l'espace ne change pas, un seul aller-retour quand il change, hors transaction.
func TestCout_UnAllerRetourSeulementAuChangementDEspace(t *testing.T) {
	f := &faux{}
	a, b, _ := fauxPool(t, f)
	exec := func(d *sql.DB, q string) { _, err := d.Exec(q); require.NoError(t, err) }
	exec(a, "SELECT 1")
	exec(a, "SELECT 2")
	require.Equal(t, []string{"SET app.workspace_id = 'a'", "SELECT 1", "SELECT 2"}, f.lu())
	exec(b, "SELECT 3")
	x, err := b.Begin()
	require.NoError(t, err)
	_, err = x.Exec("SELECT 4")
	require.NoError(t, err)
	require.NoError(t, x.Commit())
	require.Equal(t, []string{"SET app.workspace_id = 'b'", "SELECT 3", "BEGIN", "SELECT 4", "COMMIT"}, f.lu())
	x, err = a.Begin()
	require.NoError(t, err)
	require.NoError(t, x.Rollback())
	require.Equal(t, []string{"SET app.workspace_id = 'a'", "BEGIN", "ROLLBACK"}, f.lu(), "le réglage part avant la transaction : un ROLLBACK ne l'annule pas")
	require.Equal(t, 1, f.ouverts)
}

// Réglage refusé : la requête ne part pas, et la connexion, dont on ne sait plus ce qu'elle porte, est jetée.
func TestReglageRefuse_RequeteJamaisPartie(t *testing.T) {
	f := &faux{echec: map[string]error{"SET app.workspace_id = 'b'": errors.New("refus")}}
	a, b, p := fauxPool(t, f)
	_, err := a.Exec("SELECT 1")
	require.NoError(t, err)
	_, err = b.Exec("SELECT 2")
	require.Error(t, err)
	_, err = b.Begin()
	require.Error(t, err)
	_, err = b.Query("SELECT 3")
	require.Error(t, err)
	j := f.lu()
	require.NotContains(t, j, "SELECT 2")
	require.NotContains(t, j, "BEGIN")
	require.NotContains(t, j, "SELECT 3")
	require.Equal(t, 3, f.fermes)
	require.Zero(t, p.Stats().OpenConnections)
}

// Une connexion morte n'est jamais rendue au pool, et l'erreur reste driver.ErrBadConn : database/sql rejoue ailleurs.
func TestConnexionMorte_JeteeEtRejouee(t *testing.T) {
	f := &faux{echec: map[string]error{"SELECT 1": driver.ErrBadConn}}
	a, _, p := fauxPool(t, f)
	_, err := a.Exec("SELECT 1")
	require.ErrorIs(t, err, driver.ErrBadConn)
	require.Greater(t, f.ouverts, 1, "rejouée sur une connexion neuve")
	require.Equal(t, f.ouverts, f.fermes)
	require.Zero(t, p.Stats().OpenConnections)
}

// Voisins (fiche 119, « Ce qui peut gêner les voisins ») : une requête trop longue ou un verrou de schéma d'un client ne doit
// pas retenir les autres. Un gros espace tient la seule connexion commune ; le petit attend. Mesure : son temps d'attente.

// attenteDuPetit lance une requête longue chez le gros espace, puis mesure combien attend le petit espace pour une lecture.
func attenteDuPetit(t *testing.T, sleepSec int) (time.Duration, error, error) {
	t.Helper()
	_, _, espace := partagee(t, 1)
	gros, petit := espace("gros"), espace("petit")
	done := make(chan error, 1)
	go func() {
		_, err := gros.Exec(`SELECT pg_sleep(` + strconv.Itoa(sleepSec) + `)`)
		done <- err
	}()
	time.Sleep(400 * time.Millisecond) // le gros a pris la connexion
	debut := time.Now()
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	var n int
	errPetit := petit.QueryRowContext(ctx, `SELECT COUNT(*) FROM c`).Scan(&n)
	attente := time.Since(debut)
	return attente, errPetit, <-done
}

// Le plafond coupe la requête du gros (code stable) et rend la connexion au petit vite.
func TestVoisins_RequeteTropLongueCoupee(t *testing.T) {
	old := statementTimeout
	statementTimeout = 2 * time.Second
	t.Cleanup(func() { statementTimeout = old })

	attente, errPetit, errGros := attenteDuPetit(t, 8)
	require.NoError(t, errPetit)
	require.ErrorIs(t, errGros, ErrRequeteTropLongue)
	require.Contains(t, errGros.Error(), CodeRequeteTropLongue)
	require.Less(t, attente, 4*time.Second, "le petit attend %s : le plafond n'a pas coupé le gros", attente)
}

// Contre-épreuve : sans plafond, le petit attend toute la requête du gros. Si ce test ne rougit pas, le précédent ne prouve rien.
func TestVoisins_ContreEpreuveSansPlafond(t *testing.T) {
	old := statementTimeout
	statementTimeout = 0
	t.Cleanup(func() { statementTimeout = old })

	attente, errPetit, errGros := attenteDuPetit(t, 8)
	require.NoError(t, errPetit)
	require.NoError(t, errGros)
	require.Greater(t, attente, 6*time.Second, "sans plafond le petit aurait dû attendre le gros")
}

// Un verrou de schéma pris par un autre (ALTER en cours) ne bloque pas la lecture au-delà du délai : erreur stable.
func TestVoisins_VerrouTropLongNommeSansBloquer(t *testing.T) {
	old := lockTimeout
	lockTimeout = time.Second
	t.Cleanup(func() { lockTimeout = old })

	_, nu, espace := partagee(t, 2)
	tx, err := nu.Begin()
	require.NoError(t, err)
	_, err = tx.Exec(`LOCK TABLE c IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	petit := espace("petit")
	debut := time.Now()
	var n int
	err = petit.QueryRow(`SELECT COUNT(*) FROM c`).Scan(&n)
	require.True(t, errors.Is(err, ErrVerrouTropLong), "erreur inattendue : %v", err)
	require.Less(t, time.Since(debut), 5*time.Second)
}

// Une transaction d'un espace tient sa connexion ; une lecture du MÊME espace faite pendant qu'elle est ouverte en emprunte une
// seconde. Avec une seule connexion commune, elle attend pour toujours : le délai la rend en erreur nommée (fiche 119, voisins).
func TestVoisins_LectureImbriqueePendantUneTransaction(t *testing.T) {
	old := borrowTimeout
	borrowTimeout = time.Second
	t.Cleanup(func() { borrowTimeout = old })

	_, _, espace := partagee(t, 1)
	a := espace("a")
	tx, err := a.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	var n int
	err = a.QueryRow(`SELECT COUNT(*) FROM c`).Scan(&n)
	require.ErrorIs(t, err, ErrPoolExhausted)

	// Même travail, tout passé par la transaction : aucune seconde connexion, rien n'attend.
	require.NoError(t, tx.QueryRow(`SELECT COUNT(*) FROM c`).Scan(&n))
}

// Équité (fiche 119, F) : douze gros espaces ont deux requêtes chacun, soit 24 demandes pour 20 connexions. Le petit espace, qui
// n'en a qu'une, doit passer vite : la seconde connexion d'un gros espace ne lui prend pas la réserve. Contre-épreuve : sans
// réserve, le petit attend qu'une requête des gros se termine.
func voisinsGros(t *testing.T, on bool, reserve func(int) int) time.Duration {
	t.Helper()
	old := deuxiemeReserve
	deuxiemeReserve = reserve
	t.Cleanup(func() { deuxiemeReserve = old })
	ActiverReserve(on)
	t.Cleanup(func() { ActiverReserve(false) })

	_, _, espace := partagee(t, 20)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		gros := espace("gros" + strconv.Itoa(i))
		for j := 0; j < 2; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = gros.Exec(`SELECT pg_sleep(4)`)
			}()
		}
	}
	time.Sleep(500 * time.Millisecond)
	petit := espace("petit")
	debut := time.Now()
	var n int
	require.NoError(t, petit.QueryRow(`SELECT COUNT(*) FROM c`).Scan(&n))
	attente := time.Since(debut)
	wg.Wait()
	return attente
}

// La règle seule, dans le PIRE ordre : chaque gros espace demande sa seconde place avant que le suivant ait eu sa première. Avant le 02/01/2027
// les secondes prenaient tout, et le test ci-dessous rougissait selon la charge de la machine. Aucune horloge ici.
func TestReserve_DansLePireOrdre(t *testing.T) {
	ActiverReserve(true)
	t.Cleanup(func() { ActiverReserve(false) })
	_, _, p := fauxPool(t, &faux{})
	p.maxOpen = 20
	presse, stop := context.WithCancel(context.Background())
	stop() // une place refusée rend la main tout de suite
	var secondes []string
	for i := 0; i < 12; i++ {
		ws := "gros" + strconv.Itoa(i)
		require.NoError(t, p.place(context.Background(), ws), "la première est toujours accordée")
		if p.place(presse, ws) == nil {
			secondes = append(secondes, ws)
		}
	}
	require.Len(t, secondes, 5, "un quart du pool au plus pour les secondes")
	require.Less(t, p.accordees, 20, "il reste une place pour le petit")
	// 17 places tenues : une seconde n'est redonnée que sous 15 (20 moins la réserve). Trois rendues, une seule redonnée.
	p.libere(secondes[0])
	require.Error(t, p.place(presse, "gros11"), "16 tenues : la réserve n'est pas entamée")
	p.libere(secondes[1])
	p.libere(secondes[2])
	require.NoError(t, p.place(presse, "gros11"))
	require.Error(t, p.place(presse, "gros10"))
	p.libere("gros11")
	// Les comptes reviennent à zéro.
	for _, ws := range secondes[3:] {
		p.libere(ws)
	}
	for i := 0; i < 12; i++ {
		p.libere("gros" + strconv.Itoa(i))
	}
	p.libere("inconnu")
	require.Equal(t, [3]int{}, [3]int{p.accordees, p.suivantes, len(p.tient)})
}

// Un client seul n'est pas bridé à une connexion, même dans un très petit pool.
func TestReserve_ClientSeul(t *testing.T) {
	ActiverReserve(true)
	t.Cleanup(func() { ActiverReserve(false) })
	_, _, p := fauxPool(t, &faux{})
	p.maxOpen = 2
	presse, stop := context.WithCancel(context.Background())
	stop()
	require.NoError(t, p.place(presse, "seul"))
	require.NoError(t, p.place(presse, "seul"))
}

func TestVoisins_ReserveLesPlacesDuPetit(t *testing.T) {
	attente := voisinsGros(t, true, func(max int) int { return max / 4 })
	require.Less(t, attente, 2*time.Second, "le petit attend %s derrière les gros", attente)
}

func TestVoisins_ContreEpreuveSansReserve(t *testing.T) {
	attente := voisinsGros(t, false, func(int) int { return 0 })
	require.Greater(t, attente, 2*time.Second, "sans réserve le petit aurait dû attendre : %s", attente)
}

// Détecteur de doubles emprunts (fiche 119, point 1) : une lecture du même espace pendant sa transaction est refusée tout de suite,
// l'erreur nomme les deux piles, et le double est enregistré. Une transaction qui fait tout par elle-même passe.
func TestDetecteur_DoubleEmpruntNommeLeCoupable(t *testing.T) {
	ActiverDetecteurDoubles()
	t.Cleanup(DesactiverDetecteurDoubles)

	_, _, espace := partagee(t, 2)
	a := espace("a")
	tx, err := a.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	var n int
	err = a.QueryRow(`SELECT COUNT(*) FROM c`).Scan(&n)
	require.ErrorIs(t, err, ErrDoubleEmprunt)
	require.Contains(t, err.Error(), "PREMIER EMPRUNT")
	require.Contains(t, err.Error(), "SECOND EMPRUNT")
	require.Len(t, DoublesEmprunts(), 1)

	require.NoError(t, tx.QueryRow(`SELECT COUNT(*) FROM c`).Scan(&n))
}

// Page fermée (fiche 119, point 4) : une requête coupée PAR L'APPELANT (contexte annulé) n'est pas un délai. Elle garde son erreur
// d'origine (annulation), n'est pas nommée trop longue, et la base l'arrête vraiment (pg_sleep ne tient pas la connexion).
func TestVoisins_PageFermeeNEstPasUnDelai(t *testing.T) {
	_, _, espace := partagee(t, 2)
	a := espace("a")
	ctx, annule := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer annule()
	debut := time.Now()
	_, err := a.ExecContext(ctx, `SELECT pg_sleep(8)`)
	require.Error(t, err)
	require.False(t, errors.Is(err, ErrRequeteTropLongue), "une annulation de l'appelant ne doit pas porter le code délai : %v", err)
	require.Less(t, time.Since(debut), 4*time.Second, "la requête doit être arrêtée à l'annulation")
	var n int
	require.NoError(t, a.QueryRow(`SELECT COUNT(*) FROM c`).Scan(&n), "la connexion doit être rendue saine")
}

// Délai par transaction (fiche 119, point 3) : une requête plus longue que le plafond par défaut passe dans AvecDelai, et
// tombe hors de lui. Le plafond par défaut reste en place pour les autres requêtes de la connexion.
func TestVoisins_AvecDelaiLaissePasserLeTravailLong(t *testing.T) {
	old := statementTimeout
	statementTimeout = time.Second
	t.Cleanup(func() { statementTimeout = old })

	_, _, espace := partagee(t, 2)
	a := espace("a")
	ctx := context.Background()

	err := a.QueryRowContext(ctx, `SELECT pg_sleep(2)`).Scan(new(string))
	require.ErrorIs(t, err, ErrRequeteTropLongue, "hors transaction, le plafond de 1 s coupe")

	require.NoError(t, AvecDelai(ctx, a, 10*time.Second, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT pg_sleep(2)`).Scan(new(string))
	}), "dans AvecDelai, 10 s suffisent")

	err = a.QueryRowContext(ctx, `SELECT pg_sleep(2)`).Scan(new(string))
	require.ErrorIs(t, err, ErrRequeteTropLongue, "après la transaction, le plafond habituel revient")
}

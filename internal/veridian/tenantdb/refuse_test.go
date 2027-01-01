package tenantdb

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRefuse_CeQuiToucheALaSession(t *testing.T) {
	for _, q := range []string{
		"SET app.workspace_id = 'b'", "set search_path = x", "SET LOCAL lock_timeout = '2s'", "SET SESSION x = 1", "RESET ALL", "reset app.workspace_id",
		"DISCARD ALL", "BEGIN", "  begin;", "START TRANSACTION", "COMMIT", "END", "ABORT", "ROLLBACK", "PREPARE TRANSACTION 'x'",
		"SELECT 1; RESET ALL", "-- rien\n RESET ALL", "/* rien */ DISCARD ALL", "SELECT set_config('app.workspace_id', 'b', false)", "SELECT ';' ; BEGIN",
		"SELECT E'\\'' ; BEGIN", "SELECT 'a\\' ; BEGIN",
	} {
		require.ErrorIs(t, refuse(q, false), ErrSession, q)
	}
	for _, q := range []string{"SET x = 1", "SET LOCAL app.workspace_id = 'b'", "SELECT set_config('x','y',true)", "ROLLBACK", "COMMIT", "RESET ALL", "ROLLBACK WORK"} {
		require.ErrorIs(t, refuse(q, true), ErrSession, q)
	}
	for _, q := range []string{"SET LOCAL lock_timeout = '2s'", "SAVEPOINT a", "ROLLBACK TO a", "ROLLBACK TO SAVEPOINT a", "ROLLBACK WORK TO a", "RELEASE SAVEPOINT a"} {
		require.NoError(t, refuse(q, true), q)
	}
	for _, q := range []string{
		"", ";", "SELECT 1", "UPDATE t SET a = 1", "INSERT INTO t VALUES ('; RESET ALL')", "SELECT '; BEGIN', $1", `SELECT "begin" FROM t`, "SELECT 1 -- ; RESET ALL",
		"SELECT current_setting('app.workspace_id', true)", "SELECT CASE WHEN a THEN 1 END FROM t", "SELECT 'l''été ; BEGIN'", "SELECT E'\\' ; BEGIN'",
		"CREATE FUNCTION f() RETURNS void AS $$ BEGIN PERFORM 1; END; $$ LANGUAGE plpgsql", "WITH a AS (SELECT 1) SELECT * FROM a", "SELECT 'non fermée",
	} {
		require.NoError(t, refuse(q, false), q)
	}
}

// La porte refuse AVANT d'envoyer : la connexion n'a rien reçu, elle sert encore, et l'espace suivant lit le sien.
func TestBasePartagee_ReglageDeSessionRefuse(t *testing.T) {
	_, _, espace := partagee(t, 1)
	a, b := espace("a"), espace("b")
	ctx := context.Background()
	_, err := a.Exec(`SET app.workspace_id = 'b'`)
	require.ErrorIs(t, err, ErrSession)
	_, err = a.Exec(`BEGIN`)
	require.ErrorIs(t, err, ErrSession)
	_, err = a.Query(`SELECT set_config('app.workspace_id', 'b', false)`)
	require.ErrorIs(t, err, ErrSession)
	_, err = a.PrepareContext(ctx, `RESET ALL`)
	require.ErrorIs(t, err, ErrSession)
	x, err := a.Begin()
	require.NoError(t, err)
	_, err = x.Exec(`SET LOCAL app.workspace_id = 'b'`)
	require.ErrorIs(t, err, ErrSession)
	_, err = x.Exec(`SET LOCAL lock_timeout = '2s'`)
	require.NoError(t, err)
	require.NoError(t, x.Commit())
	var v string
	require.NoError(t, a.QueryRow(readCtx).Scan(&v))
	require.Equal(t, "a", v)
	require.NoError(t, b.QueryRow(readCtx).Scan(&v))
	require.Equal(t, "b", v)
}

// Épreuve au hasard (infra, 01/01/2027) : 150 espaces, 20 connexions, erreurs, ROLLBACK, annulations et coupures. Chaque ligne
// lue est vérifiée : une seule ligne d'un autre espace, et la base partagée ne va pas en production.
func TestBasePartagee_AuHasard(t *testing.T) {
	const espaces, connexions, gestes = 150, 20, 70
	pool, nu, espace := partagee(t, connexions)
	graine := time.Now().UnixNano()
	t.Logf("graine %d", graine)
	fin := make(chan struct{})
	var coupures sync.WaitGroup
	coupures.Add(1)
	go func() { // la panne : des connexions coupées par le serveur, sans prévenir
		defer coupures.Done()
		for {
			select {
			case <-fin:
				return
			case <-time.After(40 * time.Millisecond):
				_, _ = nu.Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND usename LIKE 'appli_%' ORDER BY random() LIMIT 2`)
			}
		}
	}()
	var lues, fuites, reussis, rates atomic.Int64
	var wg sync.WaitGroup
	for e := 0; e < espaces; e++ {
		ws := fmt.Sprintf("ws-%03d", e)
		db := espace(ws)
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := rand.New(rand.NewSource(graine + int64(e)))
			for g := 0; g < gestes; g++ {
				ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
				var err error
				adresse := fmt.Sprintf("%s-%d", ws, g)
				// chaque geste dit où il a atterri : un seul réglage oublié sur mille doit se voir
				atterri := func(r *sql.Row) error {
					var w string
					e := r.Scan(&w)
					if e == nil {
						lues.Add(1)
						if w != ws {
							fuites.Add(1)
						}
					}
					return e
				}
				switch h.Intn(7) {
				case 0: // lecture, chaque ligne vérifiée
					r, e := db.QueryContext(ctx, `SELECT workspace_id, email FROM c`)
					if err = e; e == nil {
						for r.Next() {
							var w, m string
							if r.Scan(&w, &m) == nil {
								lues.Add(1)
								if w != ws || !strings.HasPrefix(m, ws+"-") {
									fuites.Add(1)
								}
							}
						}
						err = r.Err()
						_ = r.Close()
					}
				case 1, 2:
					err = atterri(db.QueryRowContext(ctx, `INSERT INTO c (email) VALUES ($1) RETURNING workspace_id`, adresse))
				case 3: // transaction annulée
					if x, e := db.BeginTx(ctx, nil); e == nil {
						err = atterri(x.QueryRow(`INSERT INTO c (email) VALUES ($1) RETURNING workspace_id`, adresse+"-annulee"))
						_ = x.Rollback()
					} else {
						err = e
					}
				case 4: // transaction en erreur, puis close
					if x, e := db.BeginTx(ctx, nil); e == nil {
						err = atterri(x.QueryRow(`SELECT current_setting('app.workspace_id', true)`))
						_, _ = x.Exec(`SELECT 1/0`)
						_ = x.Commit()
					} else {
						err = e
					}
				case 5: // annulation en pleine requête, ou en pleine transaction
					court, s := context.WithTimeout(ctx, time.Duration(h.Intn(8))*time.Millisecond)
					_, _ = db.ExecContext(court, `INSERT INTO c (email) SELECT $1 FROM pg_sleep(0.01)`, adresse)
					s()
				case 6:
					court, s := context.WithTimeout(ctx, time.Duration(h.Intn(6))*time.Millisecond)
					if x, e := db.BeginTx(court, nil); e == nil {
						_, _ = x.ExecContext(court, `UPDATE c SET n = n + 1, auteur = $1`, ws) // signé : une modification chez un autre se voit à la fin
						_ = x.Commit()
					}
					s()
				}
				if err != nil {
					rates.Add(1)
				} else {
					reussis.Add(1)
				}
				stop()
			}
		}()
	}
	wg.Wait()
	close(fin)
	coupures.Wait()
	t.Logf("%d gestes réussis, %d ratés (coupures), %d lignes lues, %d connexions ouvertes", reussis.Load(), rates.Load(), lues.Load(), pool.Stats().OpenConnections)
	require.Zero(t, fuites.Load(), "lignes d'un autre espace lues")
	require.Zero(t, count(t, nu, `SELECT COUNT(*) FROM c WHERE left(email, length(workspace_id) + 1) <> workspace_id || '-'`), "lignes écrites chez un autre espace")
	require.Zero(t, count(t, nu, `SELECT COUNT(*) FROM c WHERE auteur <> workspace_id`), "lignes modifiées par un autre espace")
	require.Positive(t, count(t, nu, `SELECT COUNT(*) FROM c WHERE auteur = workspace_id`), "des modifications signées ont abouti")
	require.Zero(t, count(t, nu, `SELECT COUNT(*) FROM c WHERE email LIKE '%annulee'`))
	require.Greater(t, lues.Load(), int64(500), "l'épreuve a vraiment lu")
	require.Greater(t, reussis.Load(), int64(espaces*gestes/2), "l'épreuve a vraiment travaillé")
	require.Greater(t, count(t, nu, `SELECT COUNT(DISTINCT workspace_id) FROM c`), espaces*9/10)
	// Une transaction annulée par son contexte se referme en arrière-plan (database/sql) : bientôt zéro, et pour de bon.
	if !assert.Eventually(t, func() bool { return pool.Stats().InUse == 0 }, 10*time.Second, 20*time.Millisecond) {
		t.Fatalf("connexions jamais rendues : %+v", pool.Stats())
	}
	for i := 0; i < connexions; i++ { // et toutes resservent
		require.NoError(t, espace(fmt.Sprintf("apres-%d", i)).QueryRow(`SELECT 1`).Scan(new(int)))
	}
}

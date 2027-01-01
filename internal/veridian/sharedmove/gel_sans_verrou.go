package sharedmove

import (
	"context"
	"database/sql"
	"time"

	"github.com/lib/pq"
)

// Attente des écritures en cours, pour le gel sans verrou consultatif. Le déclencheur (BEFORE STATEMENT) lit la ligne de
// gel par sa clé, avec un instantané neuf à chaque instruction. Après la validation de la ligne de gel, le gel attend les
// transactions virtuelles DÉJÀ OUVERTES à cet instant (pg_locks, virtualxid), comme CREATE INDEX CONCURRENTLY : on attend
// ces transactions-là, pas les nouvelles. Une transaction qui a passé le contrôle sans encore de xid est ainsi attendue.
//
// Aucun droit de plus : pg_locks est lisible par tous ; pid et datname de pg_stat_activity aussi. On joint par pid et on ne
// garde que la base courante. Le gel est un geste de propriétaire (il lit pg_locks et pg_stat_activity).

// transactionsOuvertes : les transactions virtuelles des sessions de cette base qui tiennent une transaction maintenant.
const transactionsOuvertes = `SELECT COALESCE(array_agg(l.virtualtransaction ORDER BY l.virtualtransaction), '{}')
	FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
	WHERE l.locktype = 'virtualxid' AND l.granted AND l.mode = 'ExclusiveLock' AND l.pid <> pg_backend_pid()
	AND a.datname = current_database() AND a.backend_type = 'client backend'`

// encoreOuvertes : combien de ces transactions-là tiennent encore.
const encoreOuvertes = `SELECT COUNT(*) FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
	WHERE l.locktype = 'virtualxid' AND l.granted AND l.mode = 'ExclusiveLock' AND l.virtualtransaction = ANY($1)
	AND a.datname = current_database()`

// attendreTransactions attend la fin des transactions ouvertes à l'appel. Délai borné : ErrGelInstable au dépassement.
func attendreTransactions(ctx context.Context, admin *sql.DB, delai time.Duration) error {
	return attendreSelon(ctx, admin, delai, transactionsOuvertes, encoreOuvertes)
}

// attendreSelon : relève la liste (une requête qui rend un text[]), puis attend que ces éléments disparaissent (une requête
// qui compte ceux qui restent, avec text[] en paramètre).
func attendreSelon(ctx context.Context, admin *sql.DB, delai time.Duration, liste, reste string) error {
	var vues pq.StringArray
	if err := avecProprietaire(ctx, admin, nil, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, liste).Scan(&vues)
	}); err != nil {
		return err
	}
	fin := time.Now().Add(delai)
	for {
		var n int
		if err := avecProprietaire(ctx, admin, nil, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, reste, vues).Scan(&n)
		}); err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		if time.Now().After(fin) {
			return ErrGelInstable
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

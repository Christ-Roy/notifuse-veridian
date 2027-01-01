package sharedmove

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// Variante SANS verrou consultatif. Le déclencheur (BEFORE STATEMENT) ne fait que lire la ligne de gel par sa clé, avec un
// instantané neuf à chaque instruction (READ COMMITTED). Le gel pose sa ligne, la valide, puis attend que les transactions
// DÉJÀ OUVERTES à ce moment aient fini, comme CREATE INDEX CONCURRENTLY : on relève leurs transactions virtuelles
// (virtualxid, présentes avant la validation), et on attend que CES-LÀ disparaissent. Une transaction qui a passé le contrôle
// sans encore avoir de xid est ainsi attendue ; une transaction commencée après la validation voit la ligne.
//
// Aucun droit de plus : pg_locks est lisible par tous ; pid et datname de pg_stat_activity aussi. On joint par pid et on ne
// garde que la base partagée. Délai borné : au dépassement, le gel posé est retiré et ErrGelInstable est rendu.

// gelControleSansVerrou : corps du déclencheur de la variante. Même nom, même erreur 25006 que la version à verrou.
const gelControleSansVerrou = `CREATE OR REPLACE FUNCTION veridian_gel_controle() RETURNS trigger LANGUAGE plpgsql AS $f$
DECLARE ws TEXT := NULLIF(current_setting('app.workspace_id', true), '');
BEGIN
	IF ws IS NULL THEN
		RETURN NULL;
	END IF;
	IF EXISTS (SELECT 1 FROM veridian_espace_gel WHERE workspace_id = ws) THEN
		RAISE EXCEPTION 'espace gelé : réessayer après le déplacement' USING ERRCODE = '25006';
	END IF;
	RETURN NULL;
END $f$`

// transactionsOuvertes : les transactions virtuelles des sessions de cette base qui tiennent une transaction maintenant
// (hors la nôtre). C'est ce que le gel doit attendre, et rien d'autre.
const transactionsOuvertes = `SELECT COALESCE(array_agg(l.virtualtransaction ORDER BY l.virtualtransaction), '{}')
	FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
	WHERE l.locktype = 'virtualxid' AND l.granted AND l.mode = 'ExclusiveLock' AND l.pid <> pg_backend_pid()
	AND a.datname = current_database() AND a.backend_type = 'client backend'`

// encoreOuvertes : combien de ces transactions-là tiennent encore.
const encoreOuvertes = `SELECT COUNT(*) FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
	WHERE l.locktype = 'virtualxid' AND l.granted AND l.mode = 'ExclusiveLock' AND l.virtualtransaction = ANY($1)
	AND a.datname = current_database()`

// PoserGelSansVerrou pose le gel de ws, le valide, puis attend la fin des transactions ouvertes à la validation.
func PoserGelSansVerrou(ctx context.Context, admin *sql.DB, ws, outil string, delai time.Duration) error {
	return poserGelAttente(ctx, admin, ws, outil, delai, transactionsOuvertes, encoreOuvertes)
}

// poserGelAttente : même protocole, attente sur les requêtes fournies (la version rouge de l'essai en fournit une autre).
func poserGelAttente(ctx context.Context, admin *sql.DB, ws, outil string, delai time.Duration, liste, reste string) error {
	if _, err := admin.ExecContext(ctx, `INSERT INTO `+GelTableShared+` (workspace_id, outil) VALUES ($1, $2)`, ws, outil); err != nil {
		return fmt.Errorf("gel : %w", err)
	}
	var vues pq.StringArray
	if err := admin.QueryRowContext(ctx, liste).Scan(&vues); err != nil {
		_ = LeverGelShared(context.Background(), admin, ws)
		return err
	}
	fin := time.Now().Add(delai)
	for {
		var n int
		if err := admin.QueryRowContext(ctx, reste, vues).Scan(&n); err != nil {
			_ = LeverGelShared(context.Background(), admin, ws)
			return err
		}
		if n == 0 {
			return nil
		}
		if time.Now().After(fin) {
			_ = LeverGelShared(context.Background(), admin, ws)
			return ErrGelInstable
		}
		select {
		case <-ctx.Done():
			_ = LeverGelShared(context.Background(), admin, ws)
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

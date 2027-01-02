// Package journaldecisions porte le journal des décisions d'envoi (fiche 62), partitionné par semaine (25/12/2026).
//
// Pourquoi : la table veridian_send_decisions (V62) se purgeait par DELETE. Un DELETE ne rend pas la place au disque,
// et la purge (500 lignes toutes les 1 000 insertions du processus) ne suivait pas : mesuré le 25/12 sur pg-saas,
// 7,3 Go pour trois espaces (un espace client 1,85 million de lignes, un espace client 1,27 million, un espace client 0,93),
// présents deux fois (deux exemplaires de la grappe). Ici une semaine est une partition : la conservation retire
// une semaine entière d'un coup (DROP TABLE de la partition), la place revient au disque.
//
// Le journal n'est pas une preuve : ni d'envoi (message_history), ni de refus ou de rebond (message_history,
// statut du contact), ni de désinscription (contact_lists, suppressions). Il explique pourquoi une entrée attend.
// Seule la route decisions.list (tiroir de la console, CLI) le lit.
package journaldecisions

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

const (
	// Table : le journal partitionné. L'ancienne table veridian_send_decisions n'est plus écrite par ce code ;
	// elle se retire en CONTRACT, avec l'accord de Robert (elle porte l'historique d'avant le 25/12).
	Table = "veridian_send_journal"
	// Defaut : partition de secours, pour qu'une écriture n'échoue jamais faute de semaine créée.
	Defaut = Table + "_defaut"
	// Keep : conservation. Une semaine part quand sa fin a plus de 30 jours.
	Keep = 30 * 24 * time.Hour
	// Ahead : semaines créées d'avance (la semaine courante comprise).
	Ahead = 5

	weekPrefix = Table + "_s"
	weekLayout = "20060102"
)

// SchemaStatements : le schéma, additif et idempotent (V99).
var SchemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS veridian_send_journal (
		id VARCHAR(36) NOT NULL,
		at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		entry_id VARCHAR(36),
		message_id VARCHAR(100),
		contact_email VARCHAR(255) NOT NULL,
		automation_id VARCHAR(36),
		node_id VARCHAR(36),
		outcome VARCHAR(16) NOT NULL,
		reason VARCHAR(32),
		detail VARCHAR(200),
		until TIMESTAMPTZ,
		profile_id VARCHAR(36),
		sampled BOOLEAN NOT NULL DEFAULT FALSE,
		trace JSONB,
		PRIMARY KEY (id, at)
	) PARTITION BY RANGE (at)`,
	`CREATE TABLE IF NOT EXISTS veridian_send_journal_defaut PARTITION OF veridian_send_journal DEFAULT`,
	`CREATE INDEX IF NOT EXISTS idx_veridian_send_journal_contact ON veridian_send_journal(contact_email, at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_veridian_send_journal_node ON veridian_send_journal(automation_id, node_id, at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_veridian_send_journal_entry ON veridian_send_journal(entry_id)`,
	`CREATE INDEX IF NOT EXISTS idx_veridian_send_journal_at ON veridian_send_journal(at)`,
}

// Execer : une base ou une transaction.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
}

// Querier : une base ou une transaction qui sait lire.
type Querier interface {
	Execer
	QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error)
}

// WeekStart : le lundi 00:00 UTC de la semaine de t.
func WeekStart(t time.Time) time.Time {
	t = t.UTC()
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	offset := (int(d.Weekday()) + 6) % 7 // lundi = 0
	return d.AddDate(0, 0, -offset)
}

// PartitionName : le nom de la partition de la semaine qui commence à start.
func PartitionName(start time.Time) string { return weekPrefix + start.UTC().Format(weekLayout) }

// Ensure crée, si elles manquent, les partitions de la semaine de now et des semaines suivantes (ahead au total).
// Une semaine déjà présente ne coûte qu'un avis de PostgreSQL. Échoue si la partition de secours tient déjà des
// lignes de la semaine à créer (la maintenance a manqué au moins quatre semaines) : l'erreur le dit.
func Ensure(ctx context.Context, db Execer, now time.Time, ahead int) error {
	start := WeekStart(now)
	for i := 0; i < ahead; i++ {
		from := start.AddDate(0, 0, 7*i)
		to := from.AddDate(0, 0, 7)
		q := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
			PartitionName(from), Table, from.Format(time.RFC3339), to.Format(time.RFC3339))
		if _, err := db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("journal des décisions, semaine du %s : %w", from.Format("2006-01-02"), err)
		}
	}
	return nil
}

// Expired : les partitions hebdomadaires dont la fin a plus de keep à now.
func Expired(ctx context.Context, db Querier, now time.Time, keep time.Duration) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = to_regclass($1) ORDER BY c.relname`, Table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cutoff := now.Add(-keep)
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if !strings.HasPrefix(name, weekPrefix) {
			continue
		}
		start, err := time.Parse(weekLayout, strings.TrimPrefix(name, weekPrefix))
		if err != nil {
			continue
		}
		if !start.AddDate(0, 0, 7).After(cutoff) {
			out = append(out, name)
		}
	}
	return out, rows.Err()
}

// Maintain : crée les semaines à venir, retire les semaines échues et vide la partition de secours de ce qui a
// passé la conservation. Chaque retrait est une transaction courte (lock_timeout 2 s : une écriture en cours n'attend
// jamais longtemps ; la passe suivante réessaie). Rend les partitions retirées.
func Maintain(ctx context.Context, db *sql.DB, now time.Time) ([]string, error) {
	if err := Ensure(ctx, db, now, Ahead); err != nil {
		return nil, err
	}
	expired, err := Expired(ctx, db, now, Keep)
	if err != nil {
		return nil, err
	}
	var dropped []string
	for _, name := range expired {
		if err := dropPartition(ctx, db, name); err != nil {
			return dropped, err
		}
		dropped = append(dropped, name)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM `+Defaut+` WHERE at < $1`, now.Add(-Keep)); err != nil {
		return dropped, err
	}
	return dropped, nil
}

func dropPartition(ctx context.Context, db *sql.DB, name string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
		return err
	}
	// Le nom vient de pg_class et du préfixe vérifié par Expired : aucune entrée utilisateur.
	if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+name); err != nil {
		return fmt.Errorf("retrait de %s : %w", name, err)
	}
	return tx.Commit()
}

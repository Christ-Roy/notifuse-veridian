package sharedmove

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// Gel d'un espace DANS la base partagée (espace ramener). Appliqué par la base, pas par la porte : un déclencheur par
// instruction refuse toute écriture de l'espace gelé (SQLSTATE 25006, comme une base dédiée en lecture seule). Le
// propriétaire (sans app.workspace_id) n'est pas soumis au gel ; le rôle applicatif l'est toujours.
//
// Verrous : le gel prend le verrou EXCLUSIF de l'espace, clé 64 bits distincte de celle de la file ; chaque écriture
// prend le verrou PARTAGÉ, donc le gel attend les écritures en cours, et une écriture qui démarre après le gel voit la
// ligne. Aucun verrou de table : la base partagée est commune.

// ErrGelInstable : le gel n'a pas pu être posé (prises en charge ouvertes, verrou indisponible) : réessayer.
var ErrGelInstable = errors.New("gel de l'espace : écritures ou prises en charge encore ouvertes, réessayer")

// GelTableShared : la table de gel, dans la base partagée. Le rôle applicatif la lit, ne l'écrit jamais.
const GelTableShared = "veridian_espace_gel"

// GelStatementsShared : la table et la fonction du déclencheur.
var GelStatementsShared = []string{
	`CREATE TABLE IF NOT EXISTS veridian_espace_gel (
		workspace_id TEXT PRIMARY KEY,
		depuis       TIMESTAMPTZ NOT NULL DEFAULT now(),
		outil        TEXT NOT NULL
	)`,
	`CREATE OR REPLACE FUNCTION veridian_gel_controle() RETURNS trigger LANGUAGE plpgsql AS $f$
DECLARE ws TEXT := NULLIF(current_setting('app.workspace_id', true), '');
BEGIN
	IF ws IS NULL THEN
		RETURN NULL; -- pas d'espace dans la session : le propriétaire, la maintenance
	END IF;
	PERFORM pg_advisory_xact_lock_shared(hashtextextended('veridian_espace_gel:' || ws, 0));
	IF EXISTS (SELECT 1 FROM veridian_espace_gel WHERE workspace_id = ws) THEN
		RAISE EXCEPTION 'espace gelé : réessayer après le déplacement' USING ERRCODE = '25006';
	END IF;
	RETURN NULL;
END $f$`,
}

// InstallerGelShared pose la table, la fonction et un déclencheur par instruction sur CHAQUE table d'espace de la base
// partagée (celles qui portent workspace_id). À rejouer après une migration qui crée une table.
func InstallerGelShared(ctx context.Context, owner *sql.DB, appRole string) error {
	for _, s := range GelStatementsShared {
		if _, err := owner.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("gel : %w", err)
		}
	}
	tables, err := Catalogue(ctx, owner)
	if err != nil {
		return err
	}
	for _, t := range tables {
		if !t.HasWS {
			continue
		}
		nom := "veridian_gel_" + t.Name
		if len(nom) > 63 {
			return fmt.Errorf("gel : nom de déclencheur trop long pour %s", t.Name)
		}
		if _, err := owner.ExecContext(ctx, `CREATE OR REPLACE TRIGGER `+pq.QuoteIdentifier(nom)+
			` BEFORE INSERT OR UPDATE OR DELETE ON `+quoteTable(t.Name)+
			` FOR EACH STATEMENT EXECUTE FUNCTION veridian_gel_controle()`); err != nil {
			return fmt.Errorf("gel de %s : %w", t.Name, err)
		}
	}
	if _, err := owner.ExecContext(ctx, `GRANT SELECT ON `+GelTableShared+` TO `+pq.QuoteIdentifier(appRole)); err != nil {
		return err
	}
	return nil
}

// TablesSansGel rend les tables d'espace qui n'ont pas leur déclencheur de gel (contrôle au catalogue).
func TablesSansGel(ctx context.Context, db *sql.DB) ([]string, error) {
	tables, err := Catalogue(ctx, db)
	if err != nil {
		return nil, err
	}
	var manque []string
	for _, t := range tables {
		if !t.HasWS {
			continue
		}
		var ok bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_trigger tg JOIN pg_class c ON c.oid = tg.tgrelid
			WHERE c.relname = $1 AND tg.tgname = $2 AND NOT tg.tgisinternal)`, t.Name, "veridian_gel_"+t.Name).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			manque = append(manque, t.Name)
		}
	}
	return manque, nil
}

// PoserGelShared gèle l'espace ws dans la base partagée : verrou exclusif de l'espace (attend les écritures en cours),
// zéro « processing » sous ce verrou, puis la ligne de gel, COMMIT. Le verrou n'est pas gardé après le COMMIT.
func PoserGelShared(ctx context.Context, admin *sql.DB, ws, outil string) error {
	for tour := 0; tour < 120; tour++ {
		ok, err := tenterGelShared(ctx, admin, ws, outil)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return ErrGelInstable
}

func tenterGelShared(ctx context.Context, admin *sql.DB, ws, outil string) (bool, error) {
	tx, err := admin.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return false, err
	}
	// Premier verrou pris : le gel de l'espace. Toujours avant tout autre verrou (pas d'ordre inverse).
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "veridian_espace_gel:"+ws); err != nil {
		return false, nil // délai dépassé : une écriture de l'espace est en cours, nouvel essai
	}
	var encours int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM email_queue WHERE workspace_id = $1 AND status = 'processing'`, ws).Scan(&encours); err != nil {
		return false, err
	}
	if encours > 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO `+GelTableShared+` (workspace_id, outil) VALUES ($1, $2)`, ws, outil); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// LeverGelShared retire la ligne de gel : l'espace accepte à nouveau les écritures. Sous le même verrou exclusif.
func LeverGelShared(ctx context.Context, admin *sql.DB, ws string) error {
	tx, err := admin.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "veridian_espace_gel:"+ws); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM `+GelTableShared+` WHERE workspace_id = $1`, ws); err != nil {
		return err
	}
	return tx.Commit()
}

// EstGele dit si une écriture est refusée par le gel (SQLSTATE 25006).
func EstGele(err error) bool {
	var pe *pq.Error
	return errors.As(err, &pe) && pe.Code == "25006"
}

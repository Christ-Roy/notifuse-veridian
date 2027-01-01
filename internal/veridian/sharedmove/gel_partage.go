package sharedmove

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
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
const GelTableShared = sharedschema.GelTable

// InstallerGelShared pose le gel (table, fonction, un déclencheur par table d'espace) et la lecture au rôle applicatif.
func InstallerGelShared(ctx context.Context, owner *sql.DB, appRole string) error {
	return sharedschema.InstallGel(ctx, owner, appRole)
}

// TablesSansGel rend les tables d'espace qui n'ont pas leur déclencheur de gel (contrôle au catalogue).
func TablesSansGel(ctx context.Context, db *sql.DB) ([]string, error) {
	return sharedschema.SansGel(ctx, db)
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

// LeverGelEffacement : le propriétaire lève le gel d'un espace SUPPRIMÉ (marqué « efface » dans la base système), pour que
// l'effacement puisse passer. Refuse un espace non marqué : un gel de retour ou de déplacement ne se lève pas ainsi.
// owner : propriétaire de la base partagée ; sys : base système (marque de l'espace).
func LeverGelEffacement(ctx context.Context, owner, sys *sql.DB, ws string) error {
	var etat string
	err := sys.QueryRowContext(ctx, `SELECT etat FROM veridian_espace_partage WHERE workspace_id = $1`, ws).Scan(&etat)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("espace %s inconnu : rien à lever", ws)
	}
	if err != nil {
		return err
	}
	if etat != "efface" {
		return fmt.Errorf("espace %s non marqué supprimé (%s) : gel gardé", ws, etat)
	}
	return LeverGelShared(ctx, owner, ws)
}

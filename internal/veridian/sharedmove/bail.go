package sharedmove

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
)

// BailStatements : la ligne de bail d'un déplacement, dans la base système. Un gel ne tient que le temps de son bail :
// l'outil le prolonge pendant qu'il travaille ; s'il meurt, l'échéance passe et LeverGelsExpires lève le gel.
var BailStatements = []string{`CREATE TABLE IF NOT EXISTS veridian_espace_bail (
	workspace_id TEXT PRIMARY KEY,
	base         TEXT NOT NULL,
	outil        TEXT NOT NULL,
	echeance     TIMESTAMPTZ NOT NULL
)`}

// DureeBail : durée d'un bail sans prolongation.
const DureeBail = 5 * time.Minute

// ErrBailPerdu : le bail a expiré (ou n'existe plus) : la bascule est refusée. Un outil lent ne bascule jamais après.
var ErrBailPerdu = errors.New("bail de déplacement perdu ou expiré : bascule refusée, le gel tombe")

// poserBail prend le bail d'un espace. Un bail valide d'un autre outil refuse ; un bail périmé est remplacé.
func poserBail(ctx context.Context, sys *sql.DB, ws, base, outil string, duree time.Duration) error {
	tx, err := sys.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM veridian_espace_bail WHERE workspace_id = $1 AND echeance < now()`, ws); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_bail WHERE workspace_id = $1`, ws).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return errors.New("un déplacement de cet espace est déjà en cours (bail valide)")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO veridian_espace_bail (workspace_id, base, outil, echeance)
		VALUES ($1, $2, $3, now() + make_interval(secs => $4))`, ws, base, outil, duree.Seconds()); err != nil {
		return err
	}
	return tx.Commit()
}

// renouvelerBail prolonge le bail, SEULEMENT s'il est encore valide : un bail expiré ne se ressuscite pas. false = bail perdu.
func renouvelerBail(ctx context.Context, sys *sql.DB, ws, outil string, duree time.Duration) (bool, error) {
	res, err := sys.ExecContext(ctx, `UPDATE veridian_espace_bail SET echeance = now() + make_interval(secs => $3)
		WHERE workspace_id = $1 AND outil = $2 AND echeance > now()`, ws, outil, duree.Seconds())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// basculer pose le placement ET rend le bail, dans UNE transaction, après avoir revérifié le bail sous verrou.
// Un bail expiré, même non encore levé par LeverGelsExpires, refuse la bascule.
// seamCommit : points d'arrêt autour du COMMIT de la bascule, pour les tests (« avant_commit », « apres_commit »).
// Nil en production.
var seamCommit func(phase string) error

func basculer(ctx context.Context, sys *sql.DB, ws, outil string) error {
	tx, err := sys.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var valide bool
	err = tx.QueryRowContext(ctx, `SELECT echeance > now() FROM veridian_espace_bail WHERE workspace_id = $1 AND outil = $2 FOR UPDATE`, ws, outil).Scan(&valide)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !valide) {
		return ErrBailPerdu
	}
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO veridian_espace_partage (workspace_id) VALUES ($1) ON CONFLICT (workspace_id) DO NOTHING`, ws)
	if err != nil {
		return fmt.Errorf("placement : %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("placement déjà présent")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM veridian_espace_bail WHERE workspace_id = $1`, ws); err != nil {
		return err
	}
	if seamCommit != nil {
		if err := seamCommit("avant_commit"); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if seamCommit != nil {
		return seamCommit("apres_commit")
	}
	return nil
}

// LeverGelsExpires lève le gel des déplacements dont le bail est échu, sauf si le placement a déjà basculé (dans ce
// cas le bail est simplement rendu et la base dédiée reste gelée). adm rend la connexion propriétaire de la base
// (gérée par l'appelant, jamais fermée ici).
// À brancher dans l'entretien du leader ; ne sert à rien d'autre.
func LeverGelsExpires(ctx context.Context, sys *sql.DB, adm func(base string) (*sql.DB, error)) ([]string, error) {
	tx, err := sys.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT workspace_id, base FROM veridian_espace_bail WHERE echeance < now() FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return nil, err
	}
	type bail struct{ ws, base string }
	var echus []bail
	for rows.Next() {
		var b bail
		if err := rows.Scan(&b.ws, &b.base); err != nil {
			_ = rows.Close()
			return nil, err
		}
		echus = append(echus, b)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	var leves []string
	for _, b := range echus {
		var placee int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = $1`, b.ws).Scan(&placee); err != nil {
			return leves, err
		}
		if placee == 0 {
			db, err := adm(b.base) // connexion fournie par l'appelant : jamais fermée ici
			if err != nil {
				return leves, err
			}
			if err := degeler(ctx, db, b.base); err != nil {
				return leves, fmt.Errorf("dégel de %s : %w", b.base, err)
			}
			leves = append(leves, b.base)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM veridian_espace_bail WHERE workspace_id = $1`, b.ws); err != nil {
			return leves, err
		}
	}
	return leves, tx.Commit()
}

// supprimerBail rend le bail sans rien basculer (déplacement arrêté proprement).
func supprimerBail(ctx context.Context, sys *sql.DB, ws, outil string) error {
	_, err := sys.ExecContext(ctx, `DELETE FROM veridian_espace_bail WHERE workspace_id = $1 AND outil = $2`, ws, outil)
	return err
}

// ErrNettoyageRefuse : l'espace est placé, ou tenu par un autre outil : le nettoyage n'efface rien.
var ErrNettoyageRefuse = errors.New("nettoyage refusé : l'espace est placé ou tenu par un autre outil ; rien n'est effacé")

// placementPose relit le placement avec une connexion : posé, et si la lecture a réussi (lisible).
func placementPose(ctx context.Context, sys *sql.DB, ws string) (posee, lisible bool) {
	var n int
	if err := sys.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = $1`, ws).Scan(&n); err != nil {
		return false, false
	}
	return n > 0, true
}

// annulerGarde efface les lignes copiées de l'espace, SEULEMENT si, dans une seule transaction :
//  1. le verrou de la LIGNE du bail est pris d'abord, et la ligne doit exister et être à nous (sinon : refus) ;
//  2. l'espace n'est pas placé (lu sous ce verrou : une bascule ne peut plus se faire entre-temps) ;
//  3. effacement, puis dégel de la base dédiée (si degel est fourni), puis suppression de notre bail.
//
// Un bail absent ou à un autre outil : ErrNettoyageRefuse, rien n'est touché. Les lignes laissées par un outil mort
// sont nettoyées par le passage suivant, qui prend son propre bail (voir Deplacer).
func annulerGarde(ctx context.Context, db *sql.DB, sys *sql.DB, ws, outil string, degel func() error) error {
	tx, err := sys.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var residu int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_residu WHERE workspace_id = $1`, ws).Scan(&residu); err != nil {
		return err
	}
	if residu > 0 {
		return ErrEspaceBascule
	}
	var proprio string
	err = tx.QueryRowContext(ctx, `SELECT outil FROM veridian_espace_bail WHERE workspace_id = $1 FOR UPDATE`, ws).Scan(&proprio)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && proprio != outil) {
		return ErrNettoyageRefuse
	}
	if err != nil {
		return err
	}
	var placee int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = $1`, ws).Scan(&placee); err != nil {
		return err
	}
	if placee > 0 {
		return ErrNettoyageRefuse
	}
	if err := avecEspace(ctx, db, ws, nil, func(tx *sql.Tx) error {
		_, e := sharedschema.Delete(ctx, tx, ws)
		return e
	}); err != nil {
		return fmt.Errorf("effacement des lignes copiées : %w", err)
	}
	if degel != nil {
		if err := degel(); err != nil {
			return fmt.Errorf("dégel : %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM veridian_espace_bail WHERE workspace_id = $1 AND outil = $2`, ws, outil); err != nil {
		return err
	}
	return tx.Commit()
}

// ErrEspacePlace : le dégel à la main refuse un espace placé : son retour passe par espace ramener.
var ErrEspacePlace = errors.New("espace placé dans la base partagée : dégel refusé ; le retour passe par espace ramener")

// DegelerEspace : la commande espace degeler. Refuse un espace placé (rien n'est changé).
func DegelerEspace(ctx context.Context, admin *sql.DB, systeme *sql.DB, ws, nom string) error {
	var n int
	if err := systeme.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = $1`, ws).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrEspacePlace
	}
	return degeler(ctx, admin, nom)
}

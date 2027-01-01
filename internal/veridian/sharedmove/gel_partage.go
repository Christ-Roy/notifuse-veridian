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
// Sans verrou consultatif : le déclencheur lit la ligne de gel par sa clé (instantané par instruction). Le gel valide sa
// ligne, puis attend les transactions déjà ouvertes (transactions virtuelles, comme CREATE INDEX CONCURRENTLY), puis
// vérifie la file. Aucun verrou de table, aucune place prise dans la table des verrous de l'espace.

// ErrGelInstable : le gel n'a pas pu être posé (écritures ou prises en charge encore ouvertes) : réessayer.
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

// DelaiAttenteGel : temps accordé aux transactions déjà ouvertes avant la validation du gel. Au dépassement, le gel posé
// est retiré et l'essai recommence plus tard : jamais un client gelé qui attend.
const DelaiAttenteGel = 10 * time.Second

// PoserGelShared gèle l'espace ws dans la base partagée, SANS verrou consultatif (le déclencheur lit la ligne de gel par sa
// clé). Étapes : 1) la ligne de gel est validée ; 2) on attend les transactions virtuelles ouvertes à cet instant, comme
// CREATE INDEX CONCURRENTLY (une écriture déjà commencée finit, une écriture commencée après voit la ligne) ; 3) la file ne
// doit plus avoir de « processing » (un envoi en vol) ; sinon le gel est retiré et l'essai recommence.
func PoserGelShared(ctx context.Context, admin *sql.DB, ws, outil string) error {
	for tour := 0; tour < 120; tour++ {
		err := tenterGelShared(ctx, admin, ws, outil, DelaiAttenteGel)
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrGelInstable) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return ErrGelInstable
}

// Gel en deux temps (fiche 128). Phase « vidange » : la ligne de gel existe, la PRISE EN CHARGE d'un envoi est refusée
// (déclencheur veridian_gel_prise), le reste s'écrit : le marquage après envoi, l'historique et l'automation d'un envoi déjà
// parti finissent. Puis phase « gel » : toute écriture de l'espace est refusée (veridian_gel_controle).
//
// Ordre (un retour arrière, à chaque étape, ne perd aucune écriture) :
//  1. vidange posée ; attente des transactions ouvertes ;
//  2. file sans « processing » (un SMTP en vol finit) : au délai DelaiVidange, la ligne est retirée et l'essai recommence ;
//  3. délai de grâce GraceVidange, pour que les écritures d'après envoi déjà commencées finissent ;
//  4. phase « gel » ; attente des transactions ouvertes ; file revérifiée sans « processing », sinon retour arrière.
//
// DelaiVidange : temps laissé à un envoi en vol (un SMTP peut durer). Au dépassement, rien n'est perdu : l'essai recommence.
// Variable seulement pour que l'essai du délai puisse la raccourcir.
var DelaiVidange = 20 * time.Second

// GraceVidange : délai après la file vide, pour les écritures d'après envoi (historique, automation) déjà commencées.
const GraceVidange = 5 * time.Second

// tenterGelShared : un essai complet. Rend ErrGelInstable si le gel a été retiré faute de place (à réessayer).
func tenterGelShared(ctx context.Context, admin *sql.DB, ws, outil string, delai time.Duration) error {
	if err := avecProprietaire(ctx, admin, nil, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO `+GelTableShared+` (workspace_id, outil, phase) VALUES ($1, $2, 'vidange')`, ws, outil)
		return err
	}); err != nil {
		return fmt.Errorf("gel : %w", err)
	}
	if err := attendreTransactions(ctx, admin, delai); err != nil {
		_ = LeverGelShared(context.Background(), admin, ws)
		return err
	}
	if err := attendreFileLibre(ctx, admin, ws, DelaiVidange); err != nil {
		_ = LeverGelShared(context.Background(), admin, ws)
		return err
	}
	select {
	case <-ctx.Done():
		_ = LeverGelShared(context.Background(), admin, ws)
		return ctx.Err()
	case <-time.After(GraceVidange):
	}
	if err := avecProprietaire(ctx, admin, nil, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE `+GelTableShared+` SET phase = 'gel' WHERE workspace_id = $1`, ws)
		return err
	}); err != nil {
		_ = LeverGelShared(context.Background(), admin, ws)
		return fmt.Errorf("gel : passage en phase gel : %w", err)
	}
	if err := attendreTransactions(ctx, admin, delai); err != nil {
		_ = LeverGelShared(context.Background(), admin, ws)
		return err
	}
	if err := attendreFileLibre(ctx, admin, ws, delai); err != nil {
		_ = LeverGelShared(context.Background(), admin, ws)
		return err
	}
	return nil
}

// attendreFileLibre attend qu'aucune ligne de l'espace ne soit « processing ». Délai borné : ErrGelInstable au dépassement.
// Lu AVEC le contexte de l'espace (sans lui, le propriétaire sous RLS forcée compterait zéro envoi et le gel passerait).
func attendreFileLibre(ctx context.Context, admin *sql.DB, ws string, delai time.Duration) error {
	fin := time.Now().Add(delai)
	for {
		var encours int64
		if err := avecEspace(ctx, admin, ws, nil, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM email_queue WHERE workspace_id = $1 AND status = 'processing'`, ws).Scan(&encours)
		}); err != nil {
			return err
		}
		if encours == 0 {
			return nil
		}
		if time.Now().After(fin) {
			return ErrGelInstable
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// LeverGelShared retire la ligne de gel : l'espace accepte à nouveau les écritures. Propriétaire seulement.
func LeverGelShared(ctx context.Context, admin *sql.DB, ws string) error {
	return avecProprietaire(ctx, admin, nil, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM `+GelTableShared+` WHERE workspace_id = $1`, ws)
		return err
	})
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

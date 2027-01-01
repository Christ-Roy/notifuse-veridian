package sharedmove

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrPasEfface : l'espace n'est pas marqué supprimé. Rien n'est levé ni effacé.
var ErrPasEfface = errors.New("espace non marqué supprimé : rien n'est levé ni effacé")

// EffacerEspaceSupprime : effacement d'un espace marqué supprimé (etat « efface »), dans l'ordre : levée du gel
// d'effacement (le seul gel que le chef lève pour un espace supprimé), effacement des lignes par effacerLignes (la porte
// applicative : elle refuse tant que le gel tient), contrôle par le propriétaire (zéro ligne pour cet espace, avec le
// contexte de l'espace posé), puis suppression de la ligne de résidu. Aucune autre ligne n'est touchée : les voisins
// restent, l'espace effacé n'est jamais re-vérifié avec la base dédiée.
func EffacerEspaceSupprime(ctx context.Context, owner, sys *sql.DB, ws string, effacerLignes func(context.Context, string) (int64, error)) (int64, error) {
	var etat string
	err := sys.QueryRowContext(ctx, `SELECT etat FROM veridian_espace_partage WHERE workspace_id = $1`, ws).Scan(&etat)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("espace %s inconnu : rien à effacer", ws)
	}
	if err != nil {
		return 0, err
	}
	if etat != "efface" {
		return 0, fmt.Errorf("%w (%s)", ErrPasEfface, ws)
	}
	if err := LeverGelEffacement(ctx, owner, sys, ws); err != nil {
		return 0, fmt.Errorf("levée du gel d'effacement : %w", err)
	}
	n, err := effacerLignes(ctx, ws)
	if err != nil {
		return n, fmt.Errorf("effacement des lignes : %w", err)
	}
	var total int64
	if err := avecEspace(ctx, owner, ws, nil, func(tx *sql.Tx) error {
		tables, err := Catalogue(ctx, tx)
		if err != nil {
			return err
		}
		_, n, err := compterParTable(ctx, tx, ws, tables)
		total = n
		return err
	}); err != nil {
		return n, fmt.Errorf("contrôle après effacement : %w", err)
	}
	if total != 0 {
		return n, fmt.Errorf("effacement incomplet : %d ligne(s) restent pour %s", total, ws)
	}
	if _, err := sys.ExecContext(ctx, `DELETE FROM veridian_espace_residu WHERE workspace_id = $1`, ws); err != nil {
		return n, fmt.Errorf("suppression du résidu : %w", err)
	}
	return n, nil
}

package sharedmove

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
)

// Les deux SEULES portes de l'outil vers le propriétaire de la base partagée. Le propriétaire de production n'est ni
// superutilisateur ni BYPASSRLS : la RLS forcée s'applique à lui. Sans app.workspace_id, il lit ZÉRO ligne, sans erreur,
// et écrit sans contrôle d'espace. Donc :
//   - avecEspace : toute donnée d'un espace. Transaction, app.workspace_id posé en local, validation à la fin.
//   - avecProprietaire : les objets hors RLS (registre des versions, table de gel, catalogue). Aucune donnée d'espace.
// Aucune requête sur le propriétaire ne part hors de ces deux fonctions (garde : TestSharedmoveNePasteAdminNu).

// avecEspace exécute f dans une transaction du propriétaire, avec le contexte de l'espace ws posé (local à la transaction).
func avecEspace(ctx context.Context, admin *sql.DB, ws string, opts *sql.TxOptions, f func(tx *sql.Tx) error) error {
	if ws == "" {
		return errors.New("espace vide : aucune opération sur la base partagée sans espace")
	}
	return transaction(ctx, admin, opts, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `SELECT set_config($1, $2, true)`, sharedschema.SettingName, ws); err != nil {
			return err
		}
		return f(tx)
	})
}

// avecProprietaire exécute f dans une transaction du propriétaire, SANS contexte d'espace : objets hors RLS seulement.
func avecProprietaire(ctx context.Context, admin *sql.DB, opts *sql.TxOptions, f func(tx *sql.Tx) error) error {
	return transaction(ctx, admin, opts, f)
}

func transaction(ctx context.Context, admin *sql.DB, opts *sql.TxOptions, f func(tx *sql.Tx) error) error {
	if admin == nil {
		return errors.New("propriétaire de la base partagée absent")
	}
	tx, err := admin.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

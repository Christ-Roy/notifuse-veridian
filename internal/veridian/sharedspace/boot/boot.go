// Package boot prépare la base partagée au démarrage et l'entretient (fiche 119, étape 4), toujours en propriétaire, jamais avec
// le rôle applicatif : création du schéma sur une base vide, migrations, isolation des tables neuves, droits, partitions.
package boot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/database"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/journaldecisions"
	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/Notifuse/notifuse/internal/veridian/sharedtriggers"
)

// verrou : deux exemplaires démarrent ensemble, un seul prépare à la fois. Verrou de session sur la connexion unique du propriétaire.
const verrou = `hashtext('veridian_base_partagee_boot')`

// Result : ce que la préparation a fait.
type Result struct {
	Created bool
	Played  []int
}

// Prepare met la base partagée à jour. owner n'a qu'une connexion (VeridianSharedOwner). ids : les espaces qui y vivent.
// Rejouable : sur une base à jour, aucune instruction de schéma ne part.
func Prepare(ctx context.Context, owner *sql.DB, appRole string, migs *veridianmig.Registry, ids []string) (res Result, err error) {
	if appRole == "" {
		return res, errors.New("base partagée : rôle applicatif requis")
	}
	if _, err := owner.ExecContext(ctx, `SELECT pg_advisory_lock(`+verrou+`)`); err != nil {
		return res, fmt.Errorf("base partagée, verrou : %w", err)
	}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_, _ = owner.ExecContext(c, `SELECT pg_advisory_unlock(`+verrou+`)`)
	}()
	if err := sharedschema.RoleFerme(ctx, owner, appRole); err != nil { // avant toute table : un rôle ouvert n'aura rien à lire
		return res, fmt.Errorf("base partagée : %w", err)
	}
	var exists bool
	if err := owner.QueryRowContext(ctx, `SELECT to_regclass('public.contacts') IS NOT NULL`).Scan(&exists); err != nil {
		return res, err
	}
	if !exists {
		if err := database.InitializeWorkspaceDatabase(owner); err != nil {
			return res, fmt.Errorf("base partagée, tables : %w", err)
		}
		res.Created = true
	}
	// « plateforme » : au premier passage aucun espace n'existe, les fonctions Go des migrations (partitions) tournent quand même une fois.
	if err := avecReprise(ctx, "migrations", func() error {
		var e error
		res.Played, e = migs.ApplyShared(ctx, owner, append([]string{"plateforme"}, ids...))
		return e
	}); err != nil {
		return res, err
	}
	return res, Isolate(ctx, owner, appRole)
}

// Reprise sur verrou : un ALTER qui ne prend pas son verrou dans le délai (55P03, voir pkg/database) rend la main, au lieu de
// bloquer les clients derrière lui. On attend, puis on rejoue : les migrations sont tenues par version, et Isolate est rejouable.
var (
	tentativesVerrou = 12
	attenteVerrou    = 5 * time.Second
)

func avecReprise(ctx context.Context, nom string, f func() error) error {
	var err error
	for i := 0; i < tentativesVerrou; i++ {
		if err = f(); err == nil || !verrouTropLong(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(attenteVerrou):
		}
	}
	return fmt.Errorf("base partagée, %s : verrou non obtenu après %d essais : %w", nom, tentativesVerrou, err)
}

// verrouTropLong : l'erreur PostgreSQL « lock_not_available », seule reprise permise.
func verrouTropLong(err error) bool {
	var pe *pq.Error
	return errors.As(err, &pe) && pe.Code == "55P03"
}

// Isolate pose le déclencheur commun, l'isolation de toute table neuve (partitions comprises) et les droits du rôle applicatif.
func Isolate(ctx context.Context, owner *sql.DB, appRole string) error {
	var posed bool
	if err := owner.QueryRowContext(ctx, `SELECT to_regclass('public.`+sharedtriggers.Table+`') IS NOT NULL`).Scan(&posed); err != nil {
		return err
	}
	if !posed {
		for _, q := range sharedtriggers.Statements {
			if _, err := owner.ExecContext(ctx, q); err != nil {
				return fmt.Errorf("base partagée, déclencheur commun : %w", err)
			}
		}
	}
	if err := avecReprise(ctx, "isolation", func() error {
		_, e := sharedschema.Transform(ctx, owner)
		return e
	}); err != nil {
		return fmt.Errorf("base partagée, isolation : %w", err)
	}
	if err := sharedschema.GrantAppRole(ctx, owner, appRole); err != nil {
		return fmt.Errorf("base partagée, droits : %w", err)
	}
	return nil
}

// Maintain crée les partitions à venir du journal d'envoi et retire les échues, une fois pour tous les espaces, puis isole les
// neuves. Sur une base dédiée, c'est l'écriture du journal qui le fait ; ici le rôle applicatif n'a pas ce droit.
func Maintain(ctx context.Context, owner *sql.DB, appRole string, now time.Time) ([]string, error) {
	dropped, err := journaldecisions.Maintain(ctx, owner, now)
	if err != nil {
		return dropped, fmt.Errorf("base partagée, partitions : %w", err)
	}
	return dropped, Isolate(ctx, owner, appRole)
}

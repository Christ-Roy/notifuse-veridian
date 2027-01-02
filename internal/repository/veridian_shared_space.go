package repository

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
	pkgDatabase "github.com/Notifuse/notifuse/pkg/database"
)

// Un espace de la base partagée n'a pas de base à créer ni à retirer (fiche 119, étape 4) : naître, c'est une ligne de
// placement ; disparaître, c'est une marque, puis l'effacement de ses lignes par le chef (sharedspace.Sweep).

// veridianSharedBorn place un nouvel espace dans la base partagée si le réglage le demande. done = false : base dédiée.
func (r *workspaceRepository) veridianSharedBorn(ctx context.Context, workspaceID string) (done bool, err error) {
	if !pkgDatabase.VeridianSharedNew(workspaceID) {
		return false, nil
	}
	p, ok := r.connectionManager.(interface {
		VeridianSharedReady(ctx context.Context, workspaceID string) error
	})
	if !ok {
		return true, errors.New("base partagée : gestionnaire de connexions inattendu")
	}
	if err := p.VeridianSharedReady(ctx, workspaceID); err != nil {
		return true, err
	}
	return true, sharedspace.Born(ctx, r.systemDB, workspaceID)
}

// veridianSharedErase marque l'espace supprimé s'il vit dans la base partagée.
func (r *workspaceRepository) veridianSharedErase(ctx context.Context, workspaceID string) (done bool, err error) {
	if !pkgDatabase.VeridianSharedEnabled() {
		return false, nil
	}
	done, err = sharedspace.Erase(ctx, r.systemDB, workspaceID)
	if done && r.connectionManager != nil {
		_ = r.connectionManager.CloseWorkspaceConnection(workspaceID)
	}
	return done, err
}

// VeridianDropLeftBases retire TOUTE base qu'un espace supprimé laisse derrière lui. Un espace déplacé garde son ancienne base en secours, un espace
// ramené a la sienne ET des lignes partagées : DeleteDatabase, qui s'arrête à la base partagée, les laissait (02/01/2027, vu en préproduction).
// Appelé par l'effacement DÉFINITIF seul : la purge du Hub, refusée avant l'échéance des 30 jours, et Delete. Jamais par la suppression du Hub, qui
// marque l'espace et se restaure, ni par l'échec d'une création : une base d'avant n'y est pas à nous. Désignation par l'identifiant exact.
func (r *workspaceRepository) VeridianDropLeftBases(ctx context.Context, workspaceID string) error {
	if !pkgDatabase.VeridianSharedEnabled() {
		return nil
	}
	rows, err := r.systemDB.QueryContext(ctx, `SELECT datname FROM pg_database WHERE NOT datistemplate ORDER BY datname`)
	if err != nil {
		return fmt.Errorf("bases laissées par %s : %w", workspaceID, err)
	}
	var all []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			_ = rows.Close()
			return err
		}
		all = append(all, n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_ = rows.Close()
	for _, name := range veridianLeftBases(all, r.dbConfig.Prefix, workspaceID) {
		if err := veridianForceDropByDBName(ctx, r.systemDB, name, nil); err != nil {
			return err
		}
	}
	return nil
}

// veridianLeftBases : la base de cet espace et ses archives de retour (sharedmove.NomArchive, horodatées à la minute), et aucune autre.
func veridianLeftBases(all []string, prefix, workspaceID string) []string {
	safe := strings.ReplaceAll(workspaceID, "-", "_")
	archive := regexp.MustCompile(`^notifuse_archive_` + regexp.QuoteMeta(safe) + `_[0-9]{12}(_[0-9]+)?$`)
	var out []string
	for _, n := range all {
		if n == prefix+"_ws_"+safe || archive.MatchString(n) {
			out = append(out, n)
		}
	}
	return out
}

// VeridianIsShared dit si l'espace vit dans la base partagée.
func (r *workspaceRepository) VeridianIsShared(ctx context.Context, workspaceID string) (bool, error) {
	p, ok := r.connectionManager.(veridianPlacement)
	if !ok {
		return false, nil
	}
	return p.VeridianIsShared(ctx, workspaceID)
}

// Package sharedschema construit la base PARTAGÉE de Mail : tous les espaces clients vivent dans les
// mêmes tables, isolés par la sécurité par ligne (RLS) de PostgreSQL 17. Fiche 119, lot B.
//
// Le schéma n'est jamais écrit à la main : Create part d'un schéma d'espace normal (tables upstream
// et migrations Veridian), puis Transform lit le catalogue PostgreSQL et transforme chaque table,
// partitions comprises. Transform est idempotente : une table neuve créée par une migration future
// est transformée au passage suivant. Les bases d'espace existantes ne changent pas.
package sharedschema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Notifuse/notifuse/internal/database"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
)

const (
	// WorkspaceColumn isole un espace dans la base partagée.
	WorkspaceColumn = "workspace_id"
	// SettingName est le réglage de SESSION posé par la porte (tenantdb.Pool.Workspace) à chaque emprunt
	// de connexion : jamais SET LOCAL. L'expression de la politique ne change pas.
	SettingName = tenantdb.Setting
	// PolicyName est la seule politique de la base partagée.
	PolicyName = "veridian_shared_isolation"
	// LedgerTable est l'exception nommée : le registre des migrations est commun à la base, pas à un
	// espace. Il reste hors transformation et hors des droits du rôle applicatif.
	LedgerTable = "veridian_migrations"
	// platformID sert uniquement à ApplyToNewWorkspace pendant la création (journal, partitions).
	platformID = "plateforme"
)

// Finding : ce que la transformation signale sans le corriger.
type Finding struct {
	Kind   string
	Object string
	Detail string
}

// Report : ce qu'une transformation a fait.
type Report struct {
	Relations   []string
	Constraints []string
	Indexes     []string
	ForeignKeys []string
	Policies    []string
	Findings    []Finding
}

// Create construit la base partagée sur une base vide : schéma d'espace normal (tables upstream et
// migrations Veridian), transformation, puis droits du rôle applicatif. db doit être connecté en
// propriétaire non superutilisateur.
func Create(ctx context.Context, db *sql.DB, appRole string) (*Report, error) {
	if appRole == "" {
		return nil, errors.New("sharedschema : rôle applicatif requis")
	}
	if err := database.InitializeWorkspaceDatabase(db); err != nil {
		return nil, fmt.Errorf("schéma d'espace : %w", err)
	}
	if err := veridianmig.ApplyToNewWorkspace(db, platformID); err != nil {
		return nil, fmt.Errorf("migrations Veridian : %w", err)
	}
	rep, err := Transform(ctx, db)
	if err != nil {
		return nil, err
	}
	if err := GrantAppRole(ctx, db, appRole); err != nil {
		return nil, err
	}
	return rep, nil
}

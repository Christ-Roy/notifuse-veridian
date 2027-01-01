package database

import (
	"database/sql"
	"os"

	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
	"github.com/Notifuse/notifuse/pkg/pgdial"
)

// tenantContextEnv : « on » fait porter son espace (app.workspace_id) à chaque connexion d'une base dédiée, comme dans
// la base partagée (fiche 119, étape 2). Toute autre valeur : connexions nues. Retour en arrière sans livraison.
const tenantContextEnv = "VERIDIAN_TENANT_CONTEXT"

// openWorkspacePool ouvre le pool d'un espace : transport durci (fiche 81) et contexte d'espace.
func openWorkspacePool(dsn, workspaceID string) (*sql.DB, error) {
	if os.Getenv(tenantContextEnv) == "on" {
		var err error
		if dsn, err = tenantdb.WithContext(dsn, workspaceID); err != nil {
			return nil, err
		}
	}
	return pgdial.Open("postgres", dsn)
}

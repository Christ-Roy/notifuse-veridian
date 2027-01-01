package sharedschema

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/lib/pq"
)

// FonctionsFermees : ce que le rôle applicatif ne doit pas pouvoir appeler. set_config change l'espace de la session ; les autres
// exécutent un texte SQL reçu en argument, que la porte (tenantdb) ne voit pas passer ; les deux dernières montrent le texte des requêtes en
// cours du même rôle, donc celles des autres espaces (pg_stat_activity passe par elles).
var FonctionsFermees = []string{"set_config", "query_to_xml", "query_to_xmlschema", "query_to_xml_and_xmlschema", "cursor_to_xml",
	"cursor_to_xmlschema", "ts_stat", "ts_rewrite", "pg_stat_get_activity", "pg_stat_get_backend_activity"}

// RoleFerme refuse un rôle applicatif qui garderait un moyen de sortir de son espace depuis une injection SQL : une de ces fonctions, un
// langage (DO), des tables temporaires ou la création d'objets. Ces droits se retirent en administrateur : scripts/base-partagee/creer.sql.
func RoleFerme(ctx context.Context, db *sql.DB, role string) error {
	var ouvert string
	err := db.QueryRowContext(ctx, `SELECT COALESCE(string_agg(quoi, ', ' ORDER BY quoi), '') FROM (
		SELECT p.oid::regprocedure::text AS quoi FROM pg_proc p WHERE p.pronamespace = 'pg_catalog'::regnamespace AND p.proname = ANY($2)
			AND has_function_privilege($1, p.oid, 'EXECUTE')
		UNION ALL SELECT 'langage ' || lanname FROM pg_language WHERE lanpltrusted AND lanname <> 'sql' AND has_language_privilege($1, oid, 'USAGE')
		UNION ALL SELECT 'tables temporaires' WHERE has_database_privilege($1, current_database(), 'TEMPORARY')
		UNION ALL SELECT 'création dans public' WHERE has_schema_privilege($1, 'public', 'CREATE')) x`, role, pq.Array(FonctionsFermees)).Scan(&ouvert)
	if err != nil {
		return fmt.Errorf("droits de %s illisibles : %w", role, err)
	}
	if ouvert != "" {
		return fmt.Errorf("rôle %s encore ouvert (%s) : rejouer scripts/base-partagee/creer.sql", role, ouvert)
	}
	return nil
}

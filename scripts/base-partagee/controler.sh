#!/usr/bin/env bash
# La séparation des clients tient-elle dans cette base partagée ? (fiche 119). Lecture seule. À jouer après creer.sql, et après TOUTE restauration.
#   scripts/base-partagee/controler.sh psql -U postgres -d notifuse_partagee
#   scripts/base-partagee/controler.sh kubectl -n <ns> exec -i <pod> -- psql -U postgres -d notifuse_partagee
# Les arguments sont la commande psql à lancer, en administrateur ou en propriétaire. ROLE=notifuse_app par défaut.
# Sortie : 0 tout tient · 1 un écart, nommé · 2 non abouti (base injoignable, rôle absent, sortie incomplète).
set -u
[ $# -gt 0 ] || { sed -n 2,7p "$0"; exit 2; }
ROLE=${ROLE:-notifuse_app}
[[ $ROLE =~ ^[a-z0-9_]+$ ]] || { echo "NON ABOUTI : nom de rôle refusé"; exit 2; }
sortie=$("$@" -X -At -v ON_ERROR_STOP=1 2>&1 <<SQL
BEGIN READ ONLY;
SELECT 'ROLE ' || count(*) FROM pg_roles WHERE rolname = '$ROLE';
SELECT 'ECART rôle superutilisateur, BYPASSRLS, créateur ou membre d''un autre rôle' FROM pg_roles r WHERE rolname = '$ROLE'
  AND (rolsuper OR rolbypassrls OR rolcreatedb OR rolcreaterole OR EXISTS (SELECT 1 FROM pg_auth_members m WHERE m.member = r.oid));
SELECT 'ECART fonction ouverte : ' || p.oid::regprocedure FROM pg_proc p WHERE p.pronamespace = 'pg_catalog'::regnamespace
  AND p.proname IN ('set_config', 'query_to_xml', 'query_to_xmlschema', 'query_to_xml_and_xmlschema', 'cursor_to_xml', 'cursor_to_xmlschema', 'ts_stat', 'ts_rewrite',
    'pg_stat_get_activity', 'pg_stat_get_backend_activity')
  AND has_function_privilege('$ROLE', p.oid, 'EXECUTE');
SELECT 'ECART fonction aux droits d''un autre : ' || p.oid::regprocedure FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
  WHERE p.prosecdef AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND has_schema_privilege('$ROLE', n.oid, 'USAGE') AND has_function_privilege('$ROLE', p.oid, 'EXECUTE');
SELECT 'ECART langage ouvert : ' || lanname FROM pg_language WHERE lanpltrusted AND lanname <> 'sql' AND has_language_privilege('$ROLE', oid, 'USAGE');
SELECT 'ECART tables temporaires permises' WHERE has_database_privilege('$ROLE', current_database(), 'TEMPORARY');
SELECT 'ECART création permise dans ' || nspname FROM pg_namespace WHERE nspname NOT LIKE 'pg\\_%' AND has_schema_privilege('$ROLE', oid, 'CREATE');
SELECT 'ECART le rôle possède ' || c.oid::regclass FROM pg_class c JOIN pg_roles r ON r.oid = c.relowner WHERE r.rolname = '$ROLE';
SELECT 'ECART table lisible sans séparation forcée : ' || c.oid::regclass FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
  WHERE n.nspname NOT IN ('pg_catalog', 'information_schema') AND c.relkind IN ('r', 'p', 'm', 'v', 'f')
  AND has_table_privilege('$ROLE', c.oid, 'SELECT, INSERT, UPDATE, DELETE')
  AND NOT (c.relrowsecurity AND c.relforcerowsecurity AND EXISTS (SELECT 1 FROM pg_policy p WHERE p.polrelid = c.oid))
  -- La table des gels (fiche 128) : le propriétaire l'écrit sans contexte d'espace, donc pas de FORCE. Tolérée si le rôle ne fait que la lire, sous sa règle.
  AND NOT (c.relname = 'veridian_espace_gel' AND c.relrowsecurity AND EXISTS (SELECT 1 FROM pg_policy p WHERE p.polrelid = c.oid)
    AND NOT has_table_privilege('$ROLE', c.oid, 'INSERT, UPDATE, DELETE, TRUNCATE'));
SELECT 'ECART règle qui ne lit pas l''espace : ' || p.polrelid::regclass || ' ' || p.polname FROM pg_policy p
  WHERE COALESCE(pg_get_expr(p.polqual, p.polrelid), '') NOT LIKE '%app.workspace_id%';
SELECT 'ECART règle qui laisse écrire chez un autre : ' || p.polrelid::regclass || ' ' || p.polname FROM pg_policy p
  WHERE p.polwithcheck IS NOT NULL AND pg_get_expr(p.polwithcheck, p.polrelid) NOT LIKE '%app.workspace_id%';
SELECT 'TABLES ' || count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND c.relrowsecurity;
COMMIT;
SELECT 'FIN';
SQL
) || { echo "NON ABOUTI : ${sortie:0:400}"; exit 2; }
grep -qx 'ROLE 1' <<<"$sortie" || { echo "NON ABOUTI : rôle $ROLE absent"; exit 2; }
grep -qx FIN <<<"$sortie" || { echo "NON ABOUTI : sortie incomplète"; exit 2; }
if grep '^ECART' <<<"$sortie"; then exit 1; fi
echo "OK : $(sed -n 's/^TABLES //p' <<<"$sortie") tables séparées, rôle $ROLE fermé"

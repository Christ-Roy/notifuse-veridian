-- Base partagée de Mail (fiche 119). À jouer UNE fois par un administrateur de la grappe, sur la base « postgres » :
--   psql -v ON_ERROR_STOP=1 -v proprietaire=notifuse -v limite=90 -f creer.sql
-- Le mot de passe de notifuse_app se pose à part (\password notifuse_app), jamais dans ce fichier ni sur la ligne de commande.
-- Les tables, l'isolation et les droits sont posés par Mail lui-même à son démarrage (internal/veridian/sharedspace/boot).
--
-- JAMAIS de répartiteur en mode transaction (PgBouncer, Pooler CNPG) devant cette base : l'espace de chaque client est porté par la
-- SESSION PostgreSQL. Un tel répartiteur ferait passer une session d'un client à l'autre sans que Mail le sache.
\set ON_ERROR_STOP on

-- Rôle applicatif : ni propriétaire, ni superutilisateur, ni BYPASSRLS. Mail refuse de démarrer la base s'il a l'un des trois.
SELECT 'CREATE ROLE notifuse_app LOGIN' WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'notifuse_app') \gexec
ALTER ROLE notifuse_app NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT CONNECTION LIMIT :limite;

SELECT 'CREATE DATABASE notifuse_partagee OWNER ' || quote_ident(:'proprietaire') WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'notifuse_partagee') \gexec
REVOKE ALL ON DATABASE notifuse_partagee FROM PUBLIC;
GRANT CONNECT ON DATABASE notifuse_partagee TO notifuse_app;
SELECT 'GRANT CONNECT ON DATABASE notifuse_partagee TO pgsaas_mon' WHERE EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pgsaas_mon') \gexec

\connect notifuse_partagee
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
ALTER SCHEMA public OWNER TO :"proprietaire";

-- Second verrou (relecture de l'infra, 01/01/2027). Une injection SQL ne doit pas pouvoir changer l'espace de la connexion : le rôle applicatif
-- perd set_config, les fonctions qui exécutent un texte SQL, et l'usage de plpgsql (DO). Les déclencheurs marchent : PostgreSQL ne demande
-- l'usage du langage qu'à la création d'une fonction. Retiré à PUBLIC, donc rendu au propriétaire, qui migre la base. Mail refuse de préparer
-- la base tant que ces droits restent (sharedschema.RoleFerme). Un rôle ordinaire qui ferait un pg_dump de CETTE base aurait besoin de set_config.
SELECT format('REVOKE EXECUTE ON FUNCTION %s FROM PUBLIC', oid::regprocedure), format('GRANT EXECUTE ON FUNCTION %s TO %I', oid::regprocedure, :'proprietaire')
FROM pg_proc WHERE pronamespace = 'pg_catalog'::regnamespace AND proname IN ('set_config', 'query_to_xml', 'query_to_xmlschema',
	'query_to_xml_and_xmlschema', 'cursor_to_xml', 'cursor_to_xmlschema', 'ts_stat', 'ts_rewrite', 'pg_stat_get_activity', 'pg_stat_get_backend_activity') \gexec
-- La surveillance garde la vue des requêtes en cours.
SELECT format('GRANT EXECUTE ON FUNCTION %s TO pg_monitor', oid::regprocedure) FROM pg_proc
WHERE pronamespace = 'pg_catalog'::regnamespace AND proname IN ('pg_stat_get_activity', 'pg_stat_get_backend_activity') \gexec
-- pg_stat_statements (présente en production, absente en préproduction) : ses vues et ses fonctions sont ouvertes à PUBLIC d'origine.
SELECT format('REVOKE ALL ON %s FROM PUBLIC', d.objid::regclass), format('GRANT SELECT ON %s TO pg_monitor', d.objid::regclass)
FROM pg_depend d JOIN pg_extension e ON e.oid = d.refobjid AND d.refclassid = 'pg_extension'::regclass
WHERE d.deptype = 'e' AND d.classid = 'pg_class'::regclass AND e.extname = 'pg_stat_statements' \gexec
SELECT format('REVOKE EXECUTE ON FUNCTION %s FROM PUBLIC', d.objid::regprocedure), format('GRANT EXECUTE ON FUNCTION %s TO pg_monitor', d.objid::regprocedure)
FROM pg_depend d JOIN pg_extension e ON e.oid = d.refobjid AND d.refclassid = 'pg_extension'::regclass
WHERE d.deptype = 'e' AND d.classid = 'pg_proc'::regclass AND e.extname = 'pg_stat_statements' \gexec
REVOKE USAGE ON LANGUAGE plpgsql FROM PUBLIC;
GRANT USAGE ON LANGUAGE plpgsql TO :"proprietaire";

-- Contrôle : une ligne, toutes les colonnes à « f », sinon rien ne doit s'y brancher.
SELECT rolsuper AS superutilisateur, rolbypassrls AS contourne_rls, rolcreatedb AS cree_des_bases,
	pg_has_role('notifuse_app', :'proprietaire', 'MEMBER') AS membre_du_proprietaire,
	has_function_privilege('notifuse_app', 'pg_catalog.set_config(text,text,boolean)', 'EXECUTE') AS change_de_client,
	has_language_privilege('notifuse_app', 'plpgsql', 'USAGE') AS execute_du_code, has_database_privilege('notifuse_app', current_database(), 'TEMPORARY') AS tables_temporaires
FROM pg_roles WHERE rolname = 'notifuse_app';

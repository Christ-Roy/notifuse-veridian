#!/usr/bin/env bash
# compte-ordinaire.sh <compte> <commande psql...> : donne TOUTES les bases de Mail d'un serveur à un compte ordinaire, comme en production (fiche 119).
#
# Pourquoi (01/01/2027) : la préproduction se connectait en superutilisateur. Il ignore la séparation par client et tous les droits : un outil qui aurait
# rendu une base vide en production y était vert. Le compte doit déjà exister (LOGIN, CREATEDB, ni SUPERUSER ni BYPASSRLS).
# Ce qui change de propriétaire : les bases notifuse_*, et dans chacune les tables, vues, séquences, fonctions, types et schémas qui ne viennent pas d'une
# extension. Aucune donnée touchée. Rejouable : un second passage ne trouve rien. Retour arrière : le même script avec « postgres ».
#   scripts/base-partagee/compte-ordinaire.sh notifuse kubectl -n notifuse-staging exec -i deploy/notifuse-staging-db -- psql -U postgres
# Sorties : 0 tout appartient au compte, 1 il reste des objets à un autre, 2 non abouti.
set -u
compte="${1:-}"; shift || true
case "$compte" in ''|*[!a-z0-9_]*) echo "usage : compte-ordinaire.sh <compte> <commande psql...>"; exit 2;; esac
[ $# -gt 0 ] || { echo "NON ABOUTI : commande psql manquante"; exit 2; }
# Trois essais par appel : une connexion au cluster tombe parfois au milieu de centaines d'appels (01/01/2027, deux fois). Chaque écriture est une
# transaction qui ne fait que corriger un écart : la rejouer est sans effet. L'entrée se donne en texte, pour être relue à chaque essai.
CMD=("$@" -X -At -q -v ON_ERROR_STOP=1)
jouer() { # jouer <base> <sql>
  local i out c=1
  for i in 1 2 3; do
    out=$("${CMD[@]}" -d "$1" <<<"$2" 2>"$ERR"); c=$?
    [ "$c" = 0 ] && { [ -z "$out" ] || printf '%s\n' "$out"; return 0; }
    sleep 2
  done
  tail -2 "$ERR" >&2; return "$c"
}
ERR=$(mktemp); trap 'rm -f "$ERR"' EXIT
etat=$(jouer postgres "SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = '$compte'") || { echo "NON ABOUTI : serveur illisible"; exit 2; }
case "$etat" in f) ;; t) [ "$compte" = postgres ] || { echo "NON ABOUTI : $compte n'est pas un compte ordinaire"; exit 2; } ;; *) echo "NON ABOUTI : compte $compte absent"; exit 2;; esac
bases=$(jouer postgres "SELECT datname FROM pg_database WHERE datname LIKE 'notifuse\_%' AND NOT datistemplate ORDER BY 1") || { echo "NON ABOUTI : bases illisibles"; exit 2; }
[ -n "$bases" ] || { echo "NON ABOUTI : aucune base notifuse_*"; exit 2; }

# Les ordres à jouer, un par objet mal possédé. Un objet d'extension garde son propriétaire ; une séquence liée à une colonne suit sa table.
ordres="WITH hors AS (SELECT classid, objid FROM pg_depend WHERE deptype = 'e'),
s AS (SELECT oid, nspname FROM pg_namespace n WHERE nspname NOT LIKE 'pg\_%' AND nspname <> 'information_schema' AND NOT EXISTS (SELECT 1 FROM hors WHERE classid = 'pg_namespace'::regclass AND objid = n.oid)),
r AS (SELECT oid FROM pg_roles WHERE rolname = '$compte')
SELECT 1, format('ALTER %s %I.%I OWNER TO %I', CASE c.relkind WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW' WHEN 'S' THEN 'SEQUENCE' ELSE 'TABLE' END, s.nspname, c.relname, '$compte')
  FROM pg_class c JOIN s ON s.oid = c.relnamespace, r WHERE c.relkind IN ('r','p','v','m','S') AND c.relowner <> r.oid
   AND NOT EXISTS (SELECT 1 FROM hors WHERE classid = 'pg_class'::regclass AND objid = c.oid)
   AND NOT (c.relkind = 'S' AND EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.refclassid = 'pg_class'::regclass AND d.deptype IN ('a','i')))
UNION ALL SELECT 2, format('ALTER ROUTINE %s OWNER TO %I', p.oid::regprocedure, '$compte') FROM pg_proc p JOIN s ON s.oid = p.pronamespace, r
  WHERE p.proowner <> r.oid AND NOT EXISTS (SELECT 1 FROM hors WHERE classid = 'pg_proc'::regclass AND objid = p.oid)
UNION ALL SELECT 3, format('ALTER TYPE %I.%I OWNER TO %I', s.nspname, t.typname, '$compte') FROM pg_type t JOIN s ON s.oid = t.typnamespace, r
  WHERE t.typowner <> r.oid AND t.typtype IN ('e','d') AND NOT EXISTS (SELECT 1 FROM hors WHERE classid = 'pg_type'::regclass AND objid = t.oid)
UNION ALL SELECT 4, format('ALTER SCHEMA %I OWNER TO %I', s.nspname, '$compte') FROM pg_namespace n JOIN s ON s.oid = n.oid, r
  WHERE n.nspowner <> r.oid AND s.nspname <> 'public'"

# Un propriétaire peut avoir perdu ses propres droits (REVOKE sur la table : relacl sans lui). Un superutilisateur ne le voit pas, un compte ordinaire est refusé.
droits="WITH s AS (SELECT oid, nspname FROM pg_namespace WHERE nspname NOT LIKE 'pg\_%' AND nspname <> 'information_schema'), r AS (SELECT oid FROM pg_roles WHERE rolname = '$compte')
SELECT 1, format('GRANT ALL ON %s %I.%I TO %I', CASE c.relkind WHEN 'S' THEN 'SEQUENCE' ELSE 'TABLE' END, s.nspname, c.relname, '$compte')
  FROM pg_class c JOIN s ON s.oid = c.relnamespace JOIN r ON r.oid = c.relowner WHERE c.relkind IN ('r','p','v','m','S') AND c.relacl IS NOT NULL
   AND (SELECT count(*) FROM aclexplode(c.relacl) a WHERE a.grantee = r.oid) < (SELECT count(*) FROM aclexplode(acldefault(CASE c.relkind WHEN 'S' THEN 's' ELSE 'r' END::\"char\", r.oid)) a WHERE a.grantee = r.oid)
UNION ALL SELECT 2, format('GRANT EXECUTE ON ROUTINE %s TO %I', p.oid::regprocedure, '$compte') FROM pg_proc p JOIN s ON s.oid = p.pronamespace JOIN r ON r.oid = p.proowner
  WHERE p.proacl IS NOT NULL AND NOT EXISTS (SELECT 1 FROM aclexplode(p.proacl) a WHERE a.grantee = r.oid)"

reste=0; changes=0; rendus=0
while read -r b; do
  n=$(jouer "$b" "SELECT count(*) FROM ($ordres) x") || { echo "NON ABOUTI : $b illisible"; exit 2; }
  if [ "$n" -gt 0 ]; then
    o=$(jouer "$b" "SELECT o || ';' FROM ($ordres) x(k, o) ORDER BY k") && jouer "$b" "BEGIN; SET LOCAL lock_timeout = '10s'; $o COMMIT;" || { echo "ÉCHEC : $b, rien n'y a changé"; reste=$((reste + n)); continue; }
  fi
  jouer postgres "ALTER DATABASE \"$b\" OWNER TO \"$compte\"" || { echo "ÉCHEC : propriétaire de $b"; reste=$((reste + 1)); }
  n2=$(jouer "$b" "SELECT count(*) FROM ($ordres) x") || exit 2
  d=$(jouer "$b" "SELECT count(*) FROM ($droits) x") || { echo "NON ABOUTI : droits de $b illisibles"; exit 2; }
  if [ "$d" -gt 0 ]; then
    o=$(jouer "$b" "SELECT o || ';' FROM ($droits) x(k, o) ORDER BY k") && jouer "$b" "BEGIN; SET LOCAL lock_timeout = '10s'; $o COMMIT;" || echo "ÉCHEC : droits de $b"
    d2=$(jouer "$b" "SELECT count(*) FROM ($droits) x") || exit 2
    rendus=$((rendus + d - d2)); reste=$((reste + d2)); echo "$b : $d droit(s) perdus par le propriétaire, $d2 restant(s)"
  fi
  changes=$((changes + n - n2)); reste=$((reste + n2))
done <<<"$bases"
echo "$(wc -l <<<"$bases") base(s), $changes objet(s) donnés à $compte, $rendus droit(s) rendus, $reste restant(s)"
[ "$reste" = 0 ] || exit 1

#!/usr/bin/env bash
# tests-integration.sh : la suite amont tests/integration, test par test, sur un PostgreSQL jetable, en comparant deux variantes (01/01/2027, fiche 119).
# Jouée d'un bloc, elle s'arrête au premier test qui panique (TestBlogAPI, déjà dans la référence) et ne juge plus rien. Chaque test a donc son processus.
# Usage : scripts/ci/tests-integration.sh <référence> <variante> [motif de tests]     ex. « "" VERIDIAN_TENANT_CONTEXT=on »
# Sortie : la liste des tests dont le verdict change. Codes : 0 aucun test perdu ; 1 au moins un ; 2 non abouti. Sans Mailpit : les tests qui l'exigent
# échouent des deux côtés, donc ne comptent pas. Sur le bastion il part lui-même par lourd.
set -uo pipefail
[ $# -ge 2 ] || { sed -n '2,7p' "$0"; exit 2; }
if [ -z "${TESTS_PG_DANS_LE_LOT:-}" ] && command -v lourd >/dev/null 2>&1; then
  exec lourd --go bash -c "TESTS_PG_DANS_LE_LOT=1 bash scripts/ci/tests-integration.sh $(printf '%q ' "$@")"
fi
export REF=$1 VAR=$2 MOTIF=${3:-.}
W=$(mktemp -d); export W
cat >"$W/joue.sh" <<'FIN'
#!/usr/bin/env bash
# appelé par `go test -exec` : $1 est le binaire de test, lancé une fois par test et par variante
b=$1
"$b" -test.list "$MOTIF" | grep '^Test' >"$W/liste"
for v in ref var; do
  [ $v = ref ] && e=$REF || e=$VAR
  while read -r t; do
    timeout 240 env $e "$b" -test.run "^$t\$" -test.timeout 220s >"$W/$v.$t.log" 2>&1; c=$?
    if grep -q '^--- SKIP' "$W/$v.$t.log"; then r=ignoré; elif [ $c = 0 ]; then r=passe; else r=échoue; fi
    echo "$t $r"
  done <"$W/liste" >"$W/$v"
done
FIN
chmod +x "$W/joue.sh"
export INTEGRATION_TESTS=true ENVIRONMENT=test TEST_DB_HOST=127.0.0.1 TEST_DB_PORT=54329 TEST_DB_USER=postgres TEST_DB_PASSWORD=x
export DB_HOST=127.0.0.1 DB_PORT=54329 DB_USER=postgres DB_PASSWORD=x DB_NAME=notifuse_test_integration DB_PREFIX=notifuse_test DB_SSLMODE=disable
SECRET_KEY=$(od -An -N24 -tx1 /dev/urandom | tr -d ' \n') # jetable, tirée à chaque lancement
export SECRET_KEY ROOT_EMAIL=admin@example.com TESTS_PG_DANS_LE_LOT=1 TESTS_PG_ROLE=notifuse_test
bash scripts/ci/tests-pg.sh -tags integration -timeout 0 -exec "$W/joue.sh" ./tests/integration >"$W/go.log" 2>&1
n=$(wc -l <"$W/liste" 2>/dev/null || echo 0)
if [ "$n" -lt 1 ] || [ "$(wc -l <"$W/var")" != "$n" ] || ! grep -q ' passe$' "$W/ref"; then
  tail -20 "$W/go.log"; echo "tests-integration : NON ABOUTI ($n tests listés)"; exit 2
fi
for v in ref var; do echo "$v : $(cut -d' ' -f2 "$W/$v" | sort | uniq -c | tr '\n' ' ')"; done
perdus=$(join <(sort "$W/ref") <(sort "$W/var") | awk '$2=="passe" && $3!="passe"{print $1}')
join <(sort "$W/ref") <(sort "$W/var") | awk '$2!=$3{print "CHANGE " $1 " : " $2 " -> " $3}'
for t in $perdus; do echo "### $t"; grep -E 'Error:|pq:|panic|tenantdb|expected|actual' "$W/var.$t.log" | sort | uniq -c | sort -rn | head -8 | cut -c1-260; done
[ -z "$perdus" ] && echo "tests-integration : aucun test perdu sur $n"; [ -z "$perdus" ]

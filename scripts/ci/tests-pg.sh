#!/usr/bin/env bash
# tests-pg.sh : joue des paquets Go AVEC un vrai PostgreSQL jetable, avant la CI (28/12/2026).
# Sans base, les tests `testpg` sont ignorés sur un poste : deux tests faux n'ont rougi qu'en CI, au prix d'un tour entier.
# Usage, depuis la racine : scripts/ci/tests-pg.sh ./internal/veridian/mailbox [-run Nom] …   (arguments de `go test`)
# Sur le bastion il se lance lui-même par `lourd --go`. Les paquets Debian sont dépliés dans /tmp, sans droit administrateur.
# Codes : celui de `go test` ; 2 si la base n'a pas démarré (rien n'est jugé).
set -uo pipefail
[ $# -gt 0 ] || { sed -n '2,7p' "$0"; exit 2; }
if [ -z "${TESTS_PG_DANS_LE_LOT:-}" ] && command -v lourd >/dev/null 2>&1; then
  exec lourd --go bash -c "TESTS_PG_DANS_LE_LOT=1 bash scripts/ci/tests-pg.sh $(printf '%q ' "$@")"
fi
D=/tmp/pg-essai; mkdir -p "$D/etat/lists/partial" "$D/cache/archives/partial" "$D/deb"
APT=(-o "Dir::State=$D/etat" -o "Dir::Cache=$D/cache" -o "Dir::State::status=/var/lib/dpkg/status" -o "Debug::NoLocking=1")
B=$(ls -d /usr/lib/postgresql/*/bin 2>/dev/null | tail -1)
if [ -z "$B" ]; then
  apt-get "${APT[@]}" -qq update >"$D/apt.log" 2>&1 || { tail -3 "$D/apt.log"; echo "tests-pg : NON ABOUTI, dépôt Debian injoignable"; exit 2; }
  V=$(apt-cache "${APT[@]}" depends postgresql | sed -n 's/.*Depends: \(postgresql-[0-9]*\)$/\1/p' | head -1)
  (cd "$D/deb" && apt-get "${APT[@]}" -qq download "$V" "postgresql-client-${V#postgresql-}" libpq5 libnss-wrapper $(apt-cache "${APT[@]}" depends "$V" | sed -n 's/.*Depends: \(lib[^ ]*\)$/\1/p') >>"$D/apt.log" 2>&1
   for f in *.deb; do dpkg -x "$f" "$D/racine"; done)
  # Dépendances de second rang qui manqueraient encore (LDAP, Kerberos, ICU…).
  B=$(ls -d "$D"/racine/usr/lib/postgresql/*/bin | tail -1)
  export LD_LIBRARY_PATH="$(find "$D/racine/usr/lib" -maxdepth 1 -name '*-linux-gnu' | head -1)"
  for _ in 1 2 3 4; do
    M=$(ldd "$B/postgres" "$B/initdb" | sed -n 's/^\s*\(\S*\) => not found$/\1/p' | sort -u); [ -n "$M" ] || break
    for so in $M; do
      p=$(echo "$so" | sed -E 's/\.so\.?/-/; s/-$//; s/_/-/g' | sed -E 's/([a-z])-([0-9])/\1\2/')
      (cd "$D/deb" && apt-get "${APT[@]}" -qq download "$p" >>"$D/apt.log" 2>&1 || apt-get "${APT[@]}" -qq download "${p}t64" >>"$D/apt.log" 2>&1) && dpkg -x "$(ls -t "$D"/deb/*.deb | head -1)" "$D/racine"
    done
  done
fi
# Le lot tourne sous un numéro d'utilisateur sans nom, qu'initdb refuse : nss_wrapper lui en donne un.
if ! id -un >/dev/null 2>&1; then
  echo "essai:x:$(id -u):$(id -g):essai:$D:/bin/sh" >"$D/passwd"; echo "essai:x:$(id -g):" >"$D/group"
  NSS="LD_PRELOAD=$(find "$D/racine" -name 'libnss_wrapper.so*' | head -1) NSS_WRAPPER_PASSWD=$D/passwd NSS_WRAPPER_GROUP=$D/group"
fi
P=${TESTS_PG_PORT:-54329}
# Mot de passe exigé, comme le PostgreSQL de la CI : en « trust », une suite aux rôles sans mot de passe passait ici et cassait là-bas (01/01/2027).
echo x >"$D/mdp"; export PGPASSWORD=x
rm -rf "$D/base"; env ${NSS:-A=} "$B/initdb" -D "$D/base" -A scram-sha-256 --pwfile="$D/mdp" -U postgres -E UTF8 --locale=C.UTF-8 >"$D/initdb.log" 2>&1 \
  && env ${NSS:-A=} "$B/pg_ctl" -D "$D/base" -w -t 30 -l "$D/pg.log" -o "-p $P -k /tmp -c listen_addresses=127.0.0.1 -c fsync=off -c max_connections=300" start >/dev/null 2>&1 \
  || { echo "binaires : $B"; tail -5 "$D/apt.log"; ldd "$B/postgres" 2>&1 | grep "not found"; for l in initdb pg; do echo "== $l"; tail -n 5 "$D/$l.log" 2>/dev/null; done; echo "tests-pg : NON ABOUTI, PostgreSQL n'a pas démarré"; exit 2; }
trap '"$B/pg_ctl" -D "$D/base" -m immediate stop >/dev/null 2>&1' EXIT
export VERIDIAN_TEST_POSTGRES_DSN="postgres://postgres:x@127.0.0.1:$P/postgres?sslmode=disable" VERIDIAN_TEST_REQUIRE_PG=1
# TESTS_PG_ROLE : un superutilisateur de plus (la suite amont tests/integration exige « notifuse_test », écrit en dur).
[ -z "${TESTS_PG_ROLE:-}" ] || "$B/psql" -h 127.0.0.1 -p "$P" -U postgres -qc "CREATE ROLE $TESTS_PG_ROLE LOGIN SUPERUSER PASSWORD 'test_password'" || { echo "tests-pg : NON ABOUTI, rôle $TESTS_PG_ROLE non créé"; exit 2; }
# Même délai que la CI (30 min par paquet) : à 10 min, le défaut de Go, une suite longue sur une machine chargée rougit sans qu'aucun essai n'échoue.
go test -count=1 -timeout 30m "$@"

#!/usr/bin/env bash
# prepush-console-tests.sh : les tests vitest de la console LIÉS aux fichiers que le push modifie, avant qu'il parte (pre-push).
# Avant le 27/11/2026, aucun vitest au pre-push : un test console cassé n'était vu qu'en CI, 20 à 30 min plus tard
# (job « Console : tests unitaires »). Ici : `vitest run` sur les tests liés aux fichiers console/src modifiés entre l'amont et HEAD
# (le test lui-même s'il est modifié, et tout test qui importe un fichier modifié). La CI rejoue la suite entière.
# Lancé par scripts/ci/lourd-ou-local.sh : lourd sur le bastion (npm ci sur le nœud), sur place ailleurs, jamais sauté.
# Codes : 0 vert (ou rien à tester), 1 rouge.
set -uo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT" || exit 1
BASE="$(git rev-parse '@{upstream}' 2>/dev/null || git rev-parse origin/veridian 2>/dev/null)"
[ -n "$BASE" ] || { echo "prepush-console-tests : amont introuvable, rien de comparé" >&2; exit 1; }
# Seulement les fichiers encore présents (une suppression n'a pas de test lié à jouer).
FICHIERS="$(git diff --name-only --diff-filter=d "$BASE"...HEAD -- 'console/src/*.ts' 'console/src/*.tsx' | sed 's#^console/##')"
[ -n "$FICHIERS" ] || { echo "prepush-console-tests : aucun fichier console/src dans le push"; exit 0; }
# Tests à jouer : ceux du push, plus tout test qui importe un fichier modifié (import dont le chemin finit par son nom).
# Pas `vitest related` : il parcourt le graphe de TOUS les tests sans le plugin Lingui et bute sur les .po (mesuré le 27/11).
TESTS="$(cd console && {
  for f in $FICHIERS; do
    case "$f" in *.test.ts|*.test.tsx|*.spec.ts|*.spec.tsx) echo "$f"; continue ;; esac
    nom="$(basename "$f")"; nom="${nom%.*}"
    grep -rlE --include='*.test.ts' --include='*.test.tsx' --include='*.spec.ts' --include='*.spec.tsx' \
      "from ['\"][^'\"]*/${nom}['\"]" src 2>/dev/null
  done; } | sort -u | tr '\n' ' ')"
# Le typecheck de la CI (28/12/2026) : une erreur de type sur un fichier du push a coûté un tour de CI entier. Les tests n'en voient
# aucune (vitest efface les types), et `tsc --noEmit` sans tsconfig.app.json ne vérifie rien.
TYPES='python3 scripts/ci/console-typecheck-cliquet.py > /tmp/types.log 2>&1; rc=$?; tail -12 /tmp/types.log; [ $rc = 0 ] || { echo "prepush-console-tests : typecheck en échec (code $rc)"; exit 1; }'
if [ -z "${TESTS// /}" ]; then
  echo "prepush-console-tests : aucun test lié à $(echo $FICHIERS), typecheck seul"
  "$ROOT/scripts/ci/lourd-ou-local.sh" "(cd console && npm ci --no-audit --no-fund >/dev/null 2>&1) || exit 1
$TYPES" || { echo "prepush-console-tests : ROUGE" >&2; exit 1; }
  exit 0
fi
echo "prepush-console-tests : typecheck, puis vitest run $TESTS"
# Un premier passage rouge rejoue UNE fois les seuls fichiers rouges, un par un (27/12/2026) : sur un nœud saturé (76 de charge pour
# 16 cœurs), des tests de 0,7 s dépassaient leurs 5 s, jamais les mêmes d'un essai à l'autre. Un test vraiment cassé rougit aussi
# seul. Le délai des tests ne bouge pas, et la CI rejoue la suite entière sans second passage.
"$ROOT/scripts/ci/lourd-ou-local.sh" "(cd console && npm ci --no-audit --no-fund >/dev/null 2>&1) || exit 1
$TYPES
cd console || exit 1
npx vitest run $TESTS --reporter=default --reporter=json --outputFile.json=/tmp/vitest.json > /tmp/vitest.log 2>&1; rc=\$?; tail -25 /tmp/vitest.log
[ \$rc = 0 ] && exit 0
ROUGES=\$(node -e 'const r=require(\"/tmp/vitest.json\");console.log(r.testResults.filter(f=>f.status!==\"passed\").map(f=>f.name).join(\" \"))') || exit 1
[ -n \"\$ROUGES\" ] || exit \$rc
echo \"prepush-console-tests : second passage, un fichier à la fois : \$ROUGES\"
npx vitest run \$ROUGES --maxWorkers=1 --no-file-parallelism > /tmp/vitest2.log 2>&1; rc=\$?; tail -25 /tmp/vitest2.log; exit \$rc"
rc=$?
[ "$rc" = 0 ] || { echo "prepush-console-tests : ROUGE (code $rc)" >&2; exit 1; }
echo "prepush-console-tests : vert"

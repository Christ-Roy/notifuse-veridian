#!/bin/sh
# Fabrique l'archive « Code source » de la version servie (AGPL-3.0, article 13 ; fiche 140).
#   scripts/source/archive.sh <racine du dépôt> <archive.tar.gz>
# Liste FERMÉE : ce que le Dockerfile copie pour construire l'application, la licence, l'origine, et de quoi la construire. Un dossier neuf n'y entre
# pas tout seul. Ni essais, ni documentation interne, ni déploiement. Joué dans l'image, sur les fichiers mêmes qui la construisent.
set -eu
racine=$(cd "$1" && pwd); sortie=$2
d=$(mktemp -d); trap 'rm -rf "$d"' EXIT
n=notifuse-veridian; mkdir "$d/$n"
cd "$racine"
for x in Dockerfile .dockerignore LICENCE.md NOTICE.md go.mod go.sum cmd config internal pkg console notification_center scripts/source; do
  [ -e "$x" ] || { echo "archive : $x manque" >&2; exit 1; }
  printf '%s\n' "$x"
done > "$d/liste"
tar -cf - --exclude='*_test.go' --exclude='*.test.ts' --exclude='*.test.tsx' --exclude='__tests__' --exclude='testdata' --exclude='node_modules' \
  --exclude='dist' --exclude='e2e' --exclude='e2e-prod-smoke' --exclude='.claude' --exclude='coverage' --exclude='test-results' --exclude='*.tsbuildinfo' \
  --exclude='.env*' -T "$d/liste" | tar -xf - -C "$d/$n"
cp scripts/source/LISEZMOI.md "$d/$n/README.md"
mkdir -p "$(dirname "$sortie")"
tar -czf "$sortie" -C "$d" "$n"

#!/bin/sh
# Prouve que l'archive « Code source » est complète : l'application se reconstruit depuis elle seule (fiche 140).
#   lourd --sans-deps sh scripts/source/eprouver.sh console     les deux interfaces
#   lourd --go sh scripts/source/eprouver.sh serveur            les deux programmes Go
# Sortie : 0 complète, 1 il manque quelque chose. Jamais sur le bastion.
set -eu
d=$(mktemp -d); trap 'rm -rf "$d"' EXIT
sh scripts/source/archive.sh . "$d/a.tar.gz"
tar -xzf "$d/a.tar.gz" -C "$d"
cd "$d/notifuse-veridian"
case "${1:-}" in
  console)
    for x in console notification_center; do
      (cd "$x" && npm ci --no-audit --no-fund > "$d/$x.log" 2>&1 && npm run build >> "$d/$x.log" 2>&1) || { tail -15 "$d/$x.log"; echo "$x : ne se construit pas"; exit 1; }
      test -s "$x/dist/index.html" || { echo "$x : rien de construit"; exit 1; }
      echo "$x : construit depuis l'archive"
    done ;;
  serveur)
    for x in api espace; do
      CGO_ENABLED=0 go build -o "$d/$x" "./cmd/$x" || { echo "$x : ne se construit pas"; exit 1; }
      test -s "$d/$x"; echo "$x : construit depuis l'archive"
    done ;;
  *) echo "usage : eprouver.sh console|serveur"; exit 1 ;;
esac

#!/usr/bin/env bash
# lourd-ou-local.sh [--go] '<commande shell>' : une étape lourde d'un crochet git, hors du bastion quand on y est.
#
# Règle commune des dépôts (parente, 26/11/2026) : sur le bastion, l'étape part par `lourd-si-bastion` (rise ou node02, nice 19).
# Si lourd n'a RIEN fait tourner (« NON ABOUTI », code 2), l'étape ne passe PAS : le push est refusé (code 2), jamais
# rejoué sur le bastion. Les tests restent obligatoires avant tout push ; un nœud injoignable ne les saute jamais.
# Hors bastion (CI, autre nœud), lourd-si-bastion exécute sur place. Sans lourd-si-bastion sur la machine : local, nice 19.
# Lancer depuis la racine du dépôt (lourd copie l'arbre de travail, sans .git ni node_modules).
# Code de sortie : celui de l'étape (0 vert, autre = rouge).
set -uo pipefail
OPT=()
[ "${1:-}" = "--go" ] && { OPT=(--go); shift; }
[ $# -eq 1 ] || { echo "usage : lourd-ou-local.sh [--go] '<commande shell>'" >&2; exit 2; }
CMD="$1"
LSB="$(command -v lourd-si-bastion 2>/dev/null || echo "$HOME/bin/lourd-si-bastion")"
local_nice() {
  echo "[lourd-ou-local] étape relancée ICI en nice -n 19 : $1" >&2
  if [ "${#OPT[@]}" -gt 0 ]; then
    # --go : le Go de la machine. Sur le bastion il vit dans ~/sdk/go/bin, hors du PATH d'un crochet (mesuré le 26/11 :
    # « go: command not found », le push refusé pour une mauvaise raison). Sans Go : refus explicite, jamais un faux rouge.
    PATH="$HOME/sdk/go/bin:/usr/local/go/bin:$HOME/go/bin:$PATH"; export PATH
    if ! go version >/dev/null 2>&1; then
      echo "[lourd-ou-local] REFUS : lourd injoignable ET aucun Go sur cette machine ; les tests Go n'ont pas tourné, push refusé" >&2
      return 1
    fi
  fi
  nice -n 19 bash -c "$CMD"
}
if [ ! -x "$LSB" ]; then
  local_nice "lourd-si-bastion absent de cette machine"
  exit $?
fi
ERR="$(mktemp)"; trap 'rm -f "$ERR"' EXIT
"$LSB" "${OPT[@]}" bash -c "$CMD" 2> >(tee "$ERR" >&2)
rc=$?
wait 2>/dev/null
# 11/12/2026 : plus de repli sur place quand lourd n'a rien fait tourner. Sur le bastion, ce repli faisait calculer la
# machine du control-plane Nomad dès que rise et node02 étaient pleins (charge 90 pour 6 cœurs). lourd soumet désormais
# même sans place (nomad-veridian 609379da) ; s'il répond quand même NON ABOUTI, le push est refusé, jamais calculé ici.
if [ "$rc" = 2 ] && grep -q "NON ABOUTI" "$ERR"; then
  echo "[lourd-ou-local] NON ABOUTI : lourd n'a rien fait tourner ; étape non jouée, push refusé. Relancer le push plus tard." >&2
  exit 2
fi
exit "$rc"

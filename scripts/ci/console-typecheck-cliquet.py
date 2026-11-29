#!/usr/bin/env python3
"""Cliquet du typecheck de la console (29/11/2026).

POURQUOI : `console/tsconfig.json` n'a que des références (`"files": []`) ; le `tsc` du build ne vérifiait donc AUCUN
fichier depuis toujours. « props is not defined » a fait planter « Voir les statistiques du flux » sur toutes les
automations en prod, et `friendlyError` la carte d'une campagne en erreur, sans qu'aucun contrôle ne bronche. Le vrai
typecheck (`tsc -p tsconfig.app.json`) relevait alors 345 erreurs.

RÈGLES :
  - un nom introuvable (TS2304, TS2552) est un plantage garanti à l'exécution : refus, toujours ;
  - une erreur absente de la liste connue (scripts/ci/console-tsc-connues.txt) : refus ;
  - les erreurs connues sont tolérées ; la liste ne fait que maigrir (--maigrir la réécrit quand on en corrige).
Clé d'une erreur : fichier, code et message, sans numéro de ligne (une ligne ajoutée au-dessus ne la rend pas neuve).

AUTOTEST : avant de croire le verdict, une sonde plante un nom introuvable dans un fichier temporaire ; si tsc ne
l'attrape pas, le contrôle ne vérifie rien : code 2.

Usage : console-typecheck-cliquet.py [--maigrir | --initialiser (seulement si la liste n'existe pas)]     (depuis la racine du dépôt, dépendances console installées)
Codes : 0 sain, 1 refus, 2 non abouti.
"""
import collections
import os
import re
import subprocess
import sys

RACINE = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
CONSOLE = os.path.join(RACINE, "console")
CONNUES = os.path.join(RACINE, "scripts", "ci", "console-tsc-connues.txt")
SONDE = os.path.join(CONSOLE, "src", "__cliquet_sonde__.ts")
TOUJOURS = {"TS2304", "TS2552"}
LIGNE = re.compile(r"^(?P<f>[^(]+)\(\d+,\d+\): error (?P<c>TS\d+): (?P<m>.*)$")


def tsc():
    p = subprocess.run(["npx", "tsc", "-p", "tsconfig.app.json", "--noEmit", "--pretty", "false"],
                       cwd=CONSOLE, capture_output=True, text=True, timeout=900)
    erreurs = []
    for l in (p.stdout + p.stderr).splitlines():
        m = LIGNE.match(l.strip())
        if m:
            erreurs.append((m["f"].strip(), m["c"], m["m"].strip()))
    return p.returncode, erreurs


def cle(e):
    return "\t".join(e)


def main():
    maigrir = "--maigrir" in sys.argv or ("--initialiser" in sys.argv and not os.path.exists(CONNUES))
    with open(SONDE, "w") as f:
        f.write("export const sonde = nomQuiNExistePas\n")
    try:
        rc, erreurs = tsc()
    finally:
        os.remove(SONDE)
    sonde = [e for e in erreurs if e[0].endswith("__cliquet_sonde__.ts")]
    if not any(e[1] == "TS2304" for e in sonde):
        print(f"NON_ABOUTI : la sonde (nom introuvable) n'a pas été vue par tsc (rc={rc}) : le typecheck ne vérifie rien")
        return 2
    erreurs = [e for e in erreurs if not e[0].endswith("__cliquet_sonde__.ts")]

    connues = collections.Counter()
    if os.path.exists(CONNUES):
        for l in open(CONNUES):
            l = l.rstrip("\n")
            if l and not l.startswith("#"):
                connues[l] += 1
    actuelles = collections.Counter(cle(e) for e in erreurs)

    if maigrir:
        neuves = actuelles - connues
        if neuves and os.path.exists(CONNUES):
            print(f"REFUS : --maigrir ne sert qu'à retirer ; {sum(neuves.values())} erreur(s) neuve(s), corrige-les d'abord")
            return 1
        with open(CONNUES, "w") as f:
            f.write("# Erreurs de types connues de la console (scripts/ci/console-typecheck-cliquet.py). Ne fait que maigrir.\n")
            for k in sorted(actuelles.elements()):
                f.write(k + "\n")
        print(f"OK : liste réécrite, {sum(actuelles.values())} erreur(s) connue(s) (avant : {sum(connues.values())})")
        return 0

    fatales = [e for e in erreurs if e[1] in TOUJOURS]
    neuves = actuelles - connues
    resorbees = connues - actuelles
    for e in fatales:
        print(f"  ✗ nom introuvable (plantage à l'exécution) : {e[0]} : {e[2]}")
    for k, n in neuves.items():
        if k.split("\t")[1] not in TOUJOURS:
            print(f"  ✗ erreur neuve ({n}) : {k.replace(chr(9), ' · ')}")
    if fatales or neuves:
        print(f"REFUS : {len(fatales)} nom(s) introuvable(s), {sum(neuves.values())} erreur(s) neuve(s). "
              "Corrige ; une erreur héritée ne s'ajoute jamais à la liste connue.")
        return 1
    if resorbees:
        print(f"  · {sum(resorbees.values())} erreur(s) connue(s) résorbée(s) : lance --maigrir pour verrouiller le gain")
    print(f"OK : typecheck console, {sum(actuelles.values())} erreur(s) connue(s), aucune neuve, sonde vue")
    return 0


if __name__ == "__main__":
    sys.exit(main())

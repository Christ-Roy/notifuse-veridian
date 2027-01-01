#!/usr/bin/env python3
"""Qui naît dans la base partagée, en PRÉPRODUCTION (fiche 119, VERIDIAN_SHARED_NEW en liste) : un espace visé y naît, un espace ordinaire a sa
propre base pendant que la liste est ouverte, et chacun disparaît sans reste.

Le cas qui compte est l'ordinaire : un vrai client inscrit pendant un essai ne doit pas naître dans la base partagée, et sa suppression doit
retirer sa base. Aucun mail. Usage : python3 scripts/e2e/naissance-choisie.py    Sortie : 0 tient, 1 une case est fausse, 2 non abouti."""
import json
import subprocess
import sys
import time
import uuid

import base_espace  # même dossier

STAMP = str(int(time.time()))[-7:]
VISE, ORDINAIRES = f"tst{STAMP}a", [f"ordinaire{STAMP}", f"xtst{STAMP}"]  # « xtst » contient le préfixe visé, sans commencer par lui
TOUS = [VISE, *ORDINAIRES]
faux = []


class NonAbouti(Exception):
    pass


def case(ok, quoi, detail=""):
    print(f"{'OK ' if ok else 'KO '} {quoi}{' : ' + str(detail) if detail != '' else ''}", flush=True)
    if not ok:
        faux.append(quoi)


def cli(*args):
    p = subprocess.run(["notifuse-admin", "--env", "staging", *args], capture_output=True, text=True, timeout=300)
    if p.returncode:
        raise NonAbouti(f"{' '.join(args[:2])} : {(p.stdout + p.stderr)[-250:]}")
    return p.stdout


def lire(base, q):
    p = base_espace._lancer(base, "SET default_transaction_read_only = on;\n" + q, 60)
    if p.returncode:
        raise NonAbouti("lecture : " + p.stderr.strip()[-200:])
    return p.stdout.strip()


def ou(ws):
    """(placé dans la base partagée, a sa propre base)"""
    return (lire("notifuse_system", f"SELECT count(*) FROM veridian_espace_partage WHERE workspace_id = '{ws}'") == "1",
            lire("postgres", f"SELECT count(*) FROM pg_database WHERE datname = 'notifuse_ws_{ws}'") == "1")


def main():
    base_espace.autotest()
    try:
        for ws in TOUS:
            owner = f"{ws}@e2e.veridian.site"
            if not json.loads(cli("provision", ws, "--email", owner, "--owner-hub-user-id", str(uuid.uuid5(uuid.NAMESPACE_URL, owner)))):
                raise NonAbouti(f"provision de {ws} : réponse vide")
        case(ou(VISE) == (True, False), "l'espace visé naît dans la base partagée", ou(VISE))
        for ws in ORDINAIRES:
            case(ou(ws) == (False, True), f"un espace ordinaire ({ws.rstrip('0123456789')}) a sa propre base", ou(ws))
    finally:
        subprocess.run(["notifuse-admin", "--env", "staging", "wipe", "--ids", ",".join(TOUS)], capture_output=True, text=True, timeout=300)
    fin = time.monotonic() + 600  # marque, délai de grâce, deux passes du chef
    while time.monotonic() < fin and any(any(ou(ws)) for ws in TOUS):
        time.sleep(15)
    for ws in TOUS:
        case(not any(ou(ws)), f"{ws.rstrip('0123456789a')} disparaît sans reste", ou(ws))
    return 1 if faux else 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (NonAbouti, ValueError, RuntimeError, OSError, subprocess.TimeoutExpired) as e:
        print(f"NON ABOUTI : {e}", file=sys.stderr)
        sys.exit(2)

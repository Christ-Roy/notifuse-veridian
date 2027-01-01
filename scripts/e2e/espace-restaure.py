#!/usr/bin/env python3
"""Un espace supprimé puis restauré reçoit les migrations sautées avant de redevenir actif, en préproduction (29/12/2026, fiche 81).

Un compte de test, son espace jetable : supprimé par la route du Hub, sa base vieillie (les deux dernières tables et leur numéro retirés, comme
une base restée en arrière), puis restauré par la route du Hub, sans redémarrage.
    python3 scripts/e2e/espace-restaure.py
Sortie : 0 prouvé, 1 défaut, 2 non abouti. Compte et espace supprimés à la fin, échec compris."""
import json
import os
import re
import subprocess
import sys

ICI = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, ICI)
import jeton_admin_hub  # noqa: E402
from hub_session import CompteTest  # noqa: E402

import base_espace  # même dossier

TABLES = {105: "veridian_box_repair", 106: "veridian_box_refusal"}
NUMEROS = ",".join(map(str, TABLES))
faux = []


def dire(ok, quoi, detail=""):
    print(("ok   " if ok else "FAUX ") + quoi + (f" : {detail}" if detail != "" else ""), flush=True)
    if not ok:
        faux.append(quoi)


def sql(base, q):
    p = subprocess.run([os.path.expanduser("~/.local/opt/k8s/kubectl"), "--kubeconfig", os.path.expanduser("~/.kube/veridian.yaml"), "-n", "notifuse-staging",
                        "exec", "-i", "deploy/notifuse-staging-db", "--", "psql", "-U", "postgres", "-d", base, "-v", "ON_ERROR_STOP=1", "-Atq"],
                       input=q, capture_output=True, text=True, timeout=60)
    if p.returncode:
        raise RuntimeError(f"base {base} : {p.stderr.strip()[-200:]}")
    return p.stdout.strip()


def cli(commande, ws):
    p = subprocess.run(["notifuse-admin", "--env", "staging", commande, "--id", ws, "--data", json.dumps({"reason": "épreuve espace-restaure"})],
                       capture_output=True, text=True, timeout=180)
    return p.returncode, (p.stdout + p.stderr).strip()[-300:]


def etat(ws):
    base = f"notifuse_ws_{ws}"
    tables = {n: sql(base, f"SELECT to_regclass('{t}') IS NOT NULL") == "t" for n, t in TABLES.items()}
    suivis = sql(base, f"SELECT coalesce(string_agg(number::text, ',' ORDER BY number), '') FROM veridian_migrations WHERE number IN ({NUMEROS})")
    return tables, suivis


def statut(ws):
    return sql("notifuse_system", f"SELECT status FROM veridian_plan WHERE workspace_id = '{ws}'")


def jouer(ws):
    if not re.fullmatch(r"tst[0-9a-f]{6,}", ws):
        raise RuntimeError(f"{ws} n'est pas un espace jetable")
    if base_espace.est_partage(ws):  # ce test retire des TABLES : dans la base partagée, celles de tout le monde
        raise RuntimeError(f"{ws} vit dans la base partagée : sans objet, prendre un espace qui a sa propre base")
    pleine = ({n: True for n in TABLES}, NUMEROS)
    dire(etat(ws) == pleine, "un espace neuf a toutes ses tables")
    code, lu = cli("tenants:soft-delete", ws)
    if code or statut(ws) != "deleted":
        raise RuntimeError(f"suppression : {lu}")
    sql(f"notifuse_ws_{ws}", "".join(f"DROP TABLE {t};" for t in TABLES.values()) + f"DELETE FROM veridian_migrations WHERE number IN ({NUMEROS})")
    dire(etat(ws) == ({n: False for n in TABLES}, ""), "sa base est restée en arrière")
    code, lu = cli("tenants:restore", ws)
    dire(code == 0, "restauré par la route du Hub", "" if code == 0 else lu)
    dire(statut(ws) == "active", "il est actif", statut(ws))
    vu = etat(ws)
    dire(vu == pleine, "les migrations sautées sont passées, sans redémarrage", vu)


def main():
    for nom in ("CLIENT_ID", "CLIENT_SECRET"):
        v = os.environ.get(f"NOTIFUSE_E2E_{nom}") or jeton_admin_hub._lire(f"NOTIFUSE_E2E_STAGING_{nom}", jeton_admin_hub.CREDS)
        if v:
            os.environ[f"NOTIFUSE_E2E_{nom}"] = v
    compte = None
    try:
        compte = CompteTest.creer("restaure")
        compte.ouvrir_mail()
        jouer(compte.espace)
        print("VERDICT FAUX" if faux else "VERDICT VRAI")
        return 1 if faux else 0
    except (RuntimeError, OSError, subprocess.TimeoutExpired) as e:
        print(f"NON ABOUTI : {e}")
        return 2
    finally:
        if compte:
            compte.retirer_mail()
            compte.supprimer()


if __name__ == "__main__":
    sys.exit(main())

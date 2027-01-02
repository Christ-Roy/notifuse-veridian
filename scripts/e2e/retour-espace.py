#!/usr/bin/env python3
"""Ramener un espace de la base partagée vers une base à lui, pour de vrai, en PRÉPRODUCTION (fiche 128), par la même commande qu'en production.

Deux espaces naissent dans la base partagée, avec des contacts, une liste et un modèle. L'un est ramené. Ce qui est jugé : ce que l'API montre avant
et après (par clé, pas en nombre), qu'il s'écrit et se relit chez lui, que plus une ligne de lui ne reste dans la base partagée, que le voisin n'a pas
bougé, et que sa suppression retire sa base. Aucun mail. Sortie : 0 tient, 1 une case est fausse, 2 non abouti.
Usage : python3 scripts/e2e/retour-espace.py [--contacts 400]"""
import argparse
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid

import base_espace  # même dossier

ICI = os.path.dirname(os.path.abspath(__file__))
API = "https://notifuse.staging.veridian.site"
ap = argparse.ArgumentParser()
ap.add_argument("--contacts", type=int, default=400)
a = ap.parse_args()
STAMP = str(int(time.time()))[-7:]
PARTANT, VOISIN = f"tst{STAMP}p", f"tst{STAMP}v"
CLES, faux = {}, []


class NonAbouti(Exception):
    pass


def case(ok, quoi, detail=""):
    print(f"{'OK ' if ok else 'KO '} {quoi}{' : ' + str(detail)[:300] if detail != '' else ''}", flush=True)
    if not ok:
        faux.append(quoi)


def cli(*args):
    p = subprocess.run(["notifuse-admin", "--env", "staging", *args], capture_output=True, text=True, timeout=300)
    if p.returncode:
        raise NonAbouti(f"{' '.join(args[:2])} : {(p.stdout + p.stderr)[-250:]}")
    return p.stdout


def api(ws, methode, route, corps=None, **params):
    req = urllib.request.Request(API + route + ("?" + urllib.parse.urlencode(params) if params else ""), method=methode,
                                 data=json.dumps(corps).encode() if corps is not None else None,
                                 headers={"Authorization": "Bearer " + CLES[ws], "Content-Type": "application/json"})
    for essai in range(6):  # le cache de placement se rafraîchit en quelques secondes après la bascule
        try:
            with urllib.request.urlopen(req, timeout=60) as r:
                return json.loads(r.read().decode() or "{}")
        except urllib.error.HTTPError as e:
            if e.code in (429, 502, 503) and essai < 5:
                time.sleep(10)
                continue
            raise NonAbouti(f"{methode} {route} : HTTP {e.code} {e.read().decode(errors='replace')[:200]}")
        except (urllib.error.URLError, TimeoutError) as e:
            raise NonAbouti(f"{methode} {route} : {e}")


def admin(base, q):
    p = base_espace._lancer(base, "SET default_transaction_read_only = on;\n" + q, 120)
    if p.returncode:
        raise NonAbouti("lecture : " + p.stderr.strip()[-200:])
    return p.stdout.strip()


def espace(geste, ws):
    p = subprocess.run([sys.executable, os.path.join(ICI, "..", "base-partagee", "espace.py"), "staging", geste, ws], capture_output=True, text=True, timeout=3600)
    return p.returncode, (p.stdout + p.stderr).strip()[-500:]


def vue(ws):
    """Ce que l'API montre, par clé : contacts (adresse, prénom), listes, modèles."""
    contacts, curseur = {}, ""
    while True:
        r = api(ws, "GET", "/api/contacts.list", workspace_id=ws, limit=100, **({"cursor": curseur} if curseur else {}))
        contacts.update({c["email"]: c.get("first_name") for c in r.get("contacts") or []})
        curseur = r.get("next_cursor") or ""
        if not curseur:
            break
    return {"contacts": contacts, "listes": sorted(x["id"] for x in api(ws, "GET", "/api/lists.list", workspace_id=ws).get("lists") or []),
            "modèles": sorted(x["id"] for x in api(ws, "GET", "/api/templates.list", workspace_id=ws).get("templates") or [])}


def lignes_partagees(ws):
    q = f"""SELECT coalesce(sum(n), 0) FROM (SELECT (xpath('/row/n/text()', query_to_xml(format('SELECT count(*) AS n FROM public.%I WHERE workspace_id = %L', c.relname, '{ws}'),
        false, true, '')))[1]::text::bigint AS n FROM pg_class c JOIN pg_attribute t ON t.attrelid = c.oid AND t.attname = 'workspace_id' AND NOT t.attisdropped
        WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r','p') AND NOT c.relispartition) x"""
    return int(admin("notifuse_partagee", q))


def base(ws):
    return admin("postgres", f"SELECT count(*) FROM pg_database WHERE datname = 'notifuse_ws_{ws}'") == "1"


def jouer():
    for ws in (PARTANT, VOISIN):
        owner = f"{ws}@e2e.veridian.site"
        r = json.loads(cli("provision", ws, "--email", owner, "--owner-hub-user-id", str(uuid.uuid5(uuid.NAMESPACE_URL, owner))))
        CLES[ws] = r.get("api_key") or (r.get("data") or {}).get("api_key")
        if not CLES[ws] or not base_espace.est_partage(ws):
            raise NonAbouti(f"{ws} n'est pas né dans la base partagée")
        api(ws, "POST", "/api/lists.create", {"workspace_id": ws, "id": "essai", "name": "Essai"})
        for i in range(0, a.contacts, 100):
            api(ws, "POST", "/api/contacts.import", {"workspace_id": ws, "contacts": [
                {"email": f"p{j}@exemple.fr", "first_name": f"Prénom {j} de {ws[-1]}"} for j in range(i, min(i + 100, a.contacts))]})
    avant, voisin = vue(PARTANT), vue(VOISIN)
    absents = [j for j in range(a.contacts) if f"p{j}@exemple.fr" not in avant["contacts"]]
    if absents:  # un espace neuf porte déjà un contact à lui : on cherche les nôtres par clé, on ne compte pas
        raise NonAbouti(f"{len(absents)} contacts importés introuvables")
    lignes, lignes_voisin = lignes_partagees(PARTANT), lignes_partagees(VOISIN)

    code, dit = espace("droits", "-")
    if code:
        raise NonAbouti("droits : " + dit)
    t = time.monotonic()
    code, dit = espace("ramener", PARTANT)
    case(code == 0, f"ramené en {time.monotonic() - t:.0f} s", dit)
    if code:
        return
    time.sleep(15)
    case(base(PARTANT) and not base_espace.est_partage(PARTANT), "il a sa propre base, et plus de place dans la partagée")
    apres = vue(PARTANT)
    case(apres == avant, "l'API montre la même chose, par clé", f"{len(avant['contacts'])} contacts, listes {avant['listes']}, modèles {avant['modèles']}")
    api(PARTANT, "POST", "/api/contacts.upsert", {"workspace_id": PARTANT, "contact": {"email": "apres@exemple.fr", "first_name": "Après"}})
    lu = base_espace._lancer(f"notifuse_ws_{PARTANT}", "SELECT count(*) FROM contacts WHERE email = 'apres@exemple.fr'", 60).stdout.strip()
    case(lu == "1" and lignes_partagees(PARTANT) == lignes, "une écriture d'après va dans sa base, pas dans l'ancienne copie", f"lignes restées : {lignes}")
    code, dit = espace("nettoyer", PARTANT)
    case(code == 0 and lignes_partagees(PARTANT) == 0, "ses anciennes lignes sont retirées", dit)
    case(vue(PARTANT)["contacts"] == {**avant["contacts"], "apres@exemple.fr": "Après"}, "il lit toujours ses contacts, et le nouveau")
    case(vue(VOISIN) == voisin and lignes_partagees(VOISIN) == lignes_voisin, "le voisin n'a pas bougé", f"{lignes_voisin} lignes")
    role = admin("postgres", "SELECT rolcanlogin FROM pg_roles WHERE rolname = 'notifuse_deplace'")
    case(role == "f", "le rôle de déplacement est refermé")


def main():
    base_espace.autotest()
    try:
        jouer()
    finally:
        subprocess.run(["notifuse-admin", "--env", "staging", "wipe", "--ids", f"{PARTANT},{VOISIN}"], capture_output=True, text=True, timeout=300)
    fin = time.monotonic() + 600
    while time.monotonic() < fin and (base(PARTANT) or lignes_partagees(VOISIN)):
        time.sleep(15)
    case(not base(PARTANT) and not lignes_partagees(PARTANT) and not lignes_partagees(VOISIN), "les deux disparaissent sans reste")
    return 1 if faux else 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (NonAbouti, ValueError, RuntimeError, OSError, subprocess.TimeoutExpired) as e:
        print(f"NON ABOUTI : {e}", file=sys.stderr)
        sys.exit(2)

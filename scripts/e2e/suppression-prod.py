#!/usr/bin/env python3
"""Supprimer puis restaurer un espace d'essai en PRODUCTION, comme son propriétaire le ferait (fiche 135). Aucun mail.

Réservé aux espaces d'essai (e2e…, propriétaire @test.veridian.site), jamais le banc permanent du Hub. L'espace doit exister : rien n'est créé au Hub.
Trois contacts et une liste d'essai y sont ajoutés, puis retirés à la fin. Jugé : marqué et non effacé, hors de la liste, fermé en écriture, puis rendu à
l'identique, contacts et listes comparés par clé ; les autres espaces n'ont pas bougé.
    python3 scripts/e2e/suppression-prod.py --ws e2e… --email …@test.veridian.site --hub-user-id … --en-production
Sortie : 0 réversible, 1 une case est fausse, 2 non abouti. En cas d'arrêt, l'espace est toujours restauré."""
import argparse
import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

API, PERMANENT = "https://notifuse.app.veridian.site", "e2e8z2141g3qbj45jnge"
ap = argparse.ArgumentParser()
ap.add_argument("--ws", required=True)
ap.add_argument("--email", required=True)
ap.add_argument("--hub-user-id", required=True)
ap.add_argument("--en-production", action="store_true")
ap.add_argument("--pause", type=int, default=0, help="secondes au moins entre la suppression et la restauration, pour qu'une autre app lise l'état intermédiaire")
a = ap.parse_args()
WS, faux, supprime = a.ws, [], False


class NonAbouti(Exception):
    pass


def case(ok, quoi, detail=""):
    print(f"{time.strftime('%H:%M:%S')} {'OK ' if ok else 'KO '} {quoi}{' : ' + str(detail)[:260] if detail != '' else ''}", flush=True)
    if not ok:
        faux.append(quoi)


def admin(*args, lire=True):
    p = subprocess.run(["notifuse-admin", "--env", "prod", *args], capture_output=True, text=True, timeout=300)
    if p.returncode and lire:
        raise NonAbouti(f"{args[0]} : {(p.stdout + p.stderr)[-250:]}")
    return p


def session():
    if not a.en_production or not re.fullmatch(r"e2e[a-z0-9]{6,20}", WS) or WS == PERMANENT or not a.email.endswith("@test.veridian.site"):
        raise NonAbouti("refusé : espace d'essai et --en-production exigés")
    if a.hub_user_id not in (m := admin("workspace-admins:list", WS).stdout) or "owner" not in m:
        raise NonAbouti("espace absent, ou propriétaire différent")
    lien = json.loads(admin("provision", WS, "--email", a.email, "--owner-hub-user-id", a.hub_user_id).stdout).get("auto_login_url") or ""
    if not lien.startswith(API + "/"):
        raise NonAbouti("pas de lien de connexion du propriétaire")
    with urllib.request.urlopen(lien, timeout=30) as page:
        m = re.search(r"setItem\('auth_token', \"([^\"]+)", page.read().decode(errors="replace"))
    if not m:
        raise NonAbouti("la page de connexion ne rend pas de session")
    return m.group(1)


def api(jeton, methode, route, corps=None, **params):
    req = urllib.request.Request(API + route + ("?" + urllib.parse.urlencode(params) if params else ""), method=methode,
                                 data=json.dumps(corps).encode() if corps is not None else None,
                                 headers={"Authorization": "Bearer " + jeton, "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        return e.code, {"erreur": e.read().decode(errors="replace")[:200]}


def bon(r, quoi):
    if r[0] >= 300:
        raise NonAbouti(f"{quoi} : HTTP {r[0]} {r[1]}")
    return r[1]


def vue(j):
    c = bon(api(j, "GET", "/api/contacts.list", workspace_id=WS, limit=100), "contacts").get("contacts") or []
    li = bon(api(j, "GET", "/api/lists.list", workspace_id=WS), "listes").get("lists") or []
    return {"contacts": {x["email"]: x.get("first_name") for x in c}, "listes": sorted(x["id"] for x in li)}


def voisins():
    """{espace: (statut, supprimé le)} de tous les AUTRES espaces, lu dans la base système, sur la copie en lecture seule."""
    p = subprocess.run([os.path.expanduser("~/.local/opt/k8s/kubectl"), "--kubeconfig", os.path.expanduser("~/.kube/veridian.yaml"), "-n", "bases", "exec", "-i",
                        "pg-saas-1", "-c", "postgres", "--", "psql", "-X", "-At", "-F|", "-d", "notifuse_system", "-c",
                        f"SELECT w.id, p.status, p.deleted_at FROM workspaces w LEFT JOIN veridian_plan p ON p.workspace_id = w.id WHERE w.id <> '{WS}' ORDER BY 1"],
                       capture_output=True, text=True, timeout=90)
    if p.returncode or not p.stdout.strip():
        raise NonAbouti("base système illisible : " + p.stderr[-200:])
    return p.stdout.splitlines()


def main():
    global supprime
    t_debut = time.time()
    j, autres = session(), voisins()
    liste = f"suppression{int(t_debut) % 10**7}"  # une liste retirée garde son identifiant : un nom par passage
    essais = [f"essai{i}@test.veridian.site" for i in range(3)]
    bon(api(j, "POST", "/api/lists.create", {"workspace_id": WS, "id": liste, "name": "Essai de suppression"}), "liste")
    bon(api(j, "POST", "/api/contacts.import", {"workspace_id": WS, "subscribe_to_lists": [liste], "contacts": [{"email": e, "first_name": f"Essai {i}"} for i, e in enumerate(essais)]}), "import")
    avant = vue(j)
    if not set(essais) <= set(avant["contacts"]):
        raise NonAbouti("contacts d'essai introuvables")
    supprime = True
    r = api(j, "POST", "/api/workspaces.delete", {"id": WS})
    t0 = time.time()
    print(f"SUPPRIMÉ à {time.strftime('%H:%M:%S', time.gmtime(t0))} UTC", flush=True)
    case(r[0] == 200 and r[1].get("restorable") is True, "le propriétaire supprime l'espace, restaurable", r)
    r = bon(api(j, "GET", "/api/workspaces.list"), "espaces")
    case(WS not in [w["id"] for w in (r if isinstance(r, list) else r.get("workspaces") or [])], "il sort de sa liste")
    debut, refus = time.time(), 0
    while time.time() - debut < 90 and refus < 6:
        r = api(j, "POST", "/api/contacts.upsert", {"workspace_id": WS, "contact": {"email": essais[0], "first_name": "Essai 0"}})
        refus = refus + 1 if r[0] in (402, 403, 404, 410, 423) else 0
        time.sleep(1)
    case(refus >= 6, "il est fermé en écriture", f"HTTP {r[0]} après {time.time() - debut:.0f} s")
    time.sleep(max(0, t0 + a.pause - time.time()))
    admin("tenants:restore", "--id", WS, "--data", '{"reason":"essai de suppression réversible"}')
    print(f"RESTAURÉ à {time.strftime('%H:%M:%S', time.gmtime())} UTC", flush=True)
    supprime = False
    time.sleep(65)  # chaque copie garde l'état d'un espace 60 s au plus
    apres = vue(j)
    case(apres == avant, "restauré, il rend ses contacts et ses listes, par clé", f"{len(avant['contacts'])} avant, {len(apres['contacts'])} après")
    # Le Hub joue ses propres essais en production : un espace NÉ pendant l'épreuve se note, il n'a pas pu être abîmé. Un départ ou un changement compte.
    avant_, apres_ = ({x.split("|")[0]: x for x in v} for v in (autres, voisins()))
    nes = sorted(set(apres_) - set(avant_))
    ecarts = {w: (avant_[w], apres_.get(w, "disparu")) for w in avant_ if apres_.get(w) != avant_[w]}
    case(not ecarts, "aucun autre espace n'a bougé", ecarts or f"{len(avant_)} comparés" + (f", nés entre-temps : {nes}" if nes else ""))
    for e in essais:
        bon(api(j, "POST", "/api/contacts.delete", {"workspace_id": WS, "email": e}), "retrait d'un contact d'essai")
    bon(api(j, "POST", "/api/lists.delete", {"workspace_id": WS, "id": liste}), "retrait de la liste d'essai")
    fin = vue(j)
    case(liste not in fin["listes"] and not set(essais) & set(fin["contacts"]), "ménage : ni contact ni liste d'essai ne restent")
    print("VERDICT", "FAUX : " + " ; ".join(faux) if faux else "VRAI")
    return 1 if faux else 0


if __name__ == "__main__":
    code = 2
    try:
        code = main()
    except (NonAbouti, KeyError, ValueError, OSError, subprocess.TimeoutExpired) as e:
        print(f"NON ABOUTI : {type(e).__name__} {e}")
    finally:
        if supprime:
            p = admin("tenants:restore", "--id", WS, "--data", '{"reason":"essai interrompu"}', lire=False)
            print("espace restauré après l'arrêt" if p.returncode == 0 else "À RESTAURER À LA MAIN : " + (p.stdout + p.stderr)[-200:])
    sys.exit(code)

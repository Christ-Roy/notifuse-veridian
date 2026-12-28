#!/usr/bin/env python3
"""Épreuve réelle de la liste commune des adresses mortes, en préproduction (fiche 124).
Un espace apprend qu'une boîte n'existe pas ; un AUTRE espace l'importe : elle entre « bounced », rien ne lui est écrit, l'import le dit.
La route d'ODH ne répond que dans le cluster. Un piège par domaine ferme, sa levée rouvre. Aucun mail ne sort du puits local.
Sortie : 0 tient, 1 une case est fausse, 2 non abouti.   Usage : adresses-mortes.py [--keep]"""
import hashlib
import json
import os
import subprocess
import sys
import urllib.error
import urllib.request

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import autopause as ap  # noqa: E402

ROUTE = "/api/veridian/adresses-mortes"
MORTE, SAINE = f"ap-morte-{ap.STAMP}@example.com", f"ap-saine-{ap.STAMP}@example.com"
DOMAINE = f"piege-{ap.STAMP}.fr"
PIEGEE = f"ap@sous.{DOMAINE}"


def jeton(nom):
    with open(os.path.expanduser("~/credentials/odh-notifuse-adresses-mortes.env")) as f:
        for ligne in f:
            if ligne.startswith(f"NOTIFUSE_ADRESSES_MORTES_{nom}_STAGING="):
                return ligne.split("=", 1)[1].strip()
    raise ap.NonAbouti(f"jeton {nom} de préproduction absent")


# Joué dans un conteneur du cluster, par le Service. La demande et le jeton passent par l'entrée standard.
INTERNE = """
import json, sys, urllib.request, urllib.error
d = json.load(sys.stdin)
r = urllib.request.Request("http://notifuse-staging-notifuse.notifuse-staging.svc:8081" + d["chemin"], method=d["methode"],
                           headers={"Authorization": "Bearer " + d["jeton"]}, data=json.dumps(d["corps"]).encode() if d["corps"] else None)
try:
    with urllib.request.urlopen(r, timeout=90) as x:
        print(json.dumps([x.status, json.load(x)]))
except urllib.error.HTTPError as e:
    print(json.dumps([e.code, json.loads(e.read() or b"{}")]))
"""


def interne(methode, chemin, cle, corps=None):
    demande = json.dumps({"methode": methode, "chemin": chemin, "jeton": cle, "corps": corps})
    p = subprocess.run([ap.KUBECTL, "--kubeconfig", os.path.expanduser("~/.kube/veridian.yaml"), "-n", "notifuse-staging", "exec", "-i",
                        "deploy/notifuse-staging-notifuse", "-c", "notifuse-smtp-sink", "--", "python", "-c", INTERNE],
                       input=demande, capture_output=True, text=True, timeout=120)
    if p.returncode:
        raise ap.NonAbouti(f"appel interne : {p.stderr[-200:]}")
    return json.loads(p.stdout)


def publique(cle):
    try:
        with urllib.request.urlopen(urllib.request.Request(ap.BASE + ROUTE, headers={"Authorization": "Bearer " + cle}), timeout=60) as r:
            return r.status, r.read().decode()
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode()


def empreinte(adresse):
    return hashlib.sha256(adresse.strip(" \t\r\n").lower().encode()).hexdigest()


def dans_la_liste(adresse, cle):
    curseur = ""
    while True:
        code, page = interne("GET", ROUTE + "?limite=5000" + curseur, cle)
        if code != 200:
            raise ap.NonAbouti(f"lecture de la liste : HTTP {code} {page}")
        for ligne in page["adresses"]:
            if ligne["empreinte"] == empreinte(adresse):
                return ligne
        if not page["curseur"]:
            return None
        curseur = "&curseur=" + page["curseur"]


def importer(*adresses):
    demande = {"workspace_id": ap.WS, "subscribe_to_lists": ["temoin"], "contacts": [{"email": e} for e in adresses]}
    return ap.api("POST", "/api/contacts.import", demande).get("report") or {}


def statut(adresse):
    return ap.sql(f"SELECT status FROM contact_lists WHERE email = '{adresse}' AND list_id = 'temoin'")


def ecrits(adresse):
    return ap.sql(f"SELECT count(*) FROM message_history WHERE contact_email = '{adresse}' AND sent_at IS NOT NULL")


def piege(domaine, retiree=False):
    return {"genre": "domaine", "domaine": domaine, "motif": "piege", "constate_le": "2026-12-28T10:00:00Z", "retiree": retiree}


def chez_le_voisin():
    r = importer(MORTE, SAINE, PIEGEE)
    ap.case("l'import dit ce qui n'est pas envoyable, sans nommer le piège",
            r.get("hors_envoi") == {"boite_inexistante": 1, "adresse_non_utilisable": 1} and r.get("state") == "complet", r)
    vus = [statut(x) for x in (MORTE, PIEGEE, SAINE)]
    ap.case("inscrites « bounced », la saine active", vus == ["bounced", "bounced", "active"], vus)
    recu = ap.wait(lambda: ecrits(SAINE) == "1", 900)
    ap.case("la saine reçoit son mail, les deux autres rien", recu and ecrits(MORTE) == "0" and ecrits(PIEGEE) == "0",
            f"{ecrits(SAINE)}, {ecrits(MORTE)}, {ecrits(PIEGEE)}")


def run():
    lecture, pieges = jeton("LECTURE"), jeton("PIEGES")
    code, corps = publique(lecture)
    ap.case("adresse publique, bon jeton : 404 comme une route inconnue", code == 404 and "route_not_found" in corps, f"{code} {corps[:90]}")
    codes = [interne("GET", ROUTE, "faux")[0], interne("GET", ROUTE, pieges)[0], interne("POST", ROUTE, lecture, {"lignes": []})[0]]
    ap.case("cluster : faux jeton et jetons croisés refusés", codes == [401, 401, 401], codes)

    # Le premier espace apprend : le mail part, le serveur dit « User unknown ».
    ap.prepare()
    ap.SPACES[ap.WS] = ap.KEY
    importer(MORTE)
    if not ap.wait(lambda: ecrits(MORTE) == "1", 900):
        raise ap.NonAbouti("le premier mail n'est pas parti")
    ap.reject([MORTE])
    ligne = ap.wait(lambda: dans_la_liste(MORTE, lecture), 420)
    ap.case("apprise en moins de sept minutes, lisible par ODH", ligne and ligne["motif"] == "boite_inexistante" and not ligne["retiree"], ligne)
    ap.case("la ligne ne porte que le contrat", ligne and sorted(ligne) == ["constate_le", "empreinte", "maj_le", "motif", "retiree"], sorted(ligne or []))

    # Un autre client l'importe.
    code, dep = interne("POST", ROUTE, pieges, {"lignes": [piege(DOMAINE), piege("gmail.com")]})
    ap.case("piège par domaine déposé, Gmail rendu à relire",
            code == 200 and dep["appliquees"] == 1 and [x["domaine"] for x in dep["a_relire"]] == ["gmail.com"], dep)
    ap.inws(ap.WS_CLIENT, ap.prepare_and_keep)
    ap.inws(ap.WS_CLIENT, chez_le_voisin)
    code, dep = interne("POST", ROUTE, pieges, {"lignes": [piege(DOMAINE, True)]})
    rouverte = ap.inws(ap.WS_CLIENT, lambda: ap.wait(lambda: statut(PIEGEE) == "active", 420))
    ap.case("domaine levé : l'inscription rouvre, l'adresse morte reste fermée",
            dep.get("retirees") == 1 and rouverte and ap.inws(ap.WS_CLIENT, statut, MORTE) == "bounced", dep)
    r = ap.cli("admin:adresse-morte", "--data", json.dumps({"adresse": MORTE, "retirer": True}))
    ap.time.sleep(8)  # la lecture laisse de côté les cinq dernières secondes
    ap.case("retrait à la main", r.get("retiree") is True and dans_la_liste(MORTE, lecture)["retiree"], r)


if __name__ == "__main__":
    ap.log(f"espace {ap.WS}, préproduction {ap.cli('version').get('git_sha')}")
    try:
        run()
        code = 0 if ap.RESULT and all(ap.RESULT) else 1
    except ap.NonAbouti as e:
        print(f"NON ABOUTI : {e}")
        code = 2
    finally:
        if not ap.a.keep:
            for ws in (ap.WS, ap.WS_CLIENT):
                ap.log(f"{ws} effacé : {str(ap.cli('wipe', '--ids', ws, check=False))[:120]}")
    sys.exit(code)

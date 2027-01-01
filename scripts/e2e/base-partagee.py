#!/usr/bin/env python3
"""Épreuve de la base partagée en PRÉPRODUCTION (fiche 119) : naître, rester chez soi, supporter un gros voisin, disparaître.

  naissances   N espaces (200) créés par la vraie porte : N placements, AUCUNE base neuve ; temps de création.
  isolement    la même adresse dans deux espaces : chacun lit la sienne, la modifier ou l'effacer chez l'un ne touche pas l'autre.
  voisin       un espace de 100 000 contacts, interrogé sans relâche (API et SQL) ; les petits répondent-ils aussi vite qu'avant ?
  connexions   pic du rôle applicatif, mesuré pendant la charge : jamais plus de 20 par exemplaire.
  disparition  les espaces sont effacés : plus UNE ligne à eux dans aucune table, les deux témoins sont intacts.

Aucun mail : aucun profil d'envoi n'est créé. La limite de l'API est de 300 requêtes par minute et par adresse IP : la charge s'y tient, et un
429 rend l'essai non abouti au lieu de passer pour de la lenteur.

Sortie : 0 tient · 1 une case est fausse · 2 non abouti.   Usage : base-partagee.py [--n 200] [--contacts 100000] [--keep]"""
import argparse
import concurrent.futures as cf
import json
import os
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid

import base_espace  # même dossier

ap = argparse.ArgumentParser()
ap.add_argument("--n", type=int, default=200)
ap.add_argument("--contacts", type=int, default=100000)
ap.add_argument("--keep", action="store_true")
a = ap.parse_args()
BASE = "https://notifuse.staging.veridian.site"
STAMP = str(int(time.time()))[-7:]
PREFIXE = f"bpessai{STAMP}"  # + 3 chiffres : 17 caractères, sous la limite de 20
RESULT, CLES = [], {}
EXEMPLAIRES_MAX = 20  # VERIDIAN_SHARED_MAX_CONNECTIONS, par exemplaire


class NonAbouti(Exception):
    pass


def log(m):
    print(f"[bp] {time.strftime('%H:%M:%S')} {m}", file=sys.stderr, flush=True)


def case(nom, ok, detail):
    RESULT.append(bool(ok))
    print(f"{'OK ' if ok else 'KO '} {nom} : {detail}", flush=True)


def cli(*args, check=True, timeout=300):
    p = subprocess.run(["notifuse-admin", "--env", "staging", *args], capture_output=True, text=True, timeout=timeout)
    if check and p.returncode:
        raise NonAbouti(f"{' '.join(args[:2])} : {p.stdout[-200:]} {p.stderr[-200:]}")
    try:
        return json.loads(p.stdout)
    except ValueError:
        return {"_texte": p.stdout + p.stderr, "_rc": p.returncode}


def api(ws, method, res, body=None, **params):
    """(durée en ms, réponse) ; None pour un 404. Un 429 arrête l'essai."""
    url = BASE + res + ("?" + urllib.parse.urlencode(params) if params else "")
    req = urllib.request.Request(url, data=json.dumps(body).encode() if body is not None else None, method=method,
                                 headers={"Authorization": "Bearer " + CLES[ws], "Content-Type": "application/json"})
    t = time.monotonic()
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            txt = r.read().decode() or "{}"
        return (time.monotonic() - t) * 1000, json.loads(txt)
    except urllib.error.HTTPError as e:
        if e.code == 404:
            return (time.monotonic() - t) * 1000, None
        raise NonAbouti(f"{method} {res} : HTTP {e.code} {e.read().decode(errors='replace')[:200]}")
    except (urllib.error.URLError, TimeoutError) as e:
        raise NonAbouti(f"{method} {res} : {e}")


def admin(base, q, timeout=300):
    """SQL en administrateur, lecture seule : comptes d'ensemble. Jamais d'écriture par ici."""
    p = base_espace._lancer(base, "SET default_transaction_read_only = on;\n" + q, timeout)
    if p.returncode:
        raise NonAbouti("lecture administrateur : " + p.stderr.strip()[-200:])
    return p.stdout.strip()


def espace_sql(ws, q, timeout=600):
    p = base_espace.psql(ws, q, timeout)
    if p.returncode:
        raise NonAbouti(f"SQL de {ws} : {p.stderr.strip()[-200:]}")
    return p.stdout.strip()


def bases():
    return int(admin("postgres", "SELECT count(*) FROM pg_database WHERE datname LIKE 'notifuse_ws_%'"))


def places(etat):
    return int(admin("notifuse_system", f"SELECT count(*) FROM veridian_espace_partage WHERE workspace_id LIKE '{PREFIXE}%' AND etat = '{etat}'"))


def centile(v, q):
    v = sorted(v)
    return v[min(len(v) - 1, int(len(v) * q))]


def naitre(ws):
    owner = f"{ws}@e2e.veridian.site"
    t = time.monotonic()
    r = cli("provision", ws, "--email", owner, "--owner-hub-user-id", str(uuid.uuid5(uuid.NAMESPACE_URL, owner)))
    d = time.monotonic() - t
    cle = r.get("api_key") or (r.get("data") or {}).get("api_key")
    if not cle:
        raise NonAbouti(f"provision de {ws} sans api_key : {sorted(r)}")
    CLES[ws] = cle
    return d


def lignes(ids):
    """Par table de la base partagée : lignes portant un de ces espaces. Compté en administrateur, donc sans filtre : rien ne se cache."""
    liste = ",".join(f"'{i}'" for i in ids)
    q = f"""SELECT relname, n FROM (SELECT c.relname, (xpath('/row/n/text()', query_to_xml(format(
        'SELECT count(*) AS n FROM public.%I WHERE workspace_id = ANY(%L::text[])', c.relname, ARRAY[{liste}]), false, true, '')))[1]::text::bigint AS n
        FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = 'workspace_id'
        WHERE s.nspname = 'public' AND c.relkind IN ('r','p') AND NOT c.relispartition) t WHERE n > 0 ORDER BY n DESC"""
    return {k: int(v) for k, v in (l.split("|") for l in admin("notifuse_partagee", q).splitlines() if "|" in l)}


def naissances(ids):
    avant = bases()
    log(f"{len(ids)} espaces à créer, {avant} bases avant")
    with cf.ThreadPoolExecutor(3) as ex:
        durees = list(ex.map(naitre, ids))
    apres, n = bases(), places("actif")
    case("naissances", n == len(ids) and apres <= avant,
         f"{n}/{len(ids)} dans la base partagée, bases {avant} → {apres} ; création p50 {centile(durees, .5):.1f} s, p95 {centile(durees, .95):.1f} s")


def isolement(x, y):
    mail = f"commun-{STAMP}@example.com"
    for ws, nom in ((x, "Alpha"), (y, "Beta")):
        api(ws, "POST", "/api/contacts.upsert", {"workspace_id": ws, "contact": {"email": mail, "first_name": nom}})
    lire = lambda ws: (((api(ws, "GET", "/api/contacts.getByEmail", workspace_id=ws, email=mail)[1] or {}).get("contact")) or {}).get("first_name")
    un = (lire(x), lire(y))
    api(x, "POST", "/api/contacts.upsert", {"workspace_id": x, "contact": {"email": mail, "first_name": "Change"}})
    deux = (lire(x), lire(y))
    api(x, "POST", "/api/contacts.delete", {"workspace_id": x, "email": mail})
    trois = (lire(x), lire(y))
    case("isolement", (un, deux, trois) == (("Alpha", "Beta"), ("Change", "Beta"), (None, "Beta")), f"créés {un}, modifié {deux}, effacé {trois}")


def mesurer(petits, secondes):
    """Une lecture par seconde, à tour de rôle, sur de petits espaces : ce qu'un petit client ressent."""
    d, fin, i = [], time.monotonic() + secondes, 0
    while time.monotonic() < fin:
        ws = petits[i % len(petits)]
        res, p = (("/api/contacts.list", {"limit": 20}), ("/api/lists.list", {}), ("/api/templates.list", {}))[i % 3]
        ms, _ = api(ws, "GET", res, workspace_id=ws, **p)
        d.append(ms)
        i += 1
        time.sleep(max(0, 1 - ms / 1000))
    return d


def machine():
    """Attente (PSI) du pod de la base et de sa machine, cumulée en µs, et mémoire du pod en octets. rise est partagée : sans ces chiffres, un
    ralentissement dû aux voisins passerait pour un défaut de la base (demande de l'infra, 01/01/2027)."""
    cmd = ("for f in cpu io; do for d in /sys/fs/cgroup/$f.pressure /proc/pressure/$f; do grep some $d | sed 's/.*total=//'; done; done; "
           "grep full /proc/pressure/io | sed 's/.*avg10=//; s/ .*//'; cat /sys/fs/cgroup/memory.current /sys/fs/cgroup/memory.max")
    p = subprocess.run(base_espace.KUBECTL[:base_espace.KUBECTL.index("--") + 1] + ["sh", "-c", cmd], capture_output=True, text=True, timeout=30)
    v = p.stdout.split()
    if p.returncode or len(v) != 7 or v[6] == "max":
        raise NonAbouti(f"attente de la machine illisible : {p.stdout[-120:]} {p.stderr[-120:]}")
    return {"t": time.monotonic(), "cpu_pod": int(v[0]), "cpu_machine": int(v[1]), "disque_pod": int(v[2]), "disque_machine": int(v[3]),
            "disque_10s": float(v[4]), "memoire": int(v[5]), "limite": int(v[6])}


def attente(x, y):
    """Part du temps passée à attendre entre deux relevés, en %."""
    d = (y["t"] - x["t"]) * 1e6
    return ", ".join(f"{n} {100 * (y[k] - x[k]) / d:.0f} %" for n, k in
                     (("processeur pod", "cpu_pod"), ("machine", "cpu_machine"), ("disque pod", "disque_pod"), ("machine", "disque_machine")))


DISQUE_MAX = 25.0  # % du temps où TOUT attend le disque de la machine, sur 10 s : on s'arrête, la production d'Analytics est à côté


def voisin(gros, petits):
    m = machine()
    libre = (m["limite"] - m["memoire"]) / 2**20
    if libre < 700:
        raise NonAbouti(f"{libre:.0f} Mo libres sous la limite du pod : il serait tué, et l'échec ne dirait rien de la base")
    log(f"{a.contacts} contacts dans {gros}, {libre:.0f} Mo libres sous la limite du pod")
    t = time.monotonic()
    for debut in range(0, a.contacts, 10000):
        espace_sql(gros, f"""INSERT INTO contacts (email, first_name, last_name, created_at, updated_at)
            SELECT 'c' || g || '@example.com', 'Prénom' || g % 500, 'Nom' || g % 5000, now(), now() FROM generate_series({debut + 1}, {min(debut + 10000, a.contacts)}) g""")
        if machine()["disque_10s"] > DISQUE_MAX:
            raise NonAbouti("disque de la machine saturé pendant le remplissage : arrêté")
    n = int(espace_sql(gros, "SELECT count(*) FROM contacts WHERE email LIKE 'c%@example.com'"))
    if n != a.contacts:
        raise NonAbouti(f"{n} contacts écrits sur {a.contacts}")
    log(f"rempli en {time.monotonic() - t:.0f} s")

    charge, pics, pannes, seuls, avec = [], [], [], [], []

    def charger(stop):
        def par_api():
            # 4 fils, un appel toutes les 1,5 s chacun : 160 par minute, plus 60 pour la mesure, sous les 300 permis.
            while not stop.is_set():
                try:
                    charge.append(api(gros, "GET", "/api/contacts.list", workspace_id=gros, limit=100, last_name="Nom42", with_contact_lists="true")[0])
                except NonAbouti as e:
                    pannes.append(str(e))
                    return
                stop.wait(1.5)

        def par_sql():
            while not stop.is_set():
                try:
                    espace_sql(gros, "SELECT count(*), count(DISTINCT last_name), max(length(first_name)) FROM contacts WHERE last_name LIKE '%9%' OR first_name LIKE '%7%'")
                except NonAbouti as e:
                    pannes.append(str(e))
                    return

        def compter():
            while not stop.is_set():
                try:
                    pics.append(int(admin("postgres", "SELECT count(*) FROM pg_stat_activity WHERE usename = 'notifuse_app' AND application_name <> 'psql'")))
                    if machine()["disque_10s"] > DISQUE_MAX:
                        pannes.append("disque de la machine saturé : charge arrêtée")
                        stop.set()
                except NonAbouti as e:
                    pannes.append(str(e))
                stop.wait(5)

        fils = [threading.Thread(target=f, daemon=True) for f in [par_api] * 4 + [par_sql] * 3 + [compter]]
        for f in fils:
            f.start()
        return fils

    # Trois passages de chaque, alternés : une dérive de la machine touche alors les deux côtés.
    for passage in range(1, 4):
        x = machine()
        d = mesurer(petits, 60)
        y = machine()
        seuls.append(centile(d, .95))
        print(f"    passage {passage}, petits seuls   : p50 {centile(d, .5):.0f} ms, p95 {seuls[-1]:.0f} ms ; attente {attente(x, y)}", flush=True)
        stop = threading.Event()
        fils = charger(stop)
        try:
            x = machine()
            d = mesurer(petits, 60)
            y = machine()
        finally:
            stop.set()
            for f in fils:
                f.join(90)
        if pannes:
            raise NonAbouti(f"charge en panne au passage {passage} : {pannes[:2]}")
        avec.append(centile(d, .95))
        print(f"    passage {passage}, avec le gros    : p50 {centile(d, .5):.0f} ms, p95 {avec[-1]:.0f} ms ; attente {attente(x, y)} ; "
              f"mémoire du pod {y['memoire'] / 2**20:.0f} Mo", flush=True)
    if len(charge) < 60:
        raise NonAbouti(f"charge insuffisante : {len(charge)} appels")
    ref, sous = centile(seuls, .5), centile(avec, .5)
    # Tolérance sur la médiane des trois p95 : le triple, ou 300 ms de plus (le trajet réseau depuis ici pèse déjà plusieurs dizaines de ms).
    case("voisin", sous <= max(3 * ref, ref + 300), f"p95 des petits, seuls {[round(v) for v in seuls]} ms, avec le gros {[round(v) for v in avec]} ms ; "
         f"le gros : {len(charge)} appels, p95 {centile(charge, .95):.0f} ms")
    case("connexions", 0 < max(pics) <= 2 * EXEMPLAIRES_MAX, f"pic du rôle applicatif {max(pics)}, plafond {EXEMPLAIRES_MAX} par exemplaire")


def disparition(partants, temoins):
    reste = {ws: espace_sql(ws, "SELECT count(*) FROM contacts") for ws in temoins}
    avant = lignes(partants)
    if not avant:
        raise NonAbouti("aucune ligne comptée avant l'effacement : le compteur ne voit rien")
    log(f"{sum(avant.values())} lignes dans {len(avant)} tables, effacement")
    for i in range(0, len(partants), 25):
        cli("wipe", "--ids", ",".join(partants[i:i + 25]))
    t, apres, encore = time.monotonic(), avant, len(partants)
    while time.monotonic() - t < 900 and (apres or encore):  # marque, délai de grâce, deux passes du chef
        time.sleep(20)
        apres, encore = lignes(partants), places("efface")
    vus = {ws: espace_sql(ws, "SELECT count(*) FROM contacts") for ws in temoins}
    case("disparition", not apres and not encore, f"{sum(avant.values())} lignes → {sum(apres.values())} en {time.monotonic() - t:.0f} s, identifiants encore retenus : {encore}")
    case("témoins", vus == reste, f"contacts des deux espaces gardés : {list(reste.values())} → {list(vus.values())}")


def main():
    base_espace.autotest()
    if admin("notifuse_system", "SELECT to_regclass('veridian_espace_partage') IS NOT NULL") != "t":
        raise NonAbouti("la table de placement n'existe pas : version trop ancienne")
    log(f"préproduction {cli('version').get('git_sha')}, espaces {PREFIXE}000…")
    ids = [f"{PREFIXE}{i:03d}" for i in range(a.n)]
    try:
        naissances(ids)
        if not RESULT[-1]:
            return 1  # sans naissance dans la base partagée, la suite ne mesurerait rien
        isolement(ids[0], ids[1])
        voisin(ids[2], ids[3:13])
        disparition(ids[2:], ids[:2])
    finally:
        if not a.keep:
            for i in range(0, len(ids), 25):
                cli("wipe", "--ids", ",".join(ids[i:i + 25]), check=False)
            log("espaces effacés")
    return 0 if all(RESULT) else 1


if __name__ == "__main__":
    try:
        sys.exit(main())
    except NonAbouti as e:
        print(f"NON ABOUTI : {e}", file=sys.stderr)
        sys.exit(2)

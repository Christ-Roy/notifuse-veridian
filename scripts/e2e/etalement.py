#!/usr/bin/env python3
"""Le rythme d'envoi quand la fenêtre se ferme, en vrai, en PRÉPRODUCTION (fiche 100).

Deux espaces jetables, profils sur le puits local : aucun mail dehors.
1. Quatre mails dus, quinze minutes de fenêtre : tous partent avant la fermeture, sans rafale.
2. Une file pleine (30 mails pour google, 30 pour orange) et vingt-cinq minutes de fenêtre : jamais plus vite que le débit de chaque fournisseur, jamais
   plus que son plafond du jour, rien après la fermeture. L'application est redémarrée au milieu : aucun mail reçu deux fois.
Les réceptions sont comptées dans le journal du puits, suivi avant et après le redémarrage : l'historique de l'application ne prouverait pas un double.
Sortie : 0 tient, 1 une case est fausse, 2 non abouti.   Usage : etalement.py [--keep]"""
import collections
import datetime
import importlib.util
import json
import os
import re
import subprocess
import sys
import tempfile
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import autopause as ap  # noqa: E402

_s = importlib.util.spec_from_file_location("file_equitable", os.path.join(os.path.dirname(os.path.abspath(__file__)), "file-equitable.py"))
fe = importlib.util.module_from_spec(_s)  # le même banc : espace armé, copies d'une vraie entrée de file
_s.loader.exec_module(fe)

APP, NS = "deploy/notifuse-staging-notifuse", "notifuse-staging"
DEBITS = {"google": 2, "orange": 1}  # mails par minute
PLAFONDS = {"google": 12, "orange": 1000}
DISPERSION = 0.30
COURT, PLEIN = f"apessai{ap.STAMP[-5:]}a", f"apessai{ap.STAMP[-5:]}b"


def kube(*args, timeout=90):
    return subprocess.run([ap.KUBECTL, "-n", NS, *args], capture_output=True, text=True, errors="replace", timeout=timeout, env=ap.KENV)


class Puits:
    """Suit le journal du puits de chaque pod, du début à la fin : un redémarrage ne fait rien perdre."""

    def __init__(self):
        self.suivis, self.vus = [], set()

    def suivre(self):
        p = kube("get", "pods", "-o", "json")
        for pod in json.loads(p.stdout or "{}").get("items") or []:
            nom = pod["metadata"]["name"]
            noms = [c["name"] for c in (pod["spec"].get("initContainers") or []) + pod["spec"]["containers"]]
            if "notifuse-smtp-sink" in noms and nom not in self.vus and pod["status"].get("phase") == "Running":
                f = tempfile.NamedTemporaryFile("w+", suffix=".log", delete=False)
                self.suivis.append((subprocess.Popen([ap.KUBECTL, "-n", NS, "logs", "-f", nom, "-c", "notifuse-smtp-sink", "--since=5s"],
                                                     stdout=f, stderr=subprocess.DEVNULL, env=ap.KENV), f.name))
                self.vus.add(nom)

    def recus(self):
        n = collections.Counter()
        for _, f in self.suivis:
            with open(f, errors="replace") as x:
                n.update(re.findall(r"RCPT TO:<(c\d+@example\.com)>", x.read()))
        return n

    def fermer(self):
        for p, f in self.suivis:
            p.kill()
            os.unlink(f)


def regler(minutes):
    """Pose la fenêtre (ouverte maintenant, pour `minutes`), les débits et les plafonds. Rend l'heure de fermeture."""
    n = datetime.datetime.now(datetime.timezone.utc)
    fin = (n + datetime.timedelta(minutes=minutes)).replace(second=0, microsecond=0)
    if fin.date() != n.date():
        raise ap.NonAbouti("trop près de minuit UTC : rejouer plus tard")
    i = fe.profil()
    p = next(x for x in ap.api("GET", "/api/workspaces.get", id=ap.WS)["workspace"]["integrations"] if x["id"] == i)
    ap.api("POST", "/api/workspaces.updateIntegration", {"workspace_id": ap.WS, "integration_id": i, "name": p["name"], "provider": {
        **p["email_provider"], "veridian_provider_class_rates": {c: DEBITS.get(c, 1) for c in ap.CLASSES},
        "veridian_provider_class_daily_cap": {c: PLAFONDS.get(c, 1000) for c in ap.CLASSES},
        "veridian_sending_window": {"days": [0, 1, 2, 3, 4, 5, 6], "start_hour": n.hour, "end_hour": fin.hour, "end_minute": fin.minute, "timezone": "UTC"}}})
    return fin


def classer():
    """Contact pair : orange, impair : google. La classe portée par l'entrée fait foi au moment de l'envoi ; ses débits viennent du profil."""
    n = ap.sql("""WITH u AS (UPDATE email_queue SET payload = (payload - 'veridian_provider_class_rates' - 'veridian_provider_class_daily_cap' - 'veridian_sending_window') || jsonb_build_object('veridian_provider_class',
        CASE WHEN substring(contact_email from 2 for position('@' in contact_email) - 2)::int % 2 = 0 THEN 'orange' ELSE 'google' END)
        WHERE contact_email ~ '^c[0-9]+@example.com$' RETURNING 1) SELECT count(*) FROM u""")
    return int(n or 0)


def departs():
    """[(numéro de contact, heure d'envoi)] dans l'ordre."""
    li = ap.sql("""SELECT substring(contact_email from 2 for position('@' in contact_email) - 2), extract(epoch from sent_at) FROM message_history
        WHERE contact_email ~ '^c[0-9]+@example.com$' AND sent_at IS NOT NULL ORDER BY sent_at""")
    return [(int(a), float(b)) for a, b in (x.split("|") for x in li.splitlines())]


def reprendre():
    ap.api("POST", "/api/veridian/emailProfiles.resume", {"workspace_id": ap.WS, "integration_id": fe.profil()})


def lancer(n, minutes):
    ap.sql("DELETE FROM email_queue")
    fin = regler(minutes)
    fe.copier(1, n)
    if classer() != n:
        raise ap.NonAbouti("les mails de la file n'ont pas tous reçu leur fournisseur")
    reprendre()
    return fin


def relancer():
    """Redémarre l'application, sans attendre. Rend l'heure de l'ordre."""
    a = time.time()
    if kube("rollout", "restart", APP).returncode:
        raise ap.NonAbouti("redémarrage refusé")
    return a


def eveiller(ws):
    """La préproduction s'endort sans visite ; pendant le redémarrage, l'API ne répond pas et c'est normal."""
    try:
        ap.inws(ws, ap.api, "GET", "/api/workspaces.get", id=ws)
    except (ap.NonAbouti, OSError):
        pass


def main():
    env = json.loads(kube("get", APP, "-o", "json").stdout)["spec"]["template"]["spec"]["containers"][0].get("env") or []
    if next((e.get("value") for e in env if e["name"] == "VERIDIAN_PACING_RELECTURE"), None) != "on":
        raise ap.NonAbouti("VERIDIAN_PACING_RELECTURE n'est pas allumé en préproduction")
    ap.log(f"préproduction {ap.cli('version').get('git_sha')}")
    puits = Puits()
    try:
        ap.inws(COURT, fe.armer, 4)
        ap.inws(PLEIN, fe.armer, 60)
        puits.suivre()
        fin = {COURT: ap.inws(COURT, lancer, 4, 15), PLEIN: ap.inws(PLEIN, lancer, 60, 25)}
        ap.log(f"fermetures : {fin[COURT]:%H:%M} et {fin[PLEIN]:%H:%M} UTC")
        while datetime.datetime.now(datetime.timezone.utc) < fin[COURT] + datetime.timedelta(seconds=40):
            puits.suivre()
            eveiller(COURT)
            time.sleep(10)
        d = ap.inws(COURT, departs)
        ecarts = [round(b - a) for (_, a), (_, b) in zip(d, d[1:])]
        ap.case("quatre mails dus en quinze minutes : tous partis avant la fermeture", len(d) == 4 and d[-1][1] < fin[COURT].timestamp(), f"{len(d)} partis, écarts {ecarts} s")
        ap.case("sans rafale", bool(ecarts) and min(ecarts) >= 60, f"plus petit écart {min(ecarts) if ecarts else '?'} s")

        avant = len(ap.inws(PLEIN, departs))
        coupure = relancer()
        while datetime.datetime.now(datetime.timezone.utc) < fin[PLEIN] + datetime.timedelta(seconds=100):
            puits.suivre()
            eveiller(PLEIN)
            time.sleep(3)
        d = ap.inws(PLEIN, departs)
        apres = [t for _, t in d if t > coupure + 1]
        ap.case("l'envoi a tenu avant et après le redémarrage", avant >= 5 and len(apres) >= 2, f"{avant} avant, {len(apres)} après")
        for nom, reste in (("google", 1), ("orange", 0)):
            h = [t for c, t in d if c % 2 == reste]
            pas = 60 / DEBITS[nom]
            courts = [round(b - a, 1) for a, b in zip(h, h[1:]) if b - a < pas * (1 - DISPERSION) - 2 and not a <= (apres or [0])[0] <= b + 1]
            ap.case(f"{nom} : jamais plus vite que {DEBITS[nom]} par minute", bool(h) and not courts, f"{len(h)} partis, écarts trop courts {courts}")
            ap.case(f"{nom} : plafond du jour tenu", len(h) <= PLAFONDS[nom], f"{len(h)} pour {PLAFONDS[nom]}")
        dernier = max(t for _, t in d)
        ap.case("rien après la fermeture", dernier < fin[PLEIN].timestamp() + 2, f"dernier à {datetime.datetime.fromtimestamp(dernier, datetime.timezone.utc):%H:%M:%S}")
        recus = puits.recus()
        # Les deux espaces ont les mêmes numéros de contact 1 à 4 : deux réceptions au plus pour ceux-là, une pour les autres.
        doubles = {c: n for c, n in recus.items() if n > (2 if int(c[1:c.index("@")]) <= 4 else 1)}
        ap.case("aucun mail reçu deux fois, redémarrage compris", sum(recus.values()) >= len(d) and not doubles, f"{sum(recus.values())} réceptions, doubles {doubles}")
    finally:
        puits.fermer()
        if not ap.a.keep:
            ap.log(f"espaces effacés : {json.dumps(ap.cli('wipe', '--ids', f'{COURT},{PLEIN}', check=False))[:160]}")
    return 0 if ap.RESULT and all(ap.RESULT) else 1


if __name__ == "__main__":
    try:
        sys.exit(main())
    except ap.NonAbouti as e:
        print(f"NON ABOUTI : {e}", file=sys.stderr)
        sys.exit(2)

#!/usr/bin/env python3
"""Équité de la file d'envoi entre clients, en vrai, en préproduction (fiche 119, internal/service/queue/veridian_rounds.go).

Six gros espaces au débit lent (20 mails par minute : un lot dure 45 s) ont chacun 120 mails en file, plus que les cinq places de la boucle. Un petit
espace met un mail en file toutes les 6 s. Mesuré en base : le temps entre la mise en file et l'envoi de chaque mail du petit. Avec la boucle de
l'amont, il attendait la fin du lot du plus lent. Les gros sont contrôlés aussi : ils envoient pendant la mesure (sinon elle ne prouve rien), à leur
débit, et jamais deux fois le même mail.

Espaces jetables apessai…, profils SMTP sur le puits local (127.0.0.1:1025) : aucun mail dehors. Les entrées de file sont des copies d'une vraie entrée,
mise en file par une vraie séquence pendant que le profil est en pause.
Sortie : 0 tient, 1 une case est fausse, 2 non abouti.   Usage : file-equitable.py [--keep]"""
import json
import os
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import autopause as ap  # noqa: E402  (espace, puits, séquences et base : le même banc)

GROS, PAR_GROS, DEBIT, PETITS = 6, 120, 20, 20
ATTENTE_MAX = 10.0  # s, 95e centile : un passage par seconde, un envoi, et de la marge ; l'ancienne boucle faisait attendre jusqu'à 45 s


MODELES = {}  # espace -> sa vraie entrée de file, gardée ici : la reprise du profil l'envoie, donc la retire de la file


def ids(n):
    return [f"apessai{ap.STAMP[-5:]}{i}" for i in range(n)]


def profil():
    w = ap.api("GET", "/api/workspaces.get", id=ap.WS)["workspace"]
    return next(i["id"] for i in w["integrations"] if i["type"] == "email")


def armer(contacts):
    """Espace prêt, profil en pause, une vraie entrée en file (le modèle des copies), et les contacts inscrits à la liste."""
    ap.STAMP = ap.WS[-6:]  # une adresse de propriétaire par espace
    ap.prepare()
    ap.SPACES[ap.WS] = ap.KEY
    ap.api("POST", "/api/veridian/emailProfiles.pause", {"workspace_id": ap.WS, "integration_id": profil()})
    ap.enroll("temoin", ["modele@example.com"])
    if not ap.wait(lambda: ap.sql("SELECT count(*) FROM email_queue WHERE source_id = 'temoin'") == "1", 300, 5):
        raise ap.NonAbouti(f"{ap.WS} : la séquence n'a mis aucun mail en file")
    MODELES[ap.WS] = ap.sql("SELECT to_jsonb(q) FROM email_queue q WHERE contact_email = 'modele@example.com'")
    json.loads(MODELES[ap.WS])
    # Inscrits à la liste sans déclencher la séquence : la garde finale exige une inscription active, la file vient des copies.
    ap.api("POST", "/api/automations.pause", {"workspace_id": ap.WS, "automation_id": "temoin"})
    ap.enroll("temoin", [f"c{g}@example.com" for g in range(1, contacts + 1)])
    ap.api("POST", "/api/automations.activate", {"workspace_id": ap.WS, "automation_id": "temoin"})


def copier(debut, fin):
    """Met en file les contacts debut..fin : des copies de l'entrée modèle, prêtes à partir. Une copie qui n'entre pas en file arrête l'épreuve."""
    modele = MODELES[ap.WS].replace("'", "''")
    n = ap.sql(f"""WITH i AS (INSERT INTO email_queue SELECT (jsonb_populate_record(NULL::email_queue, '{modele}'::jsonb || jsonb_build_object(
        'id', gen_random_uuid()::text, 'contact_email', 'c' || g || '@example.com', 'message_id', '{ap.WS}_' || gen_random_uuid(), 'status', 'pending',
        'attempts', 0, 'created_at', clock_timestamp(), 'updated_at', clock_timestamp(), 'next_retry_at', NULL, 'defer_reason', NULL, 'defer_detail', NULL,
        'defer_profile', NULL, 'deferred_at', NULL, 'last_error', NULL))).* FROM generate_series({debut}, {fin}) g RETURNING 1) SELECT count(*) FROM i""")
    if n != str(fin - debut + 1):
        raise ap.NonAbouti(f"{ap.WS} : {n} mail(s) mis en file, {fin - debut + 1} attendu(s)")


def partis():
    return int(ap.sql("SELECT count(*) FROM message_history WHERE contact_email LIKE 'c%@example.com' AND sent_at IS NOT NULL") or 0)


def main():
    version = ap.cli("version").get("git_sha")
    gros, petit = ids(GROS), "apessai" + ap.STAMP[-5:] + "p"
    ap.log(f"préproduction {version}, {GROS} gros et un petit")
    tous = gros + [petit]
    try:
        for ws in tous:
            ap.inws(ws, armer, PAR_GROS if ws != petit else PETITS)
            ap.log(f"{ws} prêt")
        for ws in gros:
            # Le débit du profil ne se pose qu'ici : le mail de vérification et la mise en file ne doivent pas l'attendre.
            i = ap.inws(ws, profil)
            p = next(x for x in ap.inws(ws, ap.api, "GET", "/api/workspaces.get", id=ws)["workspace"]["integrations"] if x["id"] == i)
            ap.inws(ws, ap.api, "POST", "/api/workspaces.updateIntegration", {"workspace_id": ws, "integration_id": i, "name": p["name"],
                                                                              "provider": {**p["email_provider"], "rate_limit_per_minute": DEBIT}})
            lu = ap.inws(ws, ap.api, "GET", "/api/workspaces.get", id=ws)["workspace"]["integrations"]
            r = next((x.get("email_provider") or {}).get("rate_limit_per_minute") for x in lu if x["id"] == i)
            if r != DEBIT:
                raise ap.NonAbouti(f"{ws} : débit lu {r}, {DEBIT} attendu")
        for ws in tous:
            ap.inws(ws, ap.sql, "DELETE FROM email_queue")
        for ws in gros:
            ap.inws(ws, copier, 1, PAR_GROS)
        for ws in tous:
            ap.inws(ws, ap.api, "POST", "/api/veridian/emailProfiles.resume", {"workspace_id": ws, "integration_id": ap.inws(ws, profil)})
        if not ap.wait(lambda: all(ap.inws(ws, partis) >= 1 for ws in gros), 180, 3):
            raise ap.NonAbouti(f"les gros n'envoient pas tous : {[ap.inws(ws, partis) for ws in gros]}")
        avant = [ap.inws(ws, partis) for ws in gros]
        t0 = time.time()
        for n in range(1, PETITS + 1):
            ap.inws(petit, copier, n, n)
            time.sleep(6)
        ap.wait(lambda: ap.inws(petit, partis) >= PETITS, 120, 3)
        duree = time.time() - t0
        apres = [ap.inws(ws, partis) for ws in gros]
        lat = sorted(float(x) for x in ap.inws(petit, ap.sql, """SELECT extract(epoch FROM sent_at - created_at) FROM message_history
            WHERE contact_email LIKE 'c%@example.com' AND sent_at IS NOT NULL""").splitlines())
        # created_at de l'historique est l'heure de mise en file (worker.go, upsertMessageHistory).
        envois = [b - a for a, b in zip(avant, apres)]
        ap.case("les gros envoient pendant la mesure", min(envois) >= 3, f"{envois} mails en {duree:.0f} s, débit permis {DEBIT} par minute")
        # Le débit se lit sur les heures d'envoi, pas sur la durée vue d'ici : les lectures en base, une par espace, allongent la fenêtre.
        debits = [float(ap.inws(ws, ap.sql, """SELECT (count(*) - 1) * 60 / extract(epoch FROM max(sent_at) - min(sent_at)) FROM message_history
            WHERE contact_email LIKE 'c%@example.com' AND sent_at IS NOT NULL""")) for ws in gros]
        ap.case("aucun gros ne dépasse son débit", max(debits) <= DEBIT * 1.02, f"{max(debits):.1f} mails par minute au plus, {DEBIT} permis")
        ap.case("tous les mails du petit sont partis", len(lat) == PETITS, f"{len(lat)} sur {PETITS}")
        if lat:
            p95 = lat[min(len(lat) - 1, int(len(lat) * .95))]
            ap.case("le petit n'attend pas les gros", p95 <= ATTENTE_MAX, f"médiane {lat[len(lat) // 2]:.1f} s, 95e centile {p95:.1f} s, pire {lat[-1]:.1f} s")
        doubles = sum(int(ap.inws(ws, ap.sql, """SELECT count(*) FROM (SELECT contact_email FROM message_history WHERE contact_email LIKE 'c%@example.com'
            AND sent_at IS NOT NULL GROUP BY 1 HAVING count(*) > 1) x""") or 0) for ws in tous)
        ap.case("aucun mail parti deux fois", doubles == 0, doubles)
    finally:
        if not ap.a.keep:
            ap.log(f"espaces effacés : {json.dumps(ap.cli('wipe', '--ids', ','.join(tous), check=False))[:160]}")
    return 0 if ap.RESULT and all(ap.RESULT) else 1


if __name__ == "__main__":
    try:
        sys.exit(main())
    except ap.NonAbouti as e:
        print(f"NON ABOUTI : {e}", file=sys.stderr)
        sys.exit(2)

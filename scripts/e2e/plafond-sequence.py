#!/usr/bin/env python3
"""Plafond du jour d'une séquence et `reponse.interessee`, en vrai, en préproduction (fiche 122).

Espace jetable au plan gratuit, profil SMTP sur le puits local (aucun mail dehors), deux séquences de 8 contacts :
  coupee : plafond de 5 par l'API → 5 mails partent, 3 attendent (`capacity`, « 5 envois sur 5 »)
  temoin : sans plafond            → 8 partent
Passage au payant : les 3 en attente partent. Réponses intéressées rangées en payant : le Hub n'est pas prévenu. Retour au gratuit : le Hub
accepte le total (2 personnes pour 3 réponses). Le réveil horaire des entrées est avancé en base, comme si l'heure était passée.
Sortie : 0 tient, 1 une case est fausse, 2 non abouti.   Usage : plafond-sequence.py [--keep]"""
import json
import os
import sys
import time
import uuid

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import autopause as ap  # noqa: E402  (espace, puits, séquences et base : le même banc)

PLAFOND, CONTACTS = 5, 8


def plan(nom):
    ap.cli("tenants:update-plan", "--data", json.dumps({"tenant_id": ap.WS, "plan": nom}))
    lu = ap.api("GET", "/api/veridian/me/workspace-plan", workspace_id=ap.WS).get("plan")
    if lu != nom:
        raise ap.NonAbouti(f"plan demandé {nom}, lu {lu}")


def reveiller():
    ap.sql("UPDATE email_queue SET next_retry_at = now() WHERE status = 'pending' AND next_retry_at > now()")


def reponse(contact, label):
    i = uuid.uuid4().hex
    ap.sql(f"""INSERT INTO veridian_mail_message (id, workspace_id, direction, kind, message_id, thread_id, contact_email, from_addr, subject, received_at,
        occurred_at, link, dedup_key, interest_label, interest_at) VALUES ('{i}', '{ap.WS}', 'in', 'reply_human', '<{i}@exemple.test>', 't_{i}', '{contact}',
        '{contact}', 'Re: essai fiche 122', now(), now(), '{{"automation_id":"coupee"}}', 'mid:{i}', '{label}', now())""")


def annonce():
    return int(ap.sql("SELECT hub_compte FROM veridian_automation_daily_cap WHERE automation_id = 'coupee'"))


def run():
    ap.prepare()
    plan("free")
    r = ap.api("POST", "/api/veridian/automations.setDailyCap", {"workspace_id": ap.WS, "automation_id": "coupee", "daily_cap": PLAFOND})
    ap.case("le plafond est posé et s'applique au plan gratuit", r.get("daily_cap") == PLAFOND and r.get("applies") is True, json.dumps(r))
    for seq in ("temoin", "coupee"):
        ap.enroll(seq, ap.mails(seq, "a", CONTACTS))

    def etat():
        attend = int(ap.sql("SELECT count(*) FROM email_queue WHERE source_id = 'coupee'") or 0)
        return ap.sent_count("temoin"), ap.sent_count("coupee"), attend

    # Un mail en train de partir est un instant dans l'historique ET dans la file : l'état ne se juge que lu deux fois pareil.
    def pose():
        e = etat()
        if e[0] < CONTACTS or e[1] + e[2] < CONTACTS or e[1] < PLAFOND:
            return None
        time.sleep(10)
        return e if etat() == e else None

    t, c, attend = ap.wait(pose, 1500) or etat()
    if t < CONTACTS or c + attend < CONTACTS:
        raise ap.NonAbouti(f"les contacts ne sont pas tous passés en file : témoin {t}, plafonnée {c} + {attend} en attente")
    ap.case("sans plafond, tout part", t == CONTACTS, f"{t} envois")
    ap.case("plafonnée : exactement le plafond", c == PLAFOND, f"{c} envois, {attend} en attente")
    reveiller()
    time.sleep(45)
    t, c, attend = etat()
    ap.case("réveillée le même jour, elle ne dépasse pas", c == PLAFOND and attend == CONTACTS - PLAFOND, f"{c} envois, {attend} en attente")
    ex = ap.api("GET", "/api/veridian/queue.explain", workspace_id=ap.WS, group_by="automation,reason")
    motifs = [(g.get("automation_id"), g.get("reason"), g.get("count")) for g in ex.get("groups") or []]
    ap.case("queue.explain dit pourquoi", ("coupee", "capacity", CONTACTS - PLAFOND) in motifs, motifs)

    plan("pro")
    reveiller()
    ap.wait(lambda: ap.sent_count("coupee") >= CONTACTS, 300)
    ap.case("passage au payant : le reste part", ap.sent_count("coupee") == CONTACTS, f"{ap.sent_count('coupee')} envois")
    a, b, d = (f"contact@entreprise-{n}-{ap.STAMP}.test" for n in "abd")
    for contact, label in ((a, "rdv"), (a, "devis"), (b, "achat"), (d, "info")):
        reponse(contact, label)
    time.sleep(75)
    ap.case("en payant, le Hub n'est pas prévenu", annonce() == 0, annonce())
    plan("free")
    ap.wait(lambda: annonce() > 0, 180)
    ap.case("retour au gratuit : le Hub a accepté 2 entreprises (3 réponses, plus une simple question)", annonce() == 2, annonce())


def main():
    ap.log(f"espace {ap.WS}, préproduction {ap.cli('version').get('git_sha')}")
    try:
        run()
    finally:
        if not ap.a.keep:
            ap.log(f"espace effacé : {str(ap.cli('wipe', '--ids', ap.WS, check=False))[:160]}")
    return 0 if ap.RESULT and all(ap.RESULT) else 1


if __name__ == "__main__":
    try:
        sys.exit(main())
    except ap.NonAbouti as e:
        print(f"NON ABOUTI : {e}", file=sys.stderr)
        sys.exit(2)

#!/usr/bin/env python3
"""Le serveur d'une boîte refuse son mot de passe en pleine séquence, en vrai, en préproduction (fiche 123).

Le cas du 28/12/2026 : le premier mail part de la boîte A, puis A est refusée (535). Deux boîtes dans la rotation, A et B, sur le puits
local (aucun mail dehors ; le puits refuse A sur commande).
  relance de A         : elle attend A, ne part pas de B, n'use aucun essai, personne ne sort de sa séquence
  premier contact      : il part de B
  nouveau mot de passe : les relances repartent, de A
Avant le correctif : trois essais usés en quelques minutes, puis les personnes sortent de la séquence.
Sortie : 0 tient, 1 une case est fausse, 2 non abouti.   Usage : boite-refusee.py [--keep]"""
import os
import subprocess
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import autopause as ap  # noqa: E402  (espace, puits, séquences et base : le même banc)

LOGIN = f"boite-{ap.STAMP}"


def puits(commande):
    p = subprocess.run([ap.KUBECTL, "-n", "notifuse-staging", "exec", "deploy/notifuse-staging-notifuse", "-c", "smtp-sink", "--", "sh", "-c", commande],
                       capture_output=True, text=True, timeout=60, **{"env": ap.KENV})
    if p.returncode != 0:
        raise ap.NonAbouti(f"puits : {p.stderr[-200:]}")


def reglage(secret):
    return {"kind": "smtp", "smtp": {"host": "127.0.0.1", "port": 1025, "use_tls": False, "username": LOGIN, "password": secret},
            "rate_limit_per_minute": 600, "veridian_provider_class_rates": {c: 600 for c in ap.CLASSES},
            "veridian_provider_class_daily_cap": {c: 10000 for c in ap.CLASSES},
            "senders": [{"id": "sa", "email": f"ap-a-{ap.STAMP}@agences-veridian.fr", "name": "A", "is_default": True}]}


def usage(boite, valeur):
    ap.api("POST", "/api/veridian/emailProfiles.setUsage", {"workspace_id": ap.WS, "integration_id": boite, "usage": valeur})


def partis(contacts, boite):
    noms = ",".join(f"'{c}'" for c in contacts)
    return int(ap.sql(f"SELECT count(*) FROM message_history WHERE contact_email IN ({noms}) AND sent_at IS NOT NULL AND failed_at IS NULL "
                      f"AND veridian_profile_id = '{boite}'") or 0)


def noeud(i, genre, config, suite=None):
    return {"id": i, "automation_id": "suivi", "type": genre, "config": config, **({"next_node_id": suite} if suite else {})}


def en_file():
    lu = ap.sql("SELECT coalesce(defer_reason,'') || '|' || coalesce(defer_profile,'') || '|' || attempts FROM email_queue WHERE source_id = 'suivi'")
    return [x for x in lu.split("\n") if x]


def echecs():
    return int(ap.sql("SELECT count(*) FROM message_history WHERE failed_at IS NOT NULL") or 0)


def run():
    ap.prepare()
    integs = {i["name"]: i["id"] for i in ap.api("GET", "/api/workspaces.get", id=ap.WS)["workspace"]["integrations"]}
    b = integs["puits"]
    puits("mkdir -p /tmp/refus")
    a = ap.api("POST", "/api/workspaces.createIntegration",
               {"workspace_id": ap.WS, "name": "boite A", "type": "email", "provider": reglage("ancien")})["integration_id"]
    ap.cli("integrations:verify", ap.WS, "--id", a, "--to", "essai@example.com")
    usage(a, "commercial")
    usage(b, "unassigned")
    ap.api("POST", "/api/lists.create", {"workspace_id": ap.WS, "id": "suivi", "name": "suivi", "is_double_optin": False, "is_public": False})
    ap.api("POST", "/api/automations.create", {"workspace_id": ap.WS, "automation": {
        "id": "suivi", "workspace_id": ap.WS, "name": "suivi", "status": "draft", "list_id": "suivi", "root_node_id": "t",
        "trigger": {"event_kind": "list.subscribed", "list_id": "suivi", "frequency": "once"},
        "nodes": [noeud("t", "trigger", {}, "j0"), noeud("j0", "email", {"template_id": "tpl"}, "d"),
                  noeud("d", "delay", {"duration": 3, "unit": "minutes"}, "j1"), noeud("j1", "email", {"template_id": "tpl"})]}})
    ap.api("POST", "/api/automations.activate", {"workspace_id": ap.WS, "automation_id": "suivi"})

    anciens, nouveaux = ap.mails("suivi", "a", 2), ap.mails("suivi", "b", 2)
    ap.enroll("suivi", anciens)
    if not ap.wait(lambda: partis(anciens, a) >= 2, 600, 5):
        raise ap.NonAbouti(f"les premiers mails ne sont pas partis de A : {partis(anciens, a)} sur 2")
    puits(f"touch /tmp/refus/{LOGIN}")
    usage(b, "commercial")
    ap.log("premiers mails partis de A ; A est maintenant refusée, B est dans la rotation")

    if not ap.wait(lambda: len(en_file()) >= 2 or echecs() > 0, 900, 5):
        raise ap.NonAbouti("les relances ne sont pas passées en file")
    time.sleep(480)  # avant le correctif, les trois essais (1, 2 puis 4 min) et la sortie tiennent dans ce délai
    file = en_file()
    ap.case("les relances attendent leur boîte, sans essai usé", file == [f"mailbox_auth_refused|{a}|0"] * 2, file)
    ap.case("aucune relance n'est partie de l'autre boîte", partis(anciens, b) == 0, f"{partis(anciens, b)} par B")
    sorties = ap.sql("SELECT coalesce(string_agg(contact_email || ' ' || coalesce(exit_reason,''), ', '), '') FROM contact_automations "
                     "WHERE automation_id = 'suivi' AND status IN ('exited','failed')")
    ap.case("personne n'est sorti de sa séquence", sorties == "", sorties or "personne")
    ap.case("aucun échec inscrit à l'historique", echecs() == 0, echecs())
    ex = ap.api("GET", "/api/veridian/queue.explain", workspace_id=ap.WS, group_by="reason")
    motifs = [(g.get("reason"), g.get("count")) for g in ex.get("groups") or []]
    ap.case("queue.explain dit pourquoi", ("mailbox_auth_refused", 2) in motifs, motifs)

    ap.enroll("suivi", nouveaux)
    ap.wait(lambda: partis(nouveaux, b) >= 2, 600, 5)
    ap.case("un premier contact part de l'autre boîte", partis(nouveaux, b) >= 2 and partis(nouveaux, a) == 0,
            f"{partis(nouveaux, b)} par B, {partis(nouveaux, a)} par A")

    puits(f"rm -f /tmp/refus/{LOGIN}")
    ap.api("POST", "/api/workspaces.updateIntegration", {"workspace_id": ap.WS, "integration_id": a, "name": "boite A", "provider": reglage("nouveau")})
    ap.cli("integrations:verify", ap.WS, "--id", a, "--to", "essai@example.com")
    ap.wait(lambda: partis(anciens, a) >= 4, 300, 5)
    ap.case("nouveau mot de passe : les relances repartent, de leur boîte", partis(anciens, a) == 4 and partis(anciens, b) == 0,
            f"{partis(anciens, a)} par A, {partis(anciens, b)} par B")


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

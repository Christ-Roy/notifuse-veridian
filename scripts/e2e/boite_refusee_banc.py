"""Banc commun de boite-refusee.py et relache-retenue.py (fiche 123) : un espace jetable, une séquence à relance, et une boîte A que le
puits de préproduction refuse sur commande (deploy/k8s/valeurs-staging.yaml : /tmp/refus/<identifiant> existe = 535)."""
import subprocess
import sys
import time

import autopause as ap  # espace, puits, séquences et base

LOGIN = f"boite-{ap.STAMP}"


def _puits(commande):
    p = subprocess.run([ap.KUBECTL, "-n", "notifuse-staging", "exec", "deploy/notifuse-staging-notifuse", "-c", "notifuse-smtp-sink", "--", "sh", "-c", commande],
                       capture_output=True, text=True, timeout=60, **{"env": ap.KENV})
    if p.returncode != 0:
        raise ap.NonAbouti(f"puits : {p.stderr[-200:]}")


def refuser():
    _puits(f"mkdir -p /tmp/refus && touch /tmp/refus/{LOGIN}")


def refus_tenu():
    """Le refus vit dans le pod : un redémarrage (livraison, préproduction endormie) l'efface, et l'épreuve ne jugerait plus rien."""
    try:
        _puits(f"test -e /tmp/refus/{LOGIN}")
    except ap.NonAbouti:
        raise ap.NonAbouti("la préproduction a redémarré pendant l'épreuve : le refus simulé a disparu, rien n'est jugé")


def accepter():
    _puits(f"rm -f /tmp/refus/{LOGIN}")


def reglage(secret, par_minute=600):
    return {"kind": "smtp", "smtp": {"host": "127.0.0.1", "port": 1025, "use_tls": False, "username": LOGIN, "password": secret},
            "rate_limit_per_minute": 600, "veridian_provider_class_rates": {c: par_minute for c in ap.CLASSES},
            "veridian_provider_class_daily_cap": {c: 10000 for c in ap.CLASSES},
            "senders": [{"id": "sa", "email": f"ap-a-{ap.STAMP}@agences-veridian.fr", "name": "A", "is_default": True}]}


def usage(boite, valeur):
    ap.api("POST", "/api/veridian/emailProfiles.setUsage", {"workspace_id": ap.WS, "integration_id": boite, "usage": valeur, "always_open": True})


def verifier(boite):
    ap.cli("integrations:verify", ap.WS, "--id", boite, "--to", "essai@example.com")


def nouveau_secret(boite, par_minute=600):
    ap.api("POST", "/api/workspaces.updateIntegration", {"workspace_id": ap.WS, "integration_id": boite, "name": "boite A", "provider": reglage("nouveau", par_minute)})
    verifier(boite)


def port(boite, numero):
    """Le port de la boîte, écrit dans la base système de PRÉPRODUCTION (l'API refuserait un serveur qui ne répond pas, et lèverait la vérification)."""
    assert ap.WS.startswith("apessai")
    q = (f"UPDATE workspaces SET integrations = (SELECT jsonb_agg(CASE WHEN i->>'id' = '{boite}' THEN jsonb_set(i, '{{email_provider,smtp,port}}', '{int(numero)}') ELSE i END) "
         f"FROM jsonb_array_elements(integrations::jsonb) i) WHERE id = '{ap.WS}'")
    p = subprocess.run([ap.KUBECTL, "-n", "notifuse-staging", "exec", "-i", "deploy/notifuse-staging-db", "--", "psql", "-U", "postgres", "-d", "notifuse_system",
                        "-v", "ON_ERROR_STOP=1", "-Atq"], input=q, capture_output=True, text=True, timeout=60, **{"env": ap.KENV})
    if p.returncode != 0:
        raise ap.NonAbouti(f"psql système : {p.stderr[-200:]}")


def partis(contacts, boite):
    noms = ",".join(f"'{c}'" for c in contacts)
    return int(ap.sql(f"SELECT count(*) FROM message_history WHERE contact_email IN ({noms}) AND sent_at IS NOT NULL AND failed_at IS NULL "
                      f"AND veridian_profile_id = '{boite}'") or 0)


def en_file():
    """Une ligne par mail en attente : raison|boîte|essais usés."""
    lu = ap.sql("SELECT coalesce(defer_reason,'') || '|' || coalesce(defer_profile,'') || '|' || attempts FROM email_queue WHERE source_id = 'suivi'")
    return [x for x in lu.split("\n") if x]


def echecs():
    return int(ap.sql("SELECT count(*) FROM message_history WHERE failed_at IS NOT NULL") or 0)


def sorties():
    return ap.sql("SELECT coalesce(string_agg(contact_email || ' ' || coalesce(exit_reason,''), ', '), '') FROM contact_automations "
                  "WHERE automation_id = 'suivi' AND status IN ('exited','failed')")


def _noeud(i, genre, config, suite=None):
    return {"id": i, "automation_id": "suivi", "type": genre, "config": config, **({"next_node_id": suite} if suite else {})}


def preparer(seconde_boite):
    """Rend (A, B). A seule est commerciale au départ ; B le devient par usage(b, "commercial")."""
    ap.prepare()
    b = {i["name"]: i["id"] for i in ap.api("GET", "/api/workspaces.get", id=ap.WS)["workspace"]["integrations"]}["puits"]
    accepter()
    a = ap.api("POST", "/api/workspaces.createIntegration", {"workspace_id": ap.WS, "name": "boite A", "type": "email", "provider": reglage("ancien")})["integration_id"]
    verifier(a)
    usage(a, "commercial")
    usage(b, "unassigned")
    ap.api("POST", "/api/lists.create", {"workspace_id": ap.WS, "id": "suivi", "name": "suivi", "is_double_optin": False, "is_public": False})
    ap.api("POST", "/api/automations.create", {"workspace_id": ap.WS, "automation": {
        "id": "suivi", "workspace_id": ap.WS, "name": "suivi", "status": "draft", "list_id": "suivi", "root_node_id": "t",
        "trigger": {"event_kind": "list.subscribed", "list_id": "suivi", "frequency": "once"},
        "nodes": [_noeud("t", "trigger", {}, "j0"), _noeud("j0", "email", {"template_id": "tpl"}, "d"),
                  _noeud("d", "delay", {"duration": 3, "unit": "minutes"}, "j1"), _noeud("j1", "email", {"template_id": "tpl"})]}})
    ap.api("POST", "/api/automations.activate", {"workspace_id": ap.WS, "automation_id": "suivi"})
    return a, (b if seconde_boite else None)


def premiers_mails(gens, boite):
    ap.enroll("suivi", gens)
    if not ap.wait(lambda: partis(gens, boite) >= len(gens), 900, 5):
        raise ap.NonAbouti(f"les premiers mails ne sont pas partis de A : {partis(gens, boite)} sur {len(gens)} ; file {en_file()[:4]}")


def patienter(secondes):
    """Attend en tenant la préproduction éveillée (elle s'endort sans visite)."""
    fin = time.time() + secondes
    while time.time() < fin:
        ap.cli("version", check=False)
        time.sleep(min(30, max(0, fin - time.time())))


def lancer(run):
    ap.log(f"espace {ap.WS}, préproduction {ap.cli('version').get('git_sha')}")
    try:
        run()
        code = 0 if ap.RESULT and all(ap.RESULT) else 1
    except ap.NonAbouti as e:
        print(f"NON ABOUTI : {e}")
        code = 2
    finally:
        if not ap.a.keep:
            accepter()
            ap.log(f"espace effacé : {str(ap.cli('wipe', '--ids', ap.WS, check=False))[:160]}")
    sys.exit(code)

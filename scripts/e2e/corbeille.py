#!/usr/bin/env python3
"""Supprimer un contact et une campagne, puis les restaurer, en PRÉPRODUCTION (02/01/2027, fiche 137).

Tout passe par le jeton d'app d'une personne, comme une IA. Deux espaces : base partagée, base à lui. Jugé : le contact revient avec ses listes et
son historique, comparés par clé ; restaurer n'inscrit personne dans une séquence active (un témoin prouve qu'elle inscrit bien) ; une désinscription
survit à l'effacement ; une campagne programmée revient en brouillon ; « vider » exige une confirmation et efface pour de bon. Aucun mail ne part.
    python3 scripts/e2e/corbeille.py
Sortie : 0 tout tient, 1 une case est fausse, 2 non abouti. Comptes et espaces d'essai retirés à la fin."""
import os
import secrets
import subprocess
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import base_espace  # noqa: E402
import jeton_admin_hub  # noqa: E402
import importlib.util  # noqa: E402

spec = importlib.util.spec_from_file_location("sr", os.path.join(os.path.dirname(os.path.abspath(__file__)), "suppression-reversible.py"))
sr = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sr)
case, api, reussi, NonAbouti = sr.case, sr.api, sr.reussi, sr.NonAbouti


def sql(ws, q):
    p = base_espace.psql(ws, q)
    if p.returncode:
        raise NonAbouti("base de l'espace : " + p.stderr.strip()[-200:])
    return p.stdout.strip()


def historique(ws, email):
    return sql(ws, f"SELECT string_agg(kind || '/' || coalesce(entity_id, ''), ' ' ORDER BY created_at, id) FROM contact_timeline WHERE email = '{email}'")


def parcours(ws, j):
    def poster(route, corps):
        return reussi(api(j, "POST", route, {"workspace_id": ws, **corps}), route)

    def importer(*emails):
        poster("/api/contacts.import", {"subscribe_to_lists": ["essai"], "contacts": [{"email": e, "first_name": "Jeanne"} for e in emails]})

    def dans_la_corbeille(genre, recherche):
        return reussi(api(j, "GET", "/api/veridian/corbeille.list", workspace_id=ws, genre=genre, recherche=recherche), "corbeille")["entrees"]

    a, d, temoin = "abonnee@exemple.fr", "desinscrite@exemple.fr", "temoin@exemple.fr"
    poster("/api/lists.create", {"id": "essai", "name": "Essai"})
    importer(a, d)
    poster("/api/contactLists.updateStatus", {"email": d, "list_id": "essai", "status": "unsubscribed"})
    # Une séquence active, APRÈS ces imports : « list.subscribed » à chaque fois. Un délai seul : aucun mail.
    poster("/api/automations.create", {"automation": {
        "id": "seq", "workspace_id": ws, "name": "seq", "status": "draft", "list_id": "essai", "root_node_id": "t",
        "trigger": {"event_kind": "list.subscribed", "list_id": "essai", "frequency": "every_time"},
        "nodes": [{"id": "t", "automation_id": "seq", "type": "trigger", "config": {}, "next_node_id": "x"},
                  {"id": "x", "automation_id": "seq", "type": "delay", "config": {"duration": 30, "unit": "days"}}]}})
    poster("/api/automations.activate", {"automation_id": "seq"})
    avant = historique(ws, a)
    for e in (a, d):
        poster("/api/contacts.delete", {"email": e})
    case(historique(ws, a) == "", "supprimé, le contact n'est plus dans l'espace")
    lignes = dans_la_corbeille("contact", "abonnee")
    case(len(lignes) == 1 and lignes[0]["cle"] == a and lignes[0]["titre"] == "Jeanne", "il est dans la corbeille", lignes)
    if not lignes:
        return
    poster("/api/veridian/corbeille.restaurer", {"id": lignes[0]["id"]})
    case(historique(ws, a) == avant and avant != "", "restauré, il rend son historique, ni plus ni moins", f"{len(avant.split())} évènements")
    case(sql(ws, f"SELECT status FROM contact_lists WHERE email = '{a}' AND list_id = 'essai' AND deleted_at IS NULL") == "active", "et son inscription")
    importer(d, temoin)
    time.sleep(15)
    inscrits = sql(ws, "SELECT coalesce(string_agg(contact_email, ' ' ORDER BY contact_email), '') FROM contact_automations")
    if temoin not in inscrits:
        raise NonAbouti(f"le témoin n'est pas entré dans la séquence : l'absence des autres ne prouverait rien ({inscrits or 'personne'})")
    case(a not in inscrits, "restaurer n'a inscrit personne dans la séquence active", inscrits)
    case(sql(ws, f"SELECT status FROM contact_lists WHERE email = '{d}' AND list_id = 'essai'") == "unsubscribed" and d not in inscrits,
         "supprimée puis réimportée, la désinscrite le reste")

    e = dans_la_corbeille("contact", "desinscrite")[0]["id"]
    r = api(j, "POST", "/api/veridian/corbeille.vider", {"workspace_id": ws, "id": e})
    case(r[0] == 400, "vider sans confirmer est refusé", f"HTTP {r[0]}")
    poster("/api/veridian/corbeille.vider", {"id": e, "confirme": True})
    r = api(j, "POST", "/api/veridian/corbeille.restaurer", {"workspace_id": ws, "id": e})
    case(r[0] == 404 and sql(ws, "SELECT count(*) FROM veridian_corbeille WHERE contenu::text LIKE '%desinscrite@%'") == "0", "vidée, elle est effacée pour de bon", f"HTTP {r[0]}")

    sql(ws, f"INSERT INTO broadcasts (id, workspace_id, name, status, audience, schedule, test_settings, created_at, updated_at) VALUES "
            f"('camp', '{ws}', 'Campagne', 'scheduled', '{{\"list\":\"essai\"}}', '{{\"is_scheduled\":true}}', '{{}}', now(), now())")
    poster("/api/broadcasts.delete", {"id": "camp"})
    poster("/api/veridian/corbeille.restaurer", {"id": dans_la_corbeille("campagne", "camp")[0]["id"]})
    case(sql(ws, "SELECT status || ' ' || (schedule->>'is_scheduled') FROM broadcasts WHERE id = 'camp'") == "draft false", "une campagne programmée revient en brouillon, sans date")


def jouer(partage):
    compte = sr.CompteTest.creer("corbeille")
    try:
        compte.ouvrir_mail()
        ws = compte.espace
        if not partage:
            ws = "corb" + secrets.token_hex(5)
            compte._signe("espace ordinaire", "POST", "/api/tenants/provision",
                          {"tenant_id": ws, "owner_email": compte.email, "owner_hub_user_id": compte.hub_user_id, "plan": "free"})
        print(f"== {ws}, {'base partagée' if partage else 'base à lui'}", flush=True)
        if base_espace.est_partage(ws) != partage:
            raise NonAbouti(f"{ws} n'est pas né où l'épreuve l'attend")
        p = subprocess.run(["hub", "--env", "staging", "link", compte.email, "--app", "notifuse", "--ext-id", ws, "--ext-slug", ws, "--name", ws, "--plan", "free"],
                           capture_output=True, text=True, timeout=120)
        if p.returncode:
            raise NonAbouti("rattachement au Hub : " + (p.stdout + p.stderr).strip()[-200:])
        try:
            parcours(ws, sr.jeton_de_la_personne(compte))
        finally:
            if not partage:
                compte._signe("rangement", "POST", "/api/veridian/admin/wipe-test-tenants",
                              {"tenant_ids": [ws], "safety_client_prefixes": ["canary"], "include_orphans": False})
    finally:
        compte.retirer_mail()
        compte.supprimer()


if __name__ == "__main__":
    try:
        base_espace.autotest()
        for nom in ("CLIENT_ID", "CLIENT_SECRET"):
            v = os.environ.get(f"NOTIFUSE_E2E_{nom}") or jeton_admin_hub._lire(f"NOTIFUSE_E2E_STAGING_{nom}", jeton_admin_hub.CREDS)
            if v:
                os.environ[f"NOTIFUSE_E2E_{nom}"] = v
        if "--base-a-lui" not in sys.argv:  # la production n'a aujourd'hui que des bases à part
            jouer(True)
        jouer(False)
        print("VERDICT", "FAUX : " + " ; ".join(sr.faux) if sr.faux else "VRAI")
        sys.exit(1 if sr.faux else 0)
    except (NonAbouti, KeyError, IndexError, ValueError, OSError) as e:
        print(f"NON ABOUTI : {type(e).__name__} {e}")
        sys.exit(2)

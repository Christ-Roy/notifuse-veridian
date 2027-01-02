#!/usr/bin/env python3
"""Un vrai départ de mail en PRODUCTION, sa relance, et l'arrêt sur réponse, dans un espace d'essai à nous (02/01/2027, demande de la plateforme).

À jouer après une mise en production et avant le premier envoi des clients. Un profil écrit à deux de nos boîtes, comme un client : plage d'envoi
ouverte, étalement, débits par classe. L'une répond, l'autre se tait. La première ne doit plus rien recevoir, la seconde DOIT recevoir la relance, dans
le même fil : sans elle, « la relance s'est arrêtée » ne prouverait rien. Les trois adresses sont sur un domaine que Mail reçoit lui-même.

L'espace doit être un espace d'essai (identifiant « e2e… », propriétaire en @test.veridian.site) ; sinon rien n'est joué. Environ une heure et demie.
    python3 scripts/e2e/depart-relance-prod.py --ws <espace> --email <propriétaire> --hub-user-id <uuid> --real-send
Sortie : 0 prouvé, 1 un écart, 2 non abouti. Séquences et profils d'essai retirés à la fin, échec compris."""
import argparse
import datetime
import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

API, DOM = "https://notifuse.app.veridian.site", "messagerie-nord-776.fr"
CLASSES = ("corporate", "corporate_selfhost", "other_hoster", "google", "microsoft", "orange", "free", "sfr", "laposte", "ovh", "ionos", "yahoo", "apple", "gmx")
ap = argparse.ArgumentParser()
ap.add_argument("--ws", required=True)
ap.add_argument("--email", required=True)
ap.add_argument("--hub-user-id", required=True)
ap.add_argument("--real-send", action="store_true")
ap.add_argument("--plage", type=float, default=1.6, help="heures d'ouverture à partir de maintenant")
a = ap.parse_args()
WS, S = a.ws, str(int(time.time()))[-6:]
PROFIL, REPOND, MUET = (f"{n}-{S}@{DOM}" for n in ("depart", "repond", "muet"))
SEQ, SEQ2 = f"depart{S}", f"apres{S}"
CLE, INTEG, faux = None, {}, []


class NonAbouti(Exception):
    pass


def dire(m):
    print(f"{time.strftime('%H:%M:%S')} {m}", flush=True)


def case(ok, quoi, detail=""):
    dire(f"{'OK ' if ok else 'KO '} {quoi}{' : ' + str(detail)[:320] if detail != '' else ''}")
    if not ok:
        faux.append(quoi)
    return ok


def api(methode, route, corps=None, tolere=False, **params):
    params.setdefault("workspace_id", WS) if methode == "GET" else None
    req = urllib.request.Request(API + route + ("?" + urllib.parse.urlencode(params) if params else ""), method=methode,
                                 data=json.dumps(corps).encode() if corps is not None else None,
                                 headers={"Authorization": "Bearer " + CLE, "Content-Type": "application/json"})
    for essai in range(4):
        try:
            with urllib.request.urlopen(req, timeout=60) as r:
                return json.loads(r.read().decode() or "{}")
        except urllib.error.HTTPError as e:
            if e.code in (429, 502, 503) and essai < 3:
                time.sleep(20)
                continue
            if tolere:
                return {"_http": e.code}
            raise NonAbouti(f"{methode} {route} : HTTP {e.code} {e.read().decode(errors='replace')[:250]}")
        except (urllib.error.URLError, TimeoutError) as e:
            if essai < 3:
                time.sleep(20)
                continue
            raise NonAbouti(f"{methode} {route} : {e}")


def ouvrir():
    """La clé de l'espace, par le provisionnement idempotent du Hub. L'espace doit déjà exister : ce script n'en crée pas."""
    global CLE
    if not re.fullmatch(r"e2e[a-z0-9]{6,20}", WS) or not a.email.endswith("@test.veridian.site"):
        raise NonAbouti("espace refusé : réservé aux espaces d'essai")
    p = subprocess.run(["notifuse-admin", "--env", "prod", "workspace-admins:list", WS], capture_output=True, text=True, timeout=120)
    if p.returncode or a.hub_user_id not in p.stdout or "owner" not in p.stdout:
        raise NonAbouti("espace absent, ou propriétaire différent : " + (p.stdout + p.stderr)[-200:])
    p = subprocess.run(["notifuse-admin", "--env", "prod", "provision", WS, "--email", a.email, "--owner-hub-user-id", a.hub_user_id], capture_output=True, text=True, timeout=300)
    try:
        r = json.loads(p.stdout)
    except ValueError:
        r = {}
    # La clé n'est rendue qu'à la création ; ensuite, le lien de connexion du propriétaire (60 s) donne une session. Compte d'essai seulement, vérifié ci-dessus.
    CLE = r.get("api_key")
    if not CLE and str(r.get("auto_login_url") or "").startswith(API + "/"):
        with urllib.request.urlopen(r["auto_login_url"], timeout=30) as page:
            m = re.search(r"setItem\('auth_token', \"([^\"]+)", page.read().decode(errors="replace"))
        CLE = m and m.group(1)
    if not CLE:
        raise NonAbouti(f"pas d'accès à cet espace (code {p.returncode}, champs {sorted(r)})")


def relais():
    c = {}
    for ligne in open(os.path.expanduser("~/credentials/.all-creds.env"), encoding="utf-8"):
        m = re.match(r"^(SMTP_AGENCE_(?:USER3|PW3|HOST|PORT))=(.*)$", ligne.rstrip("\n"))
        if m:
            c[m.group(1)] = m.group(2).strip().strip("\"'")
    if not c.get("SMTP_AGENCE_USER3") or not c.get("SMTP_AGENCE_PW3"):
        raise NonAbouti("accès du relais agence introuvables")
    return {"host": c.get("SMTP_AGENCE_HOST", "smtp.agence-veridian.fr"), "port": int(c.get("SMTP_AGENCE_PORT", "587")),
            "username": c["SMTP_AGENCE_USER3"], "password": c["SMTP_AGENCE_PW3"], "use_tls": True}


def plage():
    """Ouverte maintenant, un jour quelconque de la semaine, pour quelques heures : l'étalement s'y calcule comme chez un client."""
    n = datetime.datetime.now(datetime.timezone.utc)
    fin = min(n.hour * 60 + n.minute + int(a.plage * 60), 24 * 60 - 1)
    if fin - n.hour * 60 - n.minute < 60:
        raise NonAbouti("moins d'une heure avant minuit UTC : rejouer plus tard")
    return {"days": [0, 1, 2, 3, 4, 5, 6], "start_hour": n.hour, "end_hour": fin // 60, "end_minute": fin % 60, "timezone": "UTC"}


def preparer():
    smtp, p = relais(), plage()
    dire(f"plage d'envoi : {p}")
    for cle, adresse in (("profil", PROFIL), ("repond", REPOND), ("muet", MUET)):
        INTEG[cle] = api("POST", "/api/workspaces.createIntegration", {"workspace_id": WS, "name": f"essai-{cle}-{S}", "type": "email", "provider": {
            "kind": "smtp", "smtp": smtp, "rate_limit_per_minute": 10, "veridian_profile_daily_cap": 10, "veridian_sending_window": p,
            "veridian_provider_class_rates": {c: 5 for c in CLASSES}, "veridian_provider_class_daily_cap": {c: 10 for c in CLASSES},
            "senders": [{"id": "s1", "email": adresse, "name": "Essai Veridian", "is_default": True}]}})["integration_id"]
        api("POST", "/api/veridian/emailProfiles.setUsage", {"workspace_id": WS, "integration_id": INTEG[cle], "usage": "commercial" if cle == "profil" else "transactional"}, tolere=True)
    w = api("GET", "/api/workspaces.get", id=WS)["workspace"]
    w["settings"]["marketing_email_provider_id"] = INTEG["profil"]
    api("POST", "/api/workspaces.update", {"id": WS, "name": w["name"], "settings": w["settings"]})
    vue = {x["integration_id"]: x for x in api("GET", "/api/veridian/emailProfiles.overview")["profiles"]}
    envoient = [k for k, i in INTEG.items() if vue.get(i, {}).get("in_rotation")]
    if envoient != ["profil"]:
        raise NonAbouti(f"profils en rotation : {envoient}, un seul attendu")
    if "replies" in vue[INTEG["profil"]]:
        case(vue[INTEG["profil"]]["replies"] == "read", "le profil se sait lu", vue[INTEG["profil"]]["replies"])
    for tid, objet, texte in ((f"un{S}", f"TEST Veridian {S}", "premier mail"), (f"deux{S}", f"TEST Veridian {S}, relance", "relance")):
        arbre = {"id": "root", "type": "mjml", "attributes": {"version": "4.0.0"}, "children": [{"id": "b", "type": "mj-body", "children": [
            {"id": "s", "type": "mj-section", "children": [{"id": "c", "type": "mj-column", "children": [
                {"id": "t", "type": "mj-text", "content": f"Essai {S}, {texte}. <a href=\"{{{{ unsubscribe_url }}}}\">Se désinscrire</a>"}]}]}]}]}
        api("POST", "/api/templates.create", {"workspace_id": WS, "id": tid, "name": tid, "channel": "email", "category": "marketing",
                                              "email": {"sender_id": "s1", "subject": objet, "visual_editor_tree": arbre}})
    for sid, noeuds in ((SEQ, [("j0", "email", {"template_id": f"un{S}"}), ("d", "delay", {"duration": 5, "unit": "minutes"}), ("j1", "email", {"template_id": f"deux{S}"})]),
                        (SEQ2, [("j0", "email", {"template_id": f"un{S}"})])):
        api("POST", "/api/lists.create", {"workspace_id": WS, "id": sid, "name": sid, "is_double_optin": False, "is_public": False})
        tous = [("t", "trigger", {}), *noeuds]
        api("POST", "/api/automations.create", {"workspace_id": WS, "automation": {
            "id": sid, "workspace_id": WS, "name": sid, "status": "draft", "list_id": SEQ, "root_node_id": "t",
            "trigger": {"event_kind": "list.subscribed", "list_id": sid, "frequency": "once"},
            "nodes": [{"id": i, "automation_id": sid, "type": t, "config": c, **({"next_node_id": tous[n + 1][0]} if n + 1 < len(tous) else {})} for n, (i, t, c) in enumerate(tous)]}})
        api("POST", "/api/automations.activate", {"workspace_id": WS, "automation_id": sid})
    api("POST", "/api/contacts.import", {"workspace_id": WS, "subscribe_to_lists": [SEQ], "contacts": [{"email": REPOND, "first_name": "Répond"}, {"email": MUET, "first_name": "Muet"}]})


def envoyes(adresse):
    return sorted((m for m in api("GET", "/api/messages.list", limit=50).get("messages") or [] if m.get("contact_email") == adresse and m.get("sent_at") and not m.get("failed_at")),
                  key=lambda m: m["sent_at"])


def recus(de, vers):
    l = api("GET", "/api/veridian/mail.messages.list", direction="in", scope="all", limit=50)
    return [m for m in l.get("messages") or [] if (m.get("from") or "").lower().find(de) >= 0 and vers in json.dumps(m.get("to") or m.get("mailbox") or m).lower()]


def attendre(quoi, f, minutes):
    fin, debut = time.monotonic() + minutes * 60, time.monotonic()
    while time.monotonic() < fin:
        v = f()
        if v:
            dire(f"    {quoi} : {(time.monotonic() - debut) / 60:.1f} min")
            return v
        time.sleep(30)
    g = api("GET", "/api/veridian/queue.explain", group_by="reason", tolere=True).get("groups") or []
    dire(f"    {quoi} : rien en {minutes} min ; file : {[(x.get('reason'), x.get('count')) for x in g]}")
    return None


def jouer():
    # L'abonnement à la liste inscrit les deux, comme chez un client. La seconde séquence, elle, n'inscrit personne : elle sert à la fin.
    inscrits = attendre("inscription des deux", lambda: [x for x in api("GET", "/api/automations.enrollments", automation_id=SEQ, limit=50).get("enrollments") or []][1:], 5)
    if not case(inscrits, "les deux personnes sont inscrites"):
        return
    # 1. Premier mail aux deux : l'un tout de suite, l'autre au créneau suivant de l'étalement.
    if not case(attendre("premier mail à « répond »", lambda: envoyes(REPOND), 100), "le premier mail part pour de vrai"):
        return
    recu = attendre("arrivée chez « répond »", lambda: recus(PROFIL, REPOND), 15)
    if not case(recu, "il arrive dans la boîte"):
        return
    m = api("GET", "/api/veridian/mail.messages.get", id=recu[0]["id"])
    m = m.get("message") or m
    case(S in (m.get("subject") or "") and "premier mail" in (m.get("body_text") or ""), "c'est le bon mail, lu dans la boîte", m.get("subject"))
    # 2. La boîte répond, comme une personne.
    api("POST", "/api/veridian/mail.messages.reply", {"workspace_id": WS, "in_reply_to_message": recu[0]["id"], "profile_id": INTEG["repond"], "to": PROFIL,
                                                      "text": "Bonjour, merci pour votre message. Pouvez-vous me rappeler mardi ?"})
    retour = attendre("réponse reçue par le profil", lambda: [x for x in recus(REPOND, PROFIL) if x.get("kind") == "reply_human"], 15)
    case(retour, "la réponse revient et se classe en réponse humaine", (retour or [{}])[0].get("subject"))

    def sortie(adresse):
        for x in api("GET", "/api/automations.enrollments", automation_id=SEQ, limit=50).get("enrollments") or []:
            if (x.get("contact_email") or x.get("email")) == adresse:
                return x.get("status"), x.get("exit_reason")
        return None, None
    arret = attendre("sortie de séquence", lambda: sortie(REPOND) if sortie(REPOND)[0] not in (None, "active") else None, 10)
    case(arret and "repl" in str(arret[1]), "la séquence s'arrête pour qui a répondu", arret)
    # 3. L'autre se tait : sa relance DOIT partir, dans le fil du premier mail.
    deux = attendre("premier mail puis relance à « muet »", lambda: len(envoyes(MUET)) >= 2 and envoyes(MUET), 100)
    if case(deux, "la relance part pour qui n'a pas répondu"):
        dire(f"    départs : {[x['sent_at'] for x in deux]}")
        fil = attendre("arrivée de la relance", lambda: len(recus(PROFIL, MUET)) >= 2 and recus(PROFIL, MUET), 15) or []
        corps = [api("GET", "/api/veridian/mail.messages.get", id=x["id"]) for x in fil]
        corps = [c.get("message") or c for c in corps]
        rel = next((c for c in corps if "relance" in (c.get("body_text") or "")), {})
        un = next((c for c in corps if "premier mail" in (c.get("body_text") or "")), {})
        case(rel and un and un.get("message_id") in [rel.get("in_reply_to"), *(rel.get("references") or [])], "la relance est dans le fil du premier mail", rel.get("subject"))
    # 4. Bien après l'heure de sa relance (cinq minutes après son premier mail) : rien de plus pour qui a répondu, rien en file, et il ne se réinscrit pas.
    parti = datetime.datetime.fromisoformat(envoyes(REPOND)[0]["sent_at"].replace("Z", "+00:00"))
    time.sleep(max(0, 25 * 60 - (datetime.datetime.now(datetime.timezone.utc) - parti).total_seconds()))
    file = api("GET", "/api/veridian/queue.explain", group_by="reason").get("total")
    dire(f"    file d'attente de l'espace : {file}")
    case(len(envoyes(REPOND)) == 1, "qui a répondu n'a reçu qu'un seul mail", [x["sent_at"] for x in envoyes(REPOND)])
    r = api("POST", "/api/automations.enroll", {"workspace_id": WS, "automation_id": SEQ2, "contact_emails": [REPOND]})
    case([(x.get("status"), x.get("reason")) for x in r.get("results") or []] == [("blocked", "replied")], "une autre séquence le refuse, et dit pourquoi", r.get("results"))


def ranger():
    for sid in (SEQ, SEQ2):
        for geste in ("pause", "delete"):
            api("POST", f"/api/automations.{geste}", {"workspace_id": WS, "automation_id": sid}, tolere=True)
    w = api("GET", "/api/workspaces.get", id=WS)["workspace"]
    if w["settings"].get("marketing_email_provider_id") in INTEG.values():
        w["settings"]["marketing_email_provider_id"] = ""
        api("POST", "/api/workspaces.update", {"id": WS, "name": w["name"], "settings": w["settings"]}, tolere=True)
    for i in INTEG.values():
        api("POST", "/api/workspaces.deleteIntegration", {"workspace_id": WS, "integration_id": i}, tolere=True)
    reste = [i["id"] for i in api("GET", "/api/workspaces.get", id=WS)["workspace"].get("integrations") or [] if i["id"] in INTEG.values()]
    case(not reste, "plus rien ne peut envoyer depuis cet espace", f"{len(reste)} profil(s) d'essai restant(s)")


def main():
    if not a.real_send:
        raise NonAbouti("l'envoi réel exige --real-send")
    ouvrir()
    with urllib.request.urlopen(API + "/api/version", timeout=30) as r:
        dire(f"production {json.loads(r.read()).get('tag')}, espace {WS}, essai {S}")
    try:
        preparer()
        jouer()
    finally:
        ranger()
    return 1 if faux else 0


if __name__ == "__main__":
    try:
        c = main()
    except (NonAbouti, KeyError, OSError, subprocess.TimeoutExpired) as e:
        print(f"NON ABOUTI : {type(e).__name__} {e}", file=sys.stderr)
        c = 2
    dire({0: "VERDICT : prouvé", 1: f"VERDICT : ÉCART {faux}", 2: "VERDICT : non abouti"}[c])
    sys.exit(c)

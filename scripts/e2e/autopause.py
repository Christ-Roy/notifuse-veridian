#!/usr/bin/env python3
"""Essai rouge en staging (fiche 118) : une séquence commerciale au-delà de 5 % de non-remises se met en pause seule.

Espace jetable apessai… (hors de la porte de vérification, fiche 117), profil SMTP sur le puits local de l'allocation
staging (127.0.0.1:1025, aucun mail dehors). Deux séquences live :
  témoin  : 25 premiers envois, 1 rejet définitif (4 %)   → 10 nouveaux contacts PARTENT
  coupée  : 25 premiers envois, 3 rejets définitifs (12 %) → la séquence passe en pause seule, les 10 nouveaux attendent
            (automation_paused dans queue.explain et le journal des décisions)
Puis la séquence coupée est relancée : le compte repart de la coupure, les 10 en attente partent.
Espace HORS PORTÉE (apclient…, non couvert par VERIDIAN_AUTOPAUSE_WORKSPACES=apessai* du staging) : une séquence au même
taux (3 rejets sur 25, 12 %) n'est PAS arrêtée, ses 10 nouveaux partent (décision de l'infra du 25/12 : un espace de
client n'est jamais mis en pause par l'arrêt automatique sans Robert).

Les rejets sont écrits dans message_history de la base de l'espace jetable (staging), comme les écrit la chaîne des
rebonds (bounced_at + HardBounce ; « Relay access denied » rangé en PolicyBounce, cas d'avant le correctif) : le staging
n'a ni relais ni boîte de retour. Ce qui est éprouvé est la coupure, sur le vrai worker.

Sortie : 0 tient · 1 une case est fausse · 2 non abouti.   Usage : autopause.py [--keep]"""
import argparse, json, os, subprocess, sys, time, uuid

import base_espace  # même dossier

ap = argparse.ArgumentParser()
ap.add_argument("--keep", action="store_true")
a = ap.parse_args()
STAMP = str(int(time.time()))[-7:]
WS = f"apessai{STAMP}"
PROPRIETAIRE = None  # une autre épreuve peut choisir à qui l'espace appartient
WS_CLIENT = f"apclient{STAMP}"  # hors de la portée du staging (apessai*) : un espace « client »
SPACES = {}  # espace -> api_key
KUBECTL = os.path.expanduser("~/.local/opt/k8s/kubectl")
KENV = {**os.environ, "KUBECONFIG": os.path.expanduser("~/.kube/veridian.yaml")}
RESULT = []


CLASSES = ("apple_icloud bouygues corporate corporate_selfhost free freemail_fr gandi google hostinger infomaniak ionos laposte "
           "lws microsoft orange other_hoster ovh proton scaleway security_gateway sfr_altice unclassified website_builder yahoo_aol zoho").split()


class NonAbouti(Exception):
    pass


def log(m):
    print(f"[ap] {m}", file=sys.stderr, flush=True)


KEY = None  # api_key de l'espace jetable, rendue par le provisionnement (le staging refuse le jeton du Hub de prod)


def cli(*args, check=True):
    p = subprocess.run(["notifuse-admin", "--env", "staging", *args], capture_output=True, text=True, timeout=180)
    if check and p.returncode != 0:
        raise NonAbouti(f"{' '.join(args[:3])} : {p.stdout[-300:]} {p.stderr[-300:]}")
    try:
        return json.loads(p.stdout)
    except ValueError:
        return {"_texte": p.stdout + p.stderr, "_rc": p.returncode}


BASE = "https://notifuse.staging.veridian.site"


def api(method, res, body=None, **params):
    """API du staging en direct, avec la clé de l'espace jetable (le CLI admin y présenterait le jeton du Hub de prod)."""
    import urllib.error, urllib.parse, urllib.request
    url = BASE + res + ("?" + urllib.parse.urlencode(params) if params else "")
    data = json.dumps(body).encode() if body is not None else None
    for essai in range(4):
        req = urllib.request.Request(url, data=data, method=method,
                                     headers={"Authorization": "Bearer " + KEY, "Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=60) as r:
                txt = r.read().decode() or "{}"
                return json.loads(txt)
        except urllib.error.HTTPError as e:
            corps = e.read().decode(errors="replace")[:300]
            if e.code in (502, 503, 504) and essai < 3:  # staging qui se réveille
                time.sleep(8)
                continue
            raise NonAbouti(f"{method} {res} : HTTP {e.code} {corps}")
        except urllib.error.URLError as e:
            if essai < 3:
                time.sleep(8)
                continue
            raise NonAbouti(f"{method} {res} : {e}")


def sql(q):
    """Base de l'espace JETABLE du staging, seulement."""
    assert WS.startswith(("apessai", "apclient"))
    # Les requêtes de l'essai sont idempotentes (UPDATE ciblés, SELECT) : une coupure du flux kubectl exec se rejoue
    # (25/12 : « connection reset by peer » vers l'API k3s a coupé un essai après ses 25 envois).
    for essai in range(3):
        p = base_espace.psql(WS, q)
        if p.returncode == 0:
            return p.stdout.strip()
        if not any(m in p.stderr for m in ("connection reset", "error reading from error stream", "i/o timeout")):
            break
        time.sleep(5 * (essai + 1))
    raise NonAbouti(f"psql : {p.stderr.strip()[-300:]}")


def case(name, cond, detail):
    RESULT.append(bool(cond))
    print(("OK    " if cond else "ÉCHEC ") + name + " : " + str(detail), flush=True)


def wait(cond, seconds, every=10):
    end = time.time() + seconds
    while time.time() < end:
        v = cond()
        if v:
            return v
        time.sleep(every)
    return cond()


def inws(ws, f, *args, **kw):
    """f joué dans l'espace ws (api et sql visent WS et KEY)."""
    global WS, KEY
    old = (WS, KEY)
    WS, KEY = ws, SPACES.get(ws)
    try:
        return f(*args, **kw)
    finally:
        WS, KEY = old


def mails(seq, lot, n):
    return [f"ap-{seq}-{lot}{i}-{STAMP}@example.com" for i in range(n)]


def sent_count(seq):
    return int(sql(f"SELECT count(*) FROM message_history WHERE automation_id = '{seq}' AND sent_at IS NOT NULL") or 0)


def status(seq):
    return (api("GET", "/api/automations.get", workspace_id=WS, automation_id=seq).get("automation") or {}).get("status")


def prepare():
    owner = PROPRIETAIRE or f"ap-{STAMP}@e2e.veridian.site"
    global KEY
    r = cli("provision", WS, "--email", owner, "--owner-hub-user-id", str(uuid.uuid5(uuid.NAMESPACE_URL, owner)))
    KEY = r.get("api_key") or (r.get("data") or {}).get("api_key")
    if not KEY:
        raise NonAbouti(f"provision sans api_key : {sorted(r)}")
    integ = api("POST", "/api/workspaces.createIntegration", {"workspace_id": WS, "name": "puits", "type": "email", "provider": {
        "kind": "smtp", "smtp": {"host": "127.0.0.1", "port": 1025, "use_tls": False}, "rate_limit_per_minute": 600,
        # Débit de classe levé : 50 envois vers example.com tenaient 25 min au débit par défaut de la classe (25/12,
        # 42 entrées en class_rate à l'échéance de l'essai). L'essai mesure l'arrêt automatique, pas le rythme.
        "veridian_provider_class_rates": {c: 600 for c in CLASSES},
        "veridian_provider_class_daily_cap": {c: 10000 for c in CLASSES},
        "senders": [{"id": "s1", "email": f"ap-bot-{STAMP}@agences-veridian.fr", "name": "Bot", "is_default": True}]}})["integration_id"]
    w = api("GET", "/api/workspaces.get", id=WS)["workspace"]
    hosts = {((i.get("email_provider") or {}).get("smtp") or {}).get("host") for i in w.get("integrations") or []}
    # Sans fenêtre, l'étalement (fiche 100) ne gouverne pas : l'essai mesure sa porte, pas le rythme d'un profil neuf
    # (le 25/12, une fenêtre 0-24 faisait attendre 336 min entre deux envois et l'essai concluait à tort).
    fen = [(i.get("email_provider") or {}).get("veridian_sending_window") for i in w.get("integrations") or []]
    if any(fen) or (w.get("settings") or {}).get("veridian_sending_window"):
        raise NonAbouti(f"une fenêtre d'envoi s'applique ({fen}) : l'étalement retiendrait les envois")
    if hosts != {"127.0.0.1"}:
        raise NonAbouti(f"un profil ne vise pas le puits local ({hosts}) : rien n'est envoyé")
    cli("integrations:verify", WS, "--id", integ, "--to", "essai@example.com")
    api("POST", "/api/veridian/emailProfiles.setUsage", {"workspace_id": WS, "integration_id": integ, "usage": "commercial", "always_open": True})
    tree = {"id": "root", "type": "mjml", "attributes": {"version": "4.0.0"}, "children": [{"id": "b", "type": "mj-body", "children": [
        {"id": "s", "type": "mj-section", "children": [{"id": "c", "type": "mj-column", "children": [{"id": "t", "type": "mj-text", "content": "Essai fiche 118"}]}]}]}]}
    api("POST", "/api/templates.create", {"workspace_id": WS, "id": "tpl", "name": "tpl", "channel": "email", "category": "marketing",
                                          "email": {"sender_id": "s1", "subject": "Essai arrêt automatique", "visual_editor_tree": tree}})
    for seq in ("temoin", "coupee"):
        api("POST", "/api/lists.create", {"workspace_id": WS, "id": seq, "name": seq, "is_double_optin": False, "is_public": False})
        api("POST", "/api/automations.create", {"workspace_id": WS, "automation": {
            "id": seq, "workspace_id": WS, "name": seq, "status": "draft", "list_id": seq, "root_node_id": "t",
            "trigger": {"event_kind": "list.subscribed", "list_id": seq, "frequency": "once"},
            "nodes": [{"id": "t", "automation_id": seq, "type": "trigger", "config": {}, "next_node_id": "e"},
                      {"id": "e", "automation_id": seq, "type": "email", "config": {"template_id": "tpl"}}]}})
        api("POST", "/api/automations.activate", {"workspace_id": WS, "automation_id": seq})


def enroll(seq, emails):
    api("POST", "/api/contacts.import", {"workspace_id": WS, "subscribe_to_lists": [seq], "contacts": [{"email": e} for e in emails]})


def reject(emails, relay=False):
    """Rejets définitifs, écrits comme la chaîne des rebonds les écrit."""
    lst = ",".join("'" + e + "'" for e in emails)
    if relay:
        sql(f"UPDATE message_history SET bounce_type = 'PolicyBounce', status_info = 'Bounce 5.7.1 smtp; 554 5.7.1 <x>: Relay access' WHERE contact_email IN ({lst})")
    else:
        sql(f"UPDATE message_history SET bounced_at = now(), bounce_type = 'HardBounce', status_info = 'Bounce 5.1.1 smtp; 550 5.1.1 User unknown' WHERE contact_email IN ({lst})")


# Le planificateur des automations traite 3 contacts par passe de 40 s (mesuré le 25/12 en staging) : 50 contacts
# demandent une douzaine de minutes, d'où des attentes de 30 min.
def prepare_client():
    global KEY
    inws(WS_CLIENT, prepare_and_keep)


def prepare_and_keep():
    prepare()
    SPACES[WS] = KEY


def run():
    prepare()
    SPACES[WS] = KEY
    prepare_client()
    for seq in ("temoin", "coupee"):
        enroll(seq, mails(seq, "a", 25))
    inws(WS_CLIENT, enroll, "coupee", mails("client", "a", 25))
    n = wait(lambda: (lambda t, c, h: (t, c) if t >= 25 and c >= 25 and h >= 25 else None)(
        sent_count("temoin"), sent_count("coupee"), inws(WS_CLIENT, sent_count, "coupee")), 1800)
    if not n:
        ex = api("GET", "/api/veridian/queue.explain", workspace_id=WS, group_by="reason")
        why = [(g.get("reason"), g.get("count"), (g.get("detail") or g.get("sample_detail") or "")[:90]) for g in ex.get("groups") or []]
        raise NonAbouti(f"les 25 premiers envois ne sont pas partis : témoin {sent_count('temoin')}, coupée {sent_count('coupee')}, "
                        f"hors portée {inws(WS_CLIENT, sent_count, 'coupee')} ; file : {why}")
    log("25 + 25 premiers envois partis ; rejets écrits : témoin 1, coupée 3 (dont 1 « Relay access » rangé en politique)")
    reject(mails("temoin", "a", 1))
    reject(mails("coupee", "a", 2))
    reject(mails("coupee", "a", 3)[2:], relay=True)
    inws(WS_CLIENT, reject, mails("client", "a", 2))
    inws(WS_CLIENT, reject, mails("client", "a", 3)[2:], relay=True)
    time.sleep(70)  # une séquence saine est relue au plus une fois par minute
    for seq in ("temoin", "coupee"):
        enroll(seq, mails(seq, "b", 10))
    inws(WS_CLIENT, enroll, "coupee", mails("client", "b", 10))

    t = wait(lambda: (lambda x: x if x >= 35 else None)(sent_count("temoin")), 1800) or sent_count("temoin")
    case("témoin (4 %) : les 10 nouveaux partent, la séquence reste live", t >= 35 and status("temoin") == "live", f"{t} envois, {status('temoin')}")
    st = wait(lambda: (lambda s: s if s == "paused" else None)(status("coupee")), 300) or status("coupee")
    c = sent_count("coupee")
    case("coupée (12 %) : la séquence passe en pause seule", st == "paused", st)
    case("coupée : aucun des 10 nouveaux ne part", c == 25, f"{c} envois")
    ex = api("GET", "/api/veridian/queue.explain", workspace_id=WS, group_by="automation,reason")
    groups = [(g.get("automation_id"), g.get("reason"), g.get("count") or 0) for g in ex.get("groups") or []]
    paused = sum(n for a, r, n in groups if a == "coupee" and r == "automation_paused")
    other = sum(n for a, r, n in groups if a == "coupee" and r != "automation_paused")
    # Une séquence en pause n'avance plus ses contacts : ceux que le planificateur n'avait pas encore passés
    # restent au déclencheur, hors de la file. Les 10 sont retenus, en file (automation_paused) ou au déclencheur.
    at_trigger = int(sql("SELECT count(*) FROM contact_automations WHERE automation_id = 'coupee' AND status = 'active' AND current_node_id = 't'") or 0)
    case("queue.explain montre la file en automation_paused, les 10 retenus", paused >= 1 and other == 0 and paused + at_trigger == 10,
         f"file {groups}, au déclencheur {at_trigger}")
    dec = api("GET", "/api/veridian/decisions.list", workspace_id=WS, reason="automation_paused", limit=20).get("decisions") or []
    case("le journal des décisions porte le détail", any("3 non-remises définitives sur 25 envois" in (d.get("detail") or "") for d in dec),
         [d.get("detail") for d in dec[:2]])
    cut = sql("SELECT envois || '/' || rejets FROM veridian_automation_autopause WHERE automation_id = 'coupee'")
    case("la coupure est écrite (25 envois, 3 rejets)", cut == "25/3", cut)

    h = wait(lambda: (lambda x: x if x >= 35 else None)(inws(WS_CLIENT, sent_count, "coupee")), 1800) or inws(WS_CLIENT, sent_count, "coupee")
    case("hors portée (12 %) : la séquence d'un espace non couvert reste live, ses 10 nouveaux partent",
         h >= 35 and inws(WS_CLIENT, status, "coupee") == "live", f"{h} envois, {inws(WS_CLIENT, status, 'coupee')}")
    cut2 = inws(WS_CLIENT, sql, "SELECT count(*) FROM veridian_automation_autopause")
    case("hors portée : aucune coupure écrite", cut2 == "0", cut2)

    api("POST", "/api/automations.activate", {"workspace_id": WS, "automation_id": "coupee"})
    log("séquence coupée relancée par l'opérateur ; le compte repart de la coupure")
    c = wait(lambda: (lambda x: x if x >= 35 else None)(sent_count("coupee")), 1800) or sent_count("coupee")
    case("relancée : réarmée, les 10 en attente partent", c >= 35 and status("coupee") == "live", f"{c} envois, {status('coupee')}")


def main():
    log(f"espaces {WS} (couvert) et {WS_CLIENT} (hors portée), staging {cli('version').get('git_sha')}")
    try:
        run()
    finally:
        if not a.keep:
            log(f"espaces effacés : {str(cli('wipe', '--ids', WS + ',' + WS_CLIENT, check=False))[:160]}")
    return 0 if RESULT and all(RESULT) else 1


if __name__ == "__main__":
    try:
        sys.exit(main())
    except NonAbouti as e:
        print(f"NON ABOUTI : {e}", file=sys.stderr)
        sys.exit(2)

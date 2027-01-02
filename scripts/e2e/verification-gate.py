#!/usr/bin/env python3
"""Essai rouge en staging (fiche 117) : un premier contact commercial sans verdict de vérification admis RESTE en file.

Espace jetable vgessai…, profil SMTP branché sur le puits local de l'allocation staging (127.0.0.1:1025, aucun mail dehors),
une séquence live (trigger list.subscribed → un e-mail). Quatre contacts @example.com entrent dans la séquence :
  A sans verdict             → reste en file, raison verification_missing
  B verdict frais confirmé   → part (témoin : la porte ne bloque pas tout)
  C verdict de 40 jours      → reste en file, raison verification_missing (la vue d'envoi ne garde que 30 jours)
  D « inexistante » confirmé → reste en file, raison verification_refused
Puis A reçoit un verdict frais, la file de la séquence est recalculée : A part (le même contact passe dès qu'il est vérifié).

Les verdicts d'essai sont écrits dans la TABLE D'ESSAI ODH (odh.address_verifications_essais, source_unit = notifuse-essai-<espace>)
par le compte adresses_essais_rw, jamais dans la vraie table. Notifuse staging les lit avec son vrai compte (adresses_ro)
dans la vue d'essai odh.address_verifications_envoi_30j_essais, même règle que la vue de prod (dernier verdict confirmé de
moins de 30 jours par adresse, 25/12/2026). Ils sont effacés à la fin (ALTER DELETE, synchrone), avec l'espace.

Sortie : 0 la porte tient · 1 une case est fausse · 2 non abouti (rien n'est affirmé).
Usage : verification-gate.py [--keep]     Dépend de notifuse-admin (env staging) et de kubectl (ClickHouse ODH)."""
import argparse, json, os, re, subprocess, sys, time, uuid

ap = argparse.ArgumentParser()
ap.add_argument("--keep", action="store_true")
a = ap.parse_args()
STAMP = str(int(time.time()))[-7:]
WS = f"vgessai{STAMP}"
UNIT = f"notifuse-essai-{WS}"
KUBECTL = os.path.expanduser("~/.local/opt/k8s/kubectl")
KENV = {**os.environ, "KUBECONFIG": os.path.expanduser("~/.kube/veridian.yaml")}
MAIL = {k: f"vg-{k}-{STAMP}@example.com" for k in ("a", "b", "c", "d")}
CACHE_TTL = 5 * 60  # durée de vie d'un verdict lu par Notifuse (verifgate.Checker.TTL)


class NonAbouti(Exception):
    pass


def log(m):
    print(f"[vg] {m}", file=sys.stderr, flush=True)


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


# Verdicts d'essai (infra et ODH, 25/12/2026) : écrits dans la TABLE D'ESSAI par le compte adresses_essais_rw (INSERT,
# ALTER DELETE et SELECT sur cette seule table), lus par Notifuse staging dans la VUE D'ESSAI. Plus jamais la vraie
# table odh.address_verifications avec le compte odh du pod : un effacement d'essai pouvait y toucher de vrais verdicts.
ESSAIS_TABLE = "odh.address_verifications_essais"
ESSAIS_VUE = "odh.address_verifications_envoi_30j_essais"
ESSAIS_ENV = os.path.expanduser("~/credentials/odh-adresses-essais-rw.env")
_TABLES_RX = re.compile(r"\bodh\.[a-z0-9_]+")


def garde(sql):
    """Refuse tout SQL qui vise une autre table que la table d'essai (vraie table, vue de prod, autre table)."""
    vues = set(_TABLES_RX.findall(sql))
    if vues != {ESSAIS_TABLE}:
        raise AssertionError(f"SQL d'essai hors de la table d'essai : {sorted(vues)}")
    return sql


def _compte_essais():
    """Le compte d'essai, lu dans le coffre par le shell : aucune valeur affichée ni passée en argument."""
    p = subprocess.run(["bash", "-c", 'set -a; . "$1" >/dev/null 2>&1; set +a; '
                        'printf "%s\\0%s\\0%s" "$ODH_CLICKHOUSE_URL" "$ODH_CLICKHOUSE_USER" "$ODH_CLICKHOUSE_PASSWORD"',
                        "_", ESSAIS_ENV], capture_output=True, text=True, timeout=10)
    url, user, pw = (p.stdout.split("\0") + ["", "", ""])[:3]
    if not (url and user and pw):
        raise NonAbouti(f"compte d'essai ClickHouse illisible ({ESSAIS_ENV})")
    if user != "adresses_essais_rw":
        raise NonAbouti(f"compte d'essai inattendu : {user}")
    return url.rstrip("/"), user, pw


def ch(sql):
    """SQL sur la table d'essai, en HTTP : utilisateur et clé en en-têtes (l'utilisateur dans l'adresse rend 516)."""
    import urllib.error, urllib.request
    url, user, pw = _compte_essais()
    req = urllib.request.Request(url + "/?mutations_sync=2", data=garde(sql).encode(), method="POST",
                                 headers={"X-ClickHouse-User": user, "X-ClickHouse-Key": pw})
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            return r.read().decode().strip()
    except urllib.error.HTTPError as e:
        raise NonAbouti(f"ClickHouse HTTP {e.code} : {e.read().decode(errors='replace')[:300]}")
    except urllib.error.URLError as e:
        raise NonAbouti(f"ClickHouse injoignable : {e}")


def verdict_row(email, verdict, confirmed, age_days):
    assert re.fullmatch(r"vg-[a-d]-\d{7}@example\.com", email)
    ch(f"INSERT INTO {ESSAIS_TABLE} (email, verdict, confirmed, checked_at, method, version, source_unit) VALUES "
       f"('{email}', '{verdict}', {confirmed}, now64(3) - INTERVAL {age_days} DAY, 'essai-fiche-117', 'essai', '{UNIT}')")


RESULT = []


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


def sent():
    d = api("GET", "/api/messages.list", workspace_id=WS, limit=50)
    return {m.get("contact_email") for m in d.get("messages") or [] if m.get("sent_at") and not m.get("failed_at")}


def reasons():
    """{adresse: raison d'attente} des entrées en file de la séquence (queue.entries)."""
    d = api("GET", "/api/veridian/queue.entries", workspace_id=WS, automation_id="seq", limit=50)
    return {e.get("contact_email"): e.get("reason") for e in d.get("entries") or []}


def explain_reasons():
    """{raison: nombre} vu par queue.explain (ce que lit un opérateur)."""
    d = api("GET", "/api/veridian/queue.explain", workspace_id=WS, group_by="reason")
    return {g.get("reason"): g.get("count") for g in d.get("groups") or [] if g.get("count")}


def prepare():
    owner = f"vg-{STAMP}@e2e.veridian.site"
    global KEY
    r = cli("provision", WS, "--email", owner, "--owner-hub-user-id", str(uuid.uuid5(uuid.NAMESPACE_URL, owner)))
    KEY = r.get("api_key") or (r.get("data") or {}).get("api_key")
    if not KEY:
        raise NonAbouti(f"provision sans api_key : {sorted(r)}")
    integ = api("POST", "/api/workspaces.createIntegration", {"workspace_id": WS, "name": "puits", "type": "email", "provider": {
        "kind": "smtp", "smtp": {"host": "127.0.0.1", "port": 1025, "use_tls": False}, "rate_limit_per_minute": 600,
        "senders": [{"id": "s1", "email": f"vg-bot-{STAMP}@agences-veridian.fr", "name": "Bot", "is_default": True}]}})["integration_id"]
    w = api("GET", "/api/workspaces.get", id=WS)["workspace"]
    hosts = {((i.get("email_provider") or {}).get("smtp") or {}).get("host") for i in w.get("integrations") or []}
    # Sans fenêtre, l'étalement (fiche 100) ne gouverne pas : l'essai mesure sa porte, pas le rythme d'un profil neuf
    # (le 25/12, une fenêtre 0-24 faisait attendre 336 min entre deux envois et l'essai concluait à tort).
    fen = [(i.get("email_provider") or {}).get("veridian_sending_window") for i in w.get("integrations") or []]
    if any(fen) or (w.get("settings") or {}).get("veridian_sending_window"):
        raise NonAbouti(f"une fenêtre d'envoi s'applique ({fen}) : l'étalement retiendrait les envois")
    if hosts != {"127.0.0.1"}:
        raise NonAbouti(f"un profil ne vise pas le puits local ({hosts}) : rien n'est envoyé")
    cli("integrations:verify", WS, "--id", integ, "--to", "essai@example.com")  # l'usage commercial exige un transport vérifié
    api("POST", "/api/veridian/emailProfiles.setUsage", {"workspace_id": WS, "integration_id": integ, "usage": "commercial", "always_open": True})
    api("POST", "/api/lists.create", {"workspace_id": WS, "id": "sequence", "name": "sequence", "is_double_optin": False, "is_public": False})
    tree = {"id": "root", "type": "mjml", "attributes": {"version": "4.0.0"}, "children": [{"id": "b", "type": "mj-body", "children": [
        {"id": "s", "type": "mj-section", "children": [{"id": "c", "type": "mj-column", "children": [{"id": "t", "type": "mj-text", "content": "Essai fiche 117"}]}]}]}]}
    api("POST", "/api/templates.create", {"workspace_id": WS, "id": "tpl", "name": "tpl", "channel": "email", "category": "marketing",
                                          "email": {"sender_id": "s1", "subject": "Essai porte de vérification", "visual_editor_tree": tree}})
    api("POST", "/api/automations.create", {"workspace_id": WS, "automation": {
        "id": "seq", "workspace_id": WS, "name": "seq", "status": "draft", "list_id": "sequence", "root_node_id": "t",
        "trigger": {"event_kind": "list.subscribed", "list_id": "sequence", "frequency": "once"},
        "nodes": [{"id": "t", "automation_id": "seq", "type": "trigger", "config": {}, "next_node_id": "e"},
                  {"id": "e", "automation_id": "seq", "type": "email", "config": {"template_id": "tpl"}}]}})
    api("POST", "/api/automations.activate", {"workspace_id": WS, "automation_id": "seq"})


def run():
    if ch(f"SELECT count() FROM {ESSAIS_TABLE} WHERE source_unit = '{UNIT}'") != "0":
        raise NonAbouti("verdicts d'essai déjà présents pour cet espace")
    prepare()
    verdict_row(MAIL["b"], "existe", 1, 0)
    verdict_row(MAIL["c"], "existe", 1, 40)
    verdict_row(MAIL["d"], "inexistante", 1, 0)
    r = api("POST", "/api/contacts.import", {"workspace_id": WS, "subscribe_to_lists": ["sequence"],
                                             "contacts": [{"email": e} for e in MAIL.values()]})
    log(f"import : {(r.get('report') or {}).get('state') or r}")

    want = {MAIL["a"]: "verification_missing", MAIL["c"]: "verification_missing", MAIL["d"]: "verification_refused"}
    got = wait(lambda: (lambda s, q: (s, q) if MAIL["b"] in s and all(q.get(k) == v for k, v in want.items()) else None)(sent(), reasons()), 600)
    s, q = got if got else (sent(), reasons())
    case("B, verdict frais confirmé : part", MAIL["b"] in s, sorted(s))
    for k, label in (("a", "A sans verdict"), ("c", "C verdict de 40 jours, hors de la vue"), ("d", "D inexistante")):
        case(f"{label} : reste en file ({want[MAIL[k]]})", MAIL[k] not in s and q.get(MAIL[k]) == want[MAIL[k]], q.get(MAIL[k]))
    ex = explain_reasons()
    case("queue.explain montre les raisons (2 sans verdict, 1 refusé)",
         ex.get("verification_missing") == 2 and ex.get("verification_refused") == 1, ex)
    dec = api("GET", "/api/veridian/decisions.list", workspace_id=WS, outcome="deferred", limit=50).get("decisions") or []
    case("le journal des décisions porte la raison", any(d.get("reason") == "verification_missing" and d.get("contact_email") == MAIL["a"] for d in dec),
         sorted({d.get("reason") for d in dec}))

    # Le même contact, dès qu'il a un verdict frais : la file est recalculée après la durée de vie du cache, A part.
    verdict_row(MAIL["a"], "existe", 1, 0)
    log(f"verdict frais posé pour A ; attente du cache ({CACHE_TTL + 30} s) puis recalcul de la file")
    time.sleep(CACHE_TTL + 30)
    rc = api("POST", "/api/veridian/queue.recompute", {"workspace_id": WS, "automation_id": "seq", "limit": 10})
    log(f"recalcul : {rc}")
    s = wait(lambda: (lambda x: x if MAIL["a"] in x else None)(sent()), 300) or sent()
    case("A, une fois vérifié : part", MAIL["a"] in s, {"envoyés": sorted(s), "raison de A": reasons().get(MAIL["a"]),
                                                          "décisions de A": [(d.get("outcome"), d.get("reason"), (d.get("detail") or "")[:80])
                                                                             for d in (api("GET", "/api/veridian/decisions.list", workspace_id=WS, limit=50).get("decisions") or [])
                                                                             if d.get("contact_email") == MAIL["a"]][:6]})
    q = reasons()
    case("C et D restent en file", MAIL["c"] not in s and MAIL["d"] not in s, {k: q.get(MAIL[k]) for k in ("c", "d")})


def main():
    sha = cli("version").get("git_sha") or cli("version").get("_texte", "")[:60]
    log(f"espace {WS}, staging {sha}")
    try:
        run()
    finally:
        ch(f"ALTER TABLE {ESSAIS_TABLE} DELETE WHERE source_unit = '{UNIT}'")
        reste = ch(f"SELECT count() FROM {ESSAIS_TABLE} WHERE source_unit = '{UNIT}'")
        log(f"verdicts d'essai restants : {reste}")
        if not a.keep:
            r = cli("wipe", "--ids", WS, check=False)
            log(f"espace effacé : {str(r)[:120]}")
    return 0 if RESULT and all(RESULT) else 1


if __name__ == "__main__":
    try:
        sys.exit(main())
    except NonAbouti as e:
        print(f"NON ABOUTI : {e}", file=sys.stderr)
        sys.exit(2)

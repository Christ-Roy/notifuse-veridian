#!/usr/bin/env python3
"""« Ne m'écrivez plus » et « plus tard », de bout en bout, en PRÉPRODUCTION seulement (fiches 131 et 132).

Une séquence à deux mails part vers A, B, C. Les relances sont tenues en file (la boîte d'envoi du puits refuse son mot de passe, fiche 123),
A répond « merci de ne plus m'écrire », B « rappelez-moi en mars », C se tait. Puis on relâche : C reçoit son second mail (le témoin), A et B non.
Ensuite : campagne, nouvelle séquence, mail à la main, liste « À recontacter », date posée, levée, annulation de l'opposition.

Réel : API, séquenceur, worker d'envoi, SMTP vers le puits, dialogue SMTP du récepteur de courrier, rangement, détection.
SIMULÉ, un seul maillon : le trajet réseau jusqu'au port 25 public (DNS MX et frontal). Les réponses entrent par le port 2525 du pod
(kubectl port-forward), avec l'In-Reply-To lu dans le mail réellement reçu par le puits.
Aucun mail ne sort : le seul profil pointe 127.0.0.1:1025, relu avant chaque envoi. Espace jetable oppo…, effacé à la fin.

Sortie : 0 tout tient · 1 un défaut · 2 non abouti (dont « détection éteinte »).
Usage : opposition.py [--keep] [--sans-detection]
  --sans-detection : joue tout ce qui ne dépend pas de la détection même si elle est éteinte (les cases d'opposition restent NON ABOUTI)."""
import argparse, datetime, json, os, re, signal, smtplib, subprocess, sys, time, urllib.error, urllib.parse, urllib.request, uuid
from email.message import EmailMessage
from email.utils import formatdate, make_msgid

ICI = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, ICI)
from hub_session import CompteTest  # noqa: E402

BASE = "https://notifuse.staging.veridian.site"
HUB = "https://hub.staging.veridian.site"
NS = "notifuse-staging"
APP = "deploy/notifuse-staging-notifuse"
SINK = "notifuse-smtp-sink"
KUBECTL = os.path.expanduser("~/.local/opt/k8s/kubectl")
KENV = {**os.environ, "KUBECONFIG": os.path.expanduser("~/.kube/veridian.yaml")}
PORT_PUITS, PORT_MX = 1025, 2525
DOMAINE_BOITE = "boites-test.veridian.site"  # VERIDIAN_MX_DOMAINS de la préproduction
CLASSES = ("apple_icloud bouygues corporate corporate_selfhost free freemail_fr gandi google hostinger infomaniak ionos laposte "
           "lws microsoft orange other_hoster ovh proton scaleway security_gateway sfr_altice unclassified website_builder yahoo_aol zoho").split()

STAMP = str(int(time.time()))[-7:]
WS = f"oppo{STAMP}"
LOGIN = f"oppo-{STAMP}"
BOITE = f"oppo-bot-{STAMP}@{DOMAINE_BOITE}"
A, B, C, D, E, F = (f"oppo-{x}-{STAMP}@example.com" for x in "abcdef")
PHRASE_A = "Bonjour, merci de ne plus m'écrire."
PHRASE_B = "Pas maintenant, rappelez-moi en mars."
KEY = None
ESPACE_CREE = False
RESULT = []  # (état, nom, détail)


class NonAbouti(Exception):
    pass


def log(m):
    print(f"[oppo] {time.strftime('%H:%M:%S')} {m}", file=sys.stderr, flush=True)


def note(etat, nom, detail=""):
    RESULT.append((etat, nom, detail))
    print(f"{etat:10} {nom} : {detail}", flush=True)


def case(nom, ok, detail=""):
    note("OK" if ok else "ÉCHEC", nom, detail)


def non_abouti(nom, detail=""):
    note("NON ABOUTI", nom, detail)


# ---------- accès ----------

def kube(*args, check=True, timeout=60):
    p = subprocess.run([KUBECTL, "-n", NS, *args], capture_output=True, text=True, errors="replace", timeout=timeout, env=KENV)
    if check and p.returncode != 0:
        raise NonAbouti(f"kubectl {' '.join(args[:3])} : {p.stderr.strip()[-200:]}")
    return p.stdout


def cli(*args, check=True):
    p = subprocess.run(["notifuse-admin", "--env", "staging", *args], capture_output=True, text=True, timeout=180)
    if check and p.returncode != 0:
        raise NonAbouti(f"{' '.join(args[:2])} : {p.stdout[-200:]} {p.stderr[-200:]}")
    try:
        return json.loads(p.stdout)
    except ValueError:
        return {"_texte": (p.stdout + p.stderr)[-300:], "_rc": p.returncode}


def http(method, route, body=None, params=None, jeton=None):
    """(code, JSON). Rejoue les 502/503/504 (préproduction qui se réveille) sur les LECTURES seulement : une écriture n'est jamais rejouée à l'aveugle."""
    url = BASE + route + ("?" + urllib.parse.urlencode(params) if params else "")
    data = json.dumps(body).encode() if body is not None else None
    for essai in range(5):
        req = urllib.request.Request(url, data=data, method=method,
                                     headers={"Authorization": "Bearer " + (jeton or KEY), "Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=90) as r:
                code, txt = r.status, r.read().decode()
        except urllib.error.HTTPError as e:
            code, txt = e.code, e.read().decode(errors="replace")
        except (urllib.error.URLError, OSError) as e:
            code, txt = 0, str(e)
        if method == "GET" and code in (0, 502, 503, 504) and essai < 4:
            time.sleep(8)
            continue
        try:
            val = json.loads(txt or "{}")
        except ValueError:
            val = {"_texte": txt[:300]}
        return code, val


def api(method, route, body=None, **params):
    code, val = http(method, route, body=body, params=params or None)
    if code not in (200, 201, 202):
        raise NonAbouti(f"{method} {route} : HTTP {code} {json.dumps(val, ensure_ascii=False)[:250]}")
    return val


def attendre(cond, secondes, pas=8):
    fin = time.time() + secondes
    while True:
        v = cond()
        if v or time.time() >= fin:
            return v
        time.sleep(pas)


def patienter(secondes):
    """Attend en tenant la préproduction éveillée (elle s'endort sans visite)."""
    fin = time.time() + secondes
    while time.time() < fin:
        http("GET", "/api/workspaces.get", params={"id": WS})
        time.sleep(min(30, max(0, fin - time.time())))


# ---------- préconditions ----------

def etat_detection():
    """(allumée, explication). Aucune route ne dit si la détection tourne : on lit le manifeste DÉPLOYÉ (valeurs non secrètes, pas
    l'environnement d'un conteneur), avec un témoin positif (DEPLOY_ENV) pour qu'une lecture vide ne passe pas pour « éteinte »."""
    d = json.loads(kube("get", APP, "-o", "json"))
    voulu, st = d["spec"].get("replicas") or 0, d.get("status") or {}
    env = {e["name"]: e.get("value") for e in d["spec"]["template"]["spec"]["containers"][0].get("env") or [] if "value" in e}
    if env.get("DEPLOY_ENV") != "staging":
        raise NonAbouti(f"manifeste illisible ou pas la préproduction (DEPLOY_ENV={env.get('DEPLOY_ENV')!r})")
    if voulu and (st.get("updatedReplicas") != voulu or st.get("readyReplicas") != voulu or st.get("replicas") != voulu):
        raise NonAbouti("un déploiement est en cours : rejouer quand il est fini")
    mode, espaces, depuis = (env.get(k) or "" for k in ("VERIDIAN_OPPOSITION", "VERIDIAN_OPPOSITION_WORKSPACES", "VERIDIAN_OPPOSITION_DEPUIS"))
    couvert = any(x == "*" or x == WS or (x.endswith("*") and WS.startswith(x[:-1])) for x in (s.strip() for s in espaces.split(",")) if x)
    ouvert = bool(depuis) and depuis[:10] <= datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%d")
    return mode.strip().lower() == "on" and couvert and ouvert, f"VERIDIAN_OPPOSITION={mode!r}, espaces={espaces!r}, depuis={depuis!r}"


def profils_au_puits():
    ws = api("GET", "/api/workspaces.get", id=WS)["workspace"]
    vus = {(((i.get("email_provider") or {}).get("smtp") or {}).get("host"), ((i.get("email_provider") or {}).get("smtp") or {}).get("port"))
           for i in ws.get("integrations") or [] if i.get("type") == "email"}
    if vus != {("127.0.0.1", PORT_PUITS)}:
        raise NonAbouti(f"un profil ne vise pas le puits ({vus}) : rien n'est envoyé")


# ---------- le puits et le récepteur ----------

def puits(commande):
    kube("exec", APP, "-c", SINK, "--", "sh", "-c", commande)


def refuser():
    puits(f"mkdir -p /tmp/refus && touch /tmp/refus/{LOGIN}")


def accepter(check=True):
    kube("exec", APP, "-c", SINK, "--", "rm", "-f", f"/tmp/refus/{LOGIN}", check=check)


def mails_du_puits(destinataire):
    blocs = kube("logs", APP, "-c", SINK, "--since=60m", timeout=90).split("---------- MESSAGE FOLLOWS ----------")
    return [b for b in blocs if f"RCPT TO:<{destinataire}>" in b]


def message_id_recu(destinataire):
    for b in mails_du_puits(destinataire):
        m = re.search(r"(?im)^Message-ID:\s*(<[^>\s]+>)", b)
        if m:
            return m.group(1)
    return None


class PortCourrier:
    """Le port 2525 du pod, ramené sur le bastion."""

    def __enter__(self):
        self.p = subprocess.Popen([KUBECTL, "-n", NS, "port-forward", APP, f":{PORT_MX}"], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                  text=True, env=KENV)
        signal.signal(signal.SIGALRM, lambda *_: self.p.kill())
        signal.alarm(30)
        ligne = self.p.stdout.readline()
        signal.alarm(0)
        m = re.search(r"127\.0\.0\.1:(\d+)", ligne or "")
        if not m:
            self.p.kill()
            raise NonAbouti("port-forward vers le récepteur de courrier : pas ouvert")
        return int(m.group(1))

    def __exit__(self, *a):
        self.p.kill()
        self.p.wait(timeout=10)


def repondre(port, de, texte, mid):
    m = EmailMessage()
    m["From"], m["To"], m["Subject"] = de, BOITE, "Re: essai opposition, premier mail"
    m["Date"], m["Message-ID"] = formatdate(localtime=False), make_msgid(domain="example.com")
    m["In-Reply-To"] = m["References"] = mid
    m.set_content(f"{texte}\n\nLe {time.strftime('%d/%m/%Y')}, {BOITE} a écrit :\n> Premier mail de l'essai.\n> Se désinscrire\n")
    try:
        with smtplib.SMTP("127.0.0.1", port, local_hostname="essai.example.com", timeout=60) as s:
            s.send_message(m, from_addr=de, to_addrs=[BOITE])
    except (smtplib.SMTPException, OSError) as e:
        raise NonAbouti(f"le récepteur a refusé la réponse de {de} : {str(e)[:200]}")


# ---------- lectures ----------

def envois(contact=None, template=None, broadcast=None):
    """Envois PARTIS du journal des messages."""
    p = {"workspace_id": WS, "limit": 100}
    if broadcast:
        p["broadcast_id"] = broadcast
    ms = api("GET", "/api/messages.list", **p).get("messages") or []
    return [m for m in ms if m.get("sent_at") and not m.get("failed_at") and (not contact or m.get("contact_email") == contact)
            and (not template or m.get("template_id") == template)]


def parti(contact, template):
    return bool(envois(contact, template))


def decisions(contact, raison=None):
    ds = api("GET", "/api/veridian/decisions.list", workspace_id=WS, limit=100).get("decisions") or []
    return [d for d in ds if d.get("contact_email") == contact and (not raison or d.get("reason") == raison)]


def motifs(contact):
    return sorted({f"{d.get('outcome')}/{d.get('reason')}" for d in decisions(contact) if d.get("reason")})


def file_par_raison():
    return {g.get("reason"): g.get("count") or 0 for g in api("GET", "/api/veridian/queue.explain", workspace_id=WS, group_by="reason").get("groups") or []}


def passage(seq, contact):
    d = api("GET", "/api/automations.enrollments", workspace_id=WS, automation_id=seq)
    lignes = d.get("enrollments") or d.get("items") or d.get("contacts") or []
    return next(((x.get("status"), x.get("exit_reason")) for x in lignes if (x.get("contact_email") or x.get("email")) == contact), None)


def entrant(contact):
    ms = api("GET", "/api/veridian/mail.messages.list", workspace_id=WS, direction="in", contact_email=contact, limit=20).get("messages") or []
    return ms[0] if ms else None


def opposition(contact, jeton=None):
    code, d = http("GET", "/api/veridian/contacts.opposition", params={"workspace_id": WS, "email": contact}, jeton=jeton)
    if code != 200 or "opposition" not in d:
        raise NonAbouti(f"contacts.opposition : HTTP {code} {str(d)[:150]}")
    return d["opposition"]


def inscrire(seq, *emails):
    r = api("POST", "/api/automations.enroll", {"workspace_id": WS, "automation_id": seq, "contact_emails": list(emails)})
    return {x.get("email"): x.get("status") for x in r.get("results") or []}


# ---------- préparation ----------

def modele(tid, objet):
    tree = {"id": "root", "type": "mjml", "attributes": {"version": "4.0.0"}, "children": [{"id": "b", "type": "mj-body", "children": [
        {"id": "s", "type": "mj-section", "children": [{"id": "c", "type": "mj-column", "children": [
            {"id": "t", "type": "mj-text", "content": f"Essai opposition, {objet}."}]}]}]}]}
    api("POST", "/api/templates.create", {"workspace_id": WS, "id": tid, "name": tid, "channel": "email", "category": "marketing",
                                          "email": {"sender_id": "s1", "subject": f"Essai opposition, {objet}", "visual_editor_tree": tree}})


def liste(lid):
    api("POST", "/api/lists.create", {"workspace_id": WS, "id": lid, "name": lid, "is_double_optin": False, "is_public": False})


def importer(lid, *emails):
    r = api("POST", "/api/contacts.import", {"workspace_id": WS, "subscribe_to_lists": [lid], "contacts": [{"email": e} for e in emails]})
    if any(o.get("error") for o in r.get("operations") or []):
        raise NonAbouti(f"import dans {lid} : {json.dumps(r)[:200]}")


def sequence(sid, noeuds):
    """noeuds : [(id, type, config)], enchaînés dans l'ordre après le déclencheur."""
    tous = [("t", "trigger", {})] + noeuds
    nodes = [{"id": i, "automation_id": sid, "type": t, "config": c, **({"next_node_id": tous[n + 1][0]} if n + 1 < len(tous) else {})}
             for n, (i, t, c) in enumerate(tous)]
    api("POST", "/api/automations.create", {"workspace_id": WS, "automation": {
        "id": sid, "workspace_id": WS, "name": sid, "status": "draft", "list_id": sid, "root_node_id": "t",
        "trigger": {"event_kind": "list.subscribed", "list_id": sid, "frequency": "once"}, "nodes": nodes}})
    api("POST", "/api/automations.activate", {"workspace_id": WS, "automation_id": sid})


def reglage(mot_de_passe):
    return {"kind": "smtp", "smtp": {"host": "127.0.0.1", "port": PORT_PUITS, "use_tls": False, "username": LOGIN, "password": mot_de_passe},
            "rate_limit_per_minute": 600, "veridian_provider_class_rates": {c: 600 for c in CLASSES},
            "veridian_provider_class_daily_cap": {c: 10000 for c in CLASSES},
            "senders": [{"id": "s1", "email": BOITE, "name": "Essai", "is_default": True}]}


def preparer(compte):
    global KEY, ESPACE_CREE
    ESPACE_CREE = True
    r = cli("provision", WS, "--email", compte.email, "--owner-hub-user-id", compte.hub_user_id)
    KEY = r.get("api_key") or (r.get("data") or {}).get("api_key")
    if not KEY:
        raise NonAbouti(f"provision sans api_key : {sorted(r)} {str(r.get('_texte', ''))[:200]}")
    boite = api("POST", "/api/workspaces.createIntegration", {"workspace_id": WS, "name": "puits", "type": "email",
                                                              "provider": reglage("ancien")})["integration_id"]
    profils_au_puits()
    accepter()
    cli("integrations:verify", WS, "--id", boite, "--to", "essai@example.com")
    api("POST", "/api/veridian/emailProfiles.setUsage", {"workspace_id": WS, "integration_id": boite, "usage": "commercial", "always_open": True})
    for tid, objet in (("un", "premier mail"), ("deux", "second mail"), ("camp", "campagne"), ("neuve", "nouvelle sequence")):
        modele(tid, objet)
    code, d = http("GET", "/api/veridian/contacts.opposition", params={"workspace_id": WS, "email": A})
    if code != 200:
        raise NonAbouti(f"la route contacts.opposition n'est pas servie (HTTP {code}) : version trop ancienne")
    liste("suivi")
    sequence("suivi", [("j0", "email", {"template_id": "un"}), ("d", "delay", {"duration": 4, "unit": "minutes"}),
                       ("j1", "email", {"template_id": "deux"})])
    return boite


# ---------- le parcours ----------

def premiers_mails_et_reponses(boite):
    profils_au_puits()
    importer("suivi", A, B, C)
    if not attendre(lambda: len(envois(template="un")) >= 3, 900):
        raise NonAbouti(f"les 3 premiers mails ne sont pas partis : {len(envois(template='un'))} ; file {file_par_raison()}")
    case("1. A, B et C reçoivent le premier mail (historique des envois)", all(parti(x, "un") for x in (A, B, C)), f"{len(envois(template='un'))} envois")
    mids = attendre(lambda: (lambda a, b: (a, b) if a and b else None)(message_id_recu(A), message_id_recu(B)), 60, 5)
    if not mids:
        raise NonAbouti("Message-ID du premier mail introuvable dans le journal du puits")
    refuser()
    log("boîte refusée : les relances vont attendre en file")
    if envois(template="deux"):
        raise NonAbouti("une relance est déjà partie avant la retenue")
    if not attendre(lambda: file_par_raison().get("mailbox_auth_refused", 0) >= 3, 900):
        raise NonAbouti(f"les 3 relances ne sont pas retenues en file : {file_par_raison()}")
    case("1 bis. les 3 seconds mails attendent en file", True, str(file_par_raison()))
    avec = datetime.datetime.now(datetime.timezone.utc)
    with PortCourrier() as port:
        repondre(port, A, PHRASE_A, mids[0])
        repondre(port, B, PHRASE_B, mids[1])
    for qui, x in (("A", A), ("B", B)):
        m = attendre(lambda: entrant(x), 90, 5)
        case(f"2. la réponse de {qui} est rangée en réponse humaine", bool(m) and m.get("kind") == "reply_human", f"kind={(m or {}).get('kind')}")
        if not m or m.get("kind") != "reply_human":
            raise NonAbouti(f"sans réponse humaine rangée pour {qui}, la suite ne prouverait rien")
    return avec


def verifier_opposition(allumee, compte):
    if not allumee:
        non_abouti("3. A est opposée", "détection éteinte")
        non_abouti("3. B et C ne sont pas opposées", "détection éteinte : une absence ne prouve rien")
        return None
    o = attendre(lambda: opposition(A), 240, 10)
    vu = datetime.datetime.now(datetime.timezone.utc)
    case("3. A est opposée (contacts.opposition)", bool(o) and o.get("active") is True and o.get("motif") == "ne_plus_ecrire",
         json.dumps({k: (o or {}).get(k) for k in ("active", "motif", "opposed_at")}))
    if not o:
        return None
    case("3. une clé d'API ne voit pas la phrase", "phrase" not in o, f"champs {sorted(o)}")
    h = opposition(A, jeton=compte.session_mail(f"/console/workspace/{WS}")[0])
    case("3. le propriétaire lit la phrase écrite", "ne plus m'écrire" in (h or {}).get("phrase", "").replace("’", "'"), repr((h or {}).get("phrase")))
    patienter(75)  # un tour de plus du détecteur : les absences ci-dessous ont eu le temps d'arriver (A, reçue avant B, est déjà posée)
    case("4. B n'est pas opposée (plus tard n'est pas non)", opposition(B) is None, str(opposition(B)))
    case("3. C (muette) n'est pas opposée", opposition(C) is None, str(opposition(C)))
    return vu


def relacher(boite, opposee_vue):
    accepter()
    api("POST", "/api/workspaces.updateIntegration", {"workspace_id": WS, "integration_id": boite, "name": "puits", "provider": reglage("nouveau")})
    profils_au_puits()
    cli("integrations:verify", WS, "--id", boite, "--to", "essai@example.com")
    log("boîte rétablie : les relances repartent")
    if not attendre(lambda: parti(C, "deux"), 900):
        raise NonAbouti(f"témoin : le second mail de C n'est pas parti ; file {file_par_raison()}")
    case("3. témoin : C reçoit son second mail", True, "parti")
    attendre(lambda: not file_par_raison() and decisions(A) and decisions(B), 420)
    patienter(60)
    case("3. A ne reçoit pas son second mail", not parti(A, "deux"), f"{motifs(A)}, passage {passage('suivi', A)}")
    case("4. B (a répondu) ne reçoit pas son second mail", not parti(B, "deux"), f"{motifs(B)}, passage {passage('suivi', B)}")
    d = decisions(A, "contact_opposed")
    nom = "3. le second mail de A est écarté avec le motif d'opposition"
    if opposee_vue is None:
        non_abouti(nom, f"pas d'opposition posée ; motifs lus : {motifs(A)}")
    elif d:
        case(nom, True, f"contact_opposed, séquence {d[0].get('automation_id')}")
    else:
        avant = [x for x in decisions(A, "contact_replied") if datetime.datetime.fromisoformat(x["at"].replace("Z", "+00:00")) < opposee_vue]
        if avant:
            non_abouti(nom, "écarté comme « répondu » avant que l'opposition soit posée")
        else:
            case(nom, False, f"motifs lus : {motifs(A)}")


def autres_chemins(boite, opposee):
    profils_au_puits()
    # campagne
    liste("camp")
    importer("camp", A, C)
    d = api("POST", "/api/broadcasts.create", {"workspace_id": WS, "name": "camp", "audience": {"list": "camp", "exclude_unsubscribed": True},
            "test_settings": {"enabled": False, "sample_percentage": 100, "variations": [{"variation_name": "a", "template_id": "camp"}]},
            "metadata": {"veridian_provider_class_rates": {c: 600 for c in CLASSES}}})
    bid = (d.get("broadcast") or d)["id"]
    api("POST", "/api/broadcasts.schedule", {"workspace_id": WS, "id": bid, "send_now": True})
    if not attendre(lambda: envois(C, broadcast=bid), 600):
        non_abouti("3. campagne : A refusée", "témoin C pas parti")
    else:
        patienter(60)
        case("3. campagne : C la reçoit, A non", not envois(A, broadcast=bid), f"motifs de A : {motifs(A)}")
        # Pas de case sur le motif : une ligne de campagne écartée n'entre pas au journal des décisions (discardBroadcastEntry),
        # seul le journal du serveur le porte. Le motif d'opposition est prouvé sur la séquence.
    # nouvelle inscription à une séquence. Import AVANT l'activation : rien ne s'inscrit tout seul.
    liste("neuve")
    importer("neuve", A, B, C)
    sequence("neuve", [("e", "email", {"template_id": "neuve"})])
    profils_au_puits()
    st = inscrire("neuve", A, C)
    log(f"inscription dans la nouvelle séquence : {st}")
    if not attendre(lambda: parti(C, "neuve"), 600):
        non_abouti("3. nouvelle séquence : A refusée", f"témoin C pas parti, statuts {st}")
    else:
        patienter(90)
        case("3. nouvelle séquence : C reçoit, A non", not parti(A, "neuve"),
             f"statut rendu pour A = {st.get(A)}, passage {passage('neuve', A)}")
    # mail à la main : reste possible
    m = entrant(A)
    profils_au_puits()
    code, r = http("POST", "/api/veridian/mail.messages.reply", {"workspace_id": WS, "profile_id": boite, "in_reply_to_message": m["id"],
                                                                 "text": f"C'est noté, essai {STAMP}."})
    recu = code in (200, 202) and attendre(lambda: any("C'est not" in b or "C=27est not" in b for b in mails_du_puits(A)), 90, 5)
    case("3. un mail écrit à la main à A reste possible (reçu par le puits)", bool(recu), f"HTTP {code}, status={r.get('status')} {r.get('reason') or r.get('error') or ''}")


def effacement(allumee):
    """Fiche 136 : D (« ne m'écrivez plus »), A (a répondu, opposition levée) et E (désinscrite) sont effacées puis réimportées. F, effacée sans
    avoir rien refusé, est le témoin : elle doit recevoir, sinon l'absence des autres ne prouve rien."""
    opposee = False
    if allumee and parti(D, "neuve"):
        with PortCourrier() as port:
            repondre(port, D, PHRASE_A, message_id_recu(D))
        opposee = attendre(lambda: (opposition(D) or {}).get("active") is True, 300)
    if not opposee:
        non_abouti("6. une opposition survit à l'effacement", "D n'a pas pu s'opposer : détection éteinte ou premier mail non parti")
    liste("efface")
    importer("efface", A, D, E, F)
    api("POST", "/api/contactLists.updateStatus", {"workspace_id": WS, "email": E, "list_id": "efface", "status": "unsubscribed"})
    for x in (A, D, E, F):
        api("POST", "/api/contacts.delete", {"workspace_id": WS, "email": x})
    importer("efface", A, D, E, F)
    statuts = {x: (http("GET", "/api/contactLists.getByIDs", params={"workspace_id": WS, "email": x, "list_id": "efface"})[1].get("contact_list") or {}).get("status")
               for x in (E, F)}
    case("6. réimportée, E reste désinscrite et F revient active", statuts == {E: "unsubscribed", F: "active"}, str(list(statuts.values())))
    profils_au_puits()
    d = api("POST", "/api/broadcasts.create", {"workspace_id": WS, "name": "efface", "audience": {"list": "efface", "exclude_unsubscribed": True},
            "test_settings": {"enabled": False, "sample_percentage": 100, "variations": [{"variation_name": "a", "template_id": "camp"}]},
            "metadata": {"veridian_provider_class_rates": {c: 600 for c in CLASSES}}})
    bid = (d.get("broadcast") or d)["id"]
    api("POST", "/api/broadcasts.schedule", {"workspace_id": WS, "id": bid, "send_now": True})
    if not attendre(lambda: envois(F, broadcast=bid), 600):
        non_abouti("6. après effacement et réimport, aucun refus n'est oublié", "témoin F pas parti")
        return
    patienter(60)
    partis = [n for n, x in (("A, a répondu", A), ("E, désinscrite", E), ("D, opposée", D if opposee else "")) if x and envois(x, broadcast=bid)]
    case("6. après effacement et réimport, aucun refus n'est oublié (le témoin F reçoit)", not partis, f"partis à tort : {partis or 'aucun'}")
    if opposee:
        case("6. la fiche de D dit encore son opposition", (opposition(D) or {}).get("active") is True)


def plus_tard(opposee):
    def liste_rc():
        return api("GET", "/api/veridian/contacts.aRecontacter", workspace_id=WS)

    def dans(d, cle, x):
        return next((i for i in d.get(cle) or [] if i.get("email") == x), None)

    def seule(x):
        d = api("GET", "/api/veridian/contacts.aRecontacter", workspace_id=WS, email=x)
        return (d["personne"] or {}) if "personne" in d else None  # None : version servie sans ?email= (avant 790ea5234)

    an = datetime.date.today().year + (1 if datetime.date.today().month >= 3 else 0)
    mars = f"{an}-03-01"
    i = attendre(lambda: dans(liste_rc(), "sans_date", B), 180, 10)
    if i:
        case("4. B figure dans « À recontacter », date suggérée en mars", i.get("suggestion") == mars,
             f"interet={i.get('interet')}, suggestion={i.get('suggestion')}")
    else:
        label = (entrant(B) or {}).get("interest_label")
        if label:
            case("4. B figure dans « À recontacter »", False, f"réponse classée {label!r} et non « plus_tard » : absente de la liste")
        else:
            non_abouti("4. B figure dans « À recontacter »", "réponse jamais classée (classifieur éteint ou muet en préproduction)")
        s = seule(B)
        if s is None:
            non_abouti("4. date suggérée en mars (lue par ?email=)", "?email= pas servi par cette version")
        else:
            case("4. date suggérée en mars (lue par ?email=)", s.get("suggestion") == mars, f"suggestion={s.get('suggestion')}")
    if opposee:
        d = liste_rc()
        case("4. A (opposée) n'est pas proposée à recontacter", not dans(d, "dues", A) and not dans(d, "sans_date", A), str(d.get("compte")))
        for route, corps in (("contacts.recontacter", {"date": mars}), ("contacts.lever", {})):
            code, r = http("POST", f"/api/veridian/{route}", {"workspace_id": WS, "email": A, **corps})
            case(f"4. {route} sur A est refusé", code == 409 and r.get("code") == "opposition_active", f"HTTP {code} {r.get('code')}")
    futur = (datetime.date.today() + datetime.timedelta(days=60)).isoformat()
    r = api("POST", "/api/veridian/contacts.recontacter", {"workspace_id": WS, "email": B, "date": futur})
    d = liste_rc()
    case("4. date future posée : B quitte la liste", r.get("date_posee") == futur and not dans(d, "dues", B) and not dans(d, "sans_date", B),
         f"posée {r.get('date_posee')}, compte {d.get('compte')}")
    s = seule(B)
    if s is None:
        non_abouti("4. ?email= rend toujours B, avec sa date", "?email= pas servi par cette version")
    else:
        case("4. ?email= rend toujours B, avec sa date", s.get("email") == B and s.get("date_posee") == futur, f"date_posee={s.get('date_posee')}")
    r = api("POST", "/api/veridian/contacts.lever", {"workspace_id": WS, "email": B})
    case("4. levée de B", r.get("levee") is True, f"par_genre={r.get('par_genre')}")
    avant = len(envois(B))
    profils_au_puits()
    st = inscrire("suivi", B)
    case("4. réinscription dans la séquence déjà suivie : already_done", st.get(B) == "already_done", f"statut rendu {st.get(B)}")
    patienter(60)
    case("4. already_done n'envoie rien", len(envois(B)) == avant, f"{avant} avant, {len(envois(B))} après")
    st = inscrire("neuve", B)
    ok = attendre(lambda: parti(B, "neuve"), 480)
    case("4. après levée, B inscrite dans une autre séquence reçoit son mail", st.get(B) == "enrolled" and bool(ok),
         f"statut rendu {st.get(B)}, motifs {motifs(B)}")


def annulation(opposee, compte):
    if not opposee:
        non_abouti("5. l'annulation d'une opposition n'envoie rien", "pas d'opposition à annuler")
        return
    corps = {"workspace_id": WS, "email": A, "confirme": True}
    code, r = http("POST", "/api/veridian/contacts.annulerOpposition", corps)
    case("5. une clé d'API ne lève pas une opposition", code == 403 and (opposition(A) or {}).get("active") is True, f"HTTP {code}")
    jeton = compte.session_mail(f"/console/workspace/{WS}")[0]
    code, r = http("POST", "/api/veridian/contacts.annulerOpposition", {**corps, "confirme": False}, jeton=jeton)
    case("5. sans confirme: true, refus", code == 400, f"HTTP {code}")
    avant, dec_avant = len(envois(A)), len(decisions(A))
    code, r = http("POST", "/api/veridian/contacts.annulerOpposition", corps, jeton=jeton)
    o = opposition(A) or {}
    case("5. l'administrateur lève l'opposition, avec trace", code == 200 and o.get("active") is False and o.get("annulee_par") == compte.email,
         f"HTTP {code}, active={o.get('active')}, annulee_at={o.get('annulee_at')}")
    # Témoin de moteur : une personne neuve abonnée à la séquence active doit recevoir pendant la même fenêtre.
    profils_au_puits()
    importer("neuve", D)
    if not attendre(lambda: parti(D, "neuve"), 600):
        non_abouti("5. l'annulation n'envoie rien toute seule", "témoin D pas parti : le moteur n'a pas été vu tourner")
        return
    patienter(150)
    case("5. l'annulation n'envoie rien toute seule (le témoin D, lui, est parti)", len(envois(A)) == avant and len(decisions(A)) == dec_avant,
         f"envois à A {avant} puis {len(envois(A))}, décisions {dec_avant} puis {len(decisions(A))}")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--keep", action="store_true")
    ap.add_argument("--sans-detection", action="store_true")
    args = ap.parse_args()
    compte = None
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(2))  # un arrêt demandé passe aussi par le ménage
    try:
        allumee, comment = etat_detection()
        if not allumee and not args.sans_detection:
            raise NonAbouti(f"détection éteinte ({comment})")
        version = http("GET", "/api/version", jeton="anonyme")[1].get("git_sha")
        if not version:
            raise NonAbouti("version de la préproduction illisible")
        log(f"espace {WS}, préproduction {version[:9]}, détection {'allumée' if allumee else 'ÉTEINTE'} ({comment})")
        compte = CompteTest.creer("oppo", hub=HUB)
        boite = preparer(compte)
        premiers_mails_et_reponses(boite)
        vue = verifier_opposition(allumee, compte)
        relacher(boite, vue)
        autres_chemins(boite, vue is not None)
        plus_tard(vue is not None)
        annulation(vue is not None, compte)
        effacement(allumee)
        if http("GET", "/api/version", jeton="anonyme")[1].get("git_sha") != version:
            non_abouti("version stable pendant la mesure", "la préproduction a été redéployée : rejouer")
    except NonAbouti as e:
        non_abouti("arrêt", str(e))
    except (subprocess.TimeoutExpired, KeyError, ValueError) as e:
        non_abouti("arrêt", f"{type(e).__name__} : {str(e)[:200]}")
    finally:
        try:
            menage(args.keep)
        finally:
            retirer_personne(compte, args.keep)
    etats = [e for e, _, _ in RESULT]
    print(f"\n{etats.count('OK')} OK, {etats.count('ÉCHEC')} ÉCHEC, {etats.count('NON ABOUTI')} NON ABOUTI")
    return 1 if "ÉCHEC" in etats else 2 if "NON ABOUTI" in etats or not etats else 0


def lire_personne(compte):
    """Code HTTP de la fiche de la personne au Hub de préproduction : 200 elle y est, 404 elle n'y est plus."""
    url = f"{HUB}/api/admin/users-lookup"  # adresse dans le corps : le coffre refuse de signer un chemin qui en porte une
    req = urllib.request.Request(url, data=json.dumps({"email": compte.email}).encode(), method="POST",
                                 headers={"User-Agent": "Veridian-E2E", "Content-Type": "application/json", **compte._signeur("POST", url)})
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            return r.status
    except urllib.error.HTTPError as e:
        return e.code
    except (urllib.error.URLError, OSError):
        return 0


def retirer_personne(compte, garder):
    """Supprime au Hub (route d'administration normale) la personne que CE passage a créée, puis vérifie qu'elle n'y est plus."""
    if compte is None:
        return
    if garder:
        log(f"personne gardée au Hub de préproduction (--keep) : {compte.email}")
        compte.vivant = False
        return
    nom = f"ménage : {compte.email} n'est plus au Hub de préproduction"
    try:
        compte.supprimer()
        code = lire_personne(compte)
    except SystemExit:
        compte.vivant = True  # le filet de hub_session retentera à la sortie
        non_abouti(nom, "suppression refusée ou Hub injoignable : à supprimer à la main")
        return
    if code == 404:
        case(nom, True, "relu : 404")
    elif code == 200:
        case(nom, False, "toujours présente après delete-tenant")
    else:
        non_abouti(nom, f"relecture impossible (HTTP {code})")


def menage(garder):
    """Espace de l'essai seulement (route d'effacement de l'application, ordre de la fiche 39)."""
    if not ESPACE_CREE:
        return
    accepter(check=False)
    if garder:
        log(f"espace {WS} gardé (--keep) : notifuse-admin --env staging wipe --ids {WS}")
        return
    r = cli("wipe", "--ids", WS, check=False)
    log(f"espace effacé : {json.dumps(r, ensure_ascii=False)[:200]}")
    if r.get("_rc"):
        log(f"🔴 espace {WS} non effacé : notifuse-admin --env staging wipe --ids {WS}")


if __name__ == "__main__":
    sys.exit(main())

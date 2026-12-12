#!/usr/bin/env python3
"""Ce qui dure après le retrait d'un membre (fiche 91), sur STAGING : accès de boîte (vrais IMAP et SMTP, connexion en veille ouverte avant), flux de la boîte
unifiée, gel, suspension, compte supprimé au Hub. Deux témoins : le propriétaire, un accès d'espace (clé d'API). Le propriétaire et le membre sont des comptes de test du Hub (hub_session.py, vraie connexion, aucun emprunt), créés puis supprimés. Sort 0 (prouvé), 1 (défaut), 2 (non abouti). Aucun mail ne part (profil vers un hôte inexistant)."""
import imaplib, json, os, smtplib, ssl, socket, subprocess, sys, threading, time, urllib.parse, urllib.request, uuid

sys.path.insert(0, os.path.expanduser("~/.claude/skills/notifuse-cli/bin"))
import notifuse_common as nc  # noqa: E402
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from hub_session import CompteTest  # noqa: E402

ENV, T = "staging", f"{int(time.time()) % 10**8}"
WS = f"retr{T}"
CPT = {}  # personne -> compte de test du Hub, créé plus bas (après l'attente du staging)
bad = []


def non_abouti(*x):
    print("NON ABOUTI :", *x); sys.exit(2)


def check(name, ok, seen=""):
    print("ok " if ok else "KO ", name, "" if ok else seen, flush=True)
    if not ok:
        bad.append(name)


def hub(method, path, body=None):
    st, r = nc.call_hmac(ENV, method, path, body)
    return st, (r if isinstance(r, dict) else {"brut": r})


def geste(nom, body):
    return hub("POST", f"/api/tenants/{WS}/{nom}", body)


def entrer(who):
    """Connexion de la personne par le Hub (vraie connexion) ; rend le jeton de session de Mail, None si Mail refuse. Jamais à l'écran."""
    try:
        return CPT[who].session_mail(f"/console/workspace/{WS}", mail=nc.BASES[ENV])[0]
    except SystemExit:
        return None


for _ in range(40):
    st, _r = nc.call_anon(ENV, "GET", "/api/veridian/mode")
    if st == 200:
        break
    time.sleep(3)
else:
    non_abouti("staging endormi ou injoignable", st)


def service(nom):
    p = subprocess.run(["nomad", "service", "info", "-json", nom], capture_output=True, text=True, timeout=30)
    svc = json.loads(p.stdout) if p.returncode == 0 and p.stdout.strip().startswith("[") else []
    if not svc:
        non_abouti(nom, "absent du catalogue")
    return svc[0]["Address"], svc[0]["Port"]


HOST, PORT = service("notifuse-staging-imap")
DIRECT = "http://%s:%d" % service("notifuse-staging")  # l'entrée de staging (Sablier) met un flux en tampon : on l'ouvre sans elle
CTX = ssl.create_default_context(); CTX.check_hostname = False; CTX.verify_mode = ssl.CERT_NONE  # adresse du tailnet, certificat du relais


def imap(user, pw):
    """vrai = connexion et dossier ouverts ; faux = refus d'identifiants ; autre chose = non abouti."""
    c = imaplib.IMAP4_SSL(HOST, PORT, ssl_context=CTX, timeout=15)
    try:
        c.login(user, pw)
        return c.select("INBOX")[0] == "OK"
    except imaplib.IMAP4.error as e:
        if "AUTHENTICATIONFAILED" in str(e).upper() or "AUTHENTICATION" in str(e).upper():
            return False
        non_abouti("IMAP", str(e)[:120])
    finally:
        try:
            c.shutdown()
        except OSError:
            pass


def smtp(user, pw):
    """(connexion, réponse au RCPT)."""
    s = smtplib.SMTP(HOST, 587, timeout=20)
    try:
        s.starttls(context=CTX); s.ehlo()
        try:
            s.login(user, pw)
        except smtplib.SMTPAuthenticationError as e:
            return False, e.smtp_code
        s.mail(user)
        return True, s.rcpt("personne@example.com")[0]
    finally:
        s.close()


class Veille(threading.Thread):
    """Une connexion IMAP en veille (IDLE), comme un téléphone. fin = heure de coupure par le serveur."""

    def __init__(self, user, pw):
        super().__init__(daemon=True)
        self.fin = None
        self.s = CTX.wrap_socket(socket.create_connection((HOST, PORT), timeout=90))
        self.lire()
        for i, c in enumerate((f'LOGIN "{user}" "{pw}"', "SELECT INBOX")):
            self.s.sendall(f"a{i} {c}\r\n".encode())
            while True:
                l = self.lire()
                if f"a{i} OK" in l:
                    break
                if not l or f"a{i} " in l:
                    non_abouti("veille IMAP non ouverte")
        self.s.sendall(b"a9 IDLE\r\n")
        if "+" not in self.lire():
            non_abouti("IDLE refusé")
        self.start()

    def lire(self):
        return self.s.recv(65536).decode(errors="replace")

    def run(self):
        try:
            while self.s.recv(4096):
                pass
        except OSError:
            pass
        self.fin = time.time()


class Flux(threading.Thread):
    def __init__(self, jeton):
        super().__init__(daemon=True)
        self.fin, self.lignes = None, []
        self.r = urllib.request.urlopen(urllib.request.Request(DIRECT + f"/api/veridian/mail.events?workspace_id={WS}", headers={"Authorization": f"Bearer {jeton}"}), timeout=90)
        self.start()

    def run(self):
        try:
            for l in self.r:
                self.lignes.append(l.decode().strip())
        except Exception:
            pass
        self.fin = time.time()


HUB = os.environ.get("HUB_URL", "https://hub.staging.veridian.site")
CPT["owner"], CPT["membre"] = CompteTest.creer("owner", hub=HUB), CompteTest.creer("membre", hub=HUB)
OWNER, M = CPT["owner"].hub_user_id, CPT["membre"].hub_user_id
MAILS = {OWNER: CPT["owner"].email, M: CPT["membre"].email}
st, r = hub("POST", "/api/tenants/provision", {"tenant_id": WS, "owner_email": MAILS[OWNER], "owner_hub_user_id": OWNER})
if st != 200 or not r.get("api_key"):
    non_abouti("espace", st, r.get("error"))
KEY = r["api_key"]
try:
    st, r = geste("sync-member", {"hub_user_id": M, "email": MAILS[M], "user_email": MAILS[M], "email_proven": True, "role": "member"})
    if st != 200:
        non_abouti("membre", st, r)
    jo, jm = entrer("owner"), entrer("membre")
    if not jo or not jm:
        non_abouti("sessions", bool(jo), bool(jm))
    st, r = nc.call_jwt(ENV, "POST", "/api/workspaces.createIntegration", jo, body={"workspace_id": WS, "name": "retrait", "type": "email", "provider": {
        "kind": "smtp", "smtp": {"host": "smtp.invalid", "port": 587, "username": "x", "password": "x", "use_tls": True},
        "senders": [{"email": MAILS[OWNER], "name": "TEST", "is_default": True}], "rate_limit_per_minute": 1}})
    prof = r.get("integration_id") if isinstance(r, dict) else None
    if not prof:
        non_abouti("profil", st, str(r)[:160])

    def acces(j):
        st, r = nc.call_jwt(ENV, "POST", "/api/veridian/mail.access.create", j, body={"workspace_id": WS, "profile_id": prof, "label": "e2e"})
        if st != 201:
            non_abouti("accès de boîte", st, r.get("code"))
        return r["username"], r["password"]

    ao, am, ae = acces(jo), acces(jm), acces(KEY)
    st, r = nc.call_jwt(ENV, "POST", "/api/veridian/mail.access.create", jm, body={"workspace_id": WS, "profile_id": prof, "shared": True})
    check("un membre ne crée pas d'accès d'espace", st == 403 and r.get("code") == "owner_required", st)
    check("départ : IMAP ouvert aux trois", imap(*ao) and imap(*am) and imap(*ae))
    check("départ : SMTP ouvert aux deux", smtp(*ao) == (True, 250) and smtp(*am) == (True, 250), f"{smtp(*ao)} {smtp(*am)}")

    # Gel : réversible. La lecture de la console est floutée, la boîte ne peut pas l'être : elle se ferme, puis se rouvre.
    veille = Veille(*am)
    geste("freeze-member", {"hub_user_id": M})
    time.sleep(1)
    check("gelé : veille IMAP coupée", veille.fin is not None)
    check("gelé : IMAP refusé", imap(*am) is False)
    check("gelé : SMTP refusé", smtp(*am)[0] is False)
    st, r = nc.call_jwt(ENV, "GET", "/api/veridian/mail.messages.list", jm, params={"workspace_id": WS})
    check("gelé : boîte unifiée refusée", st == 403, st)
    st, r = nc.call_jwt(ENV, "POST", "/api/veridian/mail.access.create", jm, body={"workspace_id": WS, "profile_id": prof, "label": "e2e"})
    check("gelé : aucun accès neuf", st in (402, 403), st)
    geste("unfreeze-member", {"hub_user_id": M})
    check("dégelé : IMAP rouvert, même mot de passe", imap(*am))

    # Suspension : lecture seule (CONTRAT-HUB §5.4), l'envoi se ferme, puis se rouvre.
    hub("POST", "/api/tenants/suspend", {"tenant_id": WS, "reason": "admin_action"})
    check("suspendu : IMAP lit encore", imap(*ao))
    check("suspendu : SMTP n'envoie plus", smtp(*ao)[1] == 550, smtp(*ao))
    hub("POST", "/api/tenants/resume", {"tenant_id": WS})
    check("repris : SMTP renvoie", smtp(*ao) == (True, 250), smtp(*ao))

    # Retrait, flux et connexions IMAP en veille ouverts avant.
    fm, fo = Flux(jm), Flux(jo)
    vm, vo, ve = Veille(*am), Veille(*ao), Veille(*ae)
    time.sleep(3)
    check("avant : flux et veilles ouverts", all(x.fin is None for x in (fm, fo, vm, vo, ve)))
    st, r = geste("remove-member", {"hub_user_id": M, "reason": "e2e"})
    t0 = time.time()
    check("remove-member : retiré", st == 200 and r.get("removed") is True, st)
    check("remove-member dit : 1 accès fermé, 2 restent (propriétaire, espace)", r.get("closed_mail_accesses") == 1 and r.get("active_mail_accesses") == 2, {k: v for k, v in r.items() if "mail_acc" in k})
    time.sleep(0.5)
    check("retiré : veille IMAP coupée avant la réponse", vm.fin is not None and vm.fin <= t0 + 0.5, vm.fin and vm.fin - t0)
    print(f"    veille coupée {((vm.fin or 0) - t0):+.2f} s par rapport à la réponse")
    vu = {"imap": [], "smtp": [], "temoin": []}
    while True:
        t = time.time() - t0
        vu["imap"].append(imap(*am)); vu["smtp"].append(smtp(*am)[0])
        vu["temoin"].append(imap(*ao) and imap(*ae) and smtp(*ae) == (True, 250))
        if t >= 60:
            break
        time.sleep(4)
    n = len(vu["imap"])
    check(f"retiré : IMAP refusé {n} fois sur {n}, 60 s", not any(vu["imap"]), vu["imap"])
    check(f"retiré : SMTP refusé {n} fois sur {n}, 60 s", not any(vu["smtp"]), vu["smtp"])
    check(f"témoins : IMAP et SMTP ouverts {n} fois sur {n}", all(vu["temoin"]), vu["temoin"])
    check("témoins : veilles et flux du propriétaire intacts", vo.fin is None and ve.fin is None and fo.fin is None)
    check("retiré : son flux fermé", fm.fin is not None and any("access_revoked" in l for l in fm.lignes), fm.lignes[-3:])
    print(f"    flux fermé {((fm.fin or 0) - t0):.1f} s après la réponse")
    # Deux façons d'entrer encore : la session émise avant le retrait (jm), et une connexion neuve par le Hub (refusée par Mail, ou jeton sans droits).
    st, _r = nc.call_jwt(ENV, "GET", "/api/veridian/mail.messages.list", jm, params={"workspace_id": WS})
    check("retiré : la session émise avant le retrait n'ouvre pas l'espace", st in (401, 403), st)
    j = entrer("membre")
    if j:
        st, _r = nc.call_jwt(ENV, "GET", "/api/veridian/mail.messages.list", j, params={"workspace_id": WS})
    check("retiré : une connexion neuve par le Hub n'ouvre pas l'espace", j is None or st in (401, 403), st if j else "")
    st, r = nc.call_jwt(ENV, "GET", "/api/veridian/mail.access.list", jo, params={"workspace_id": WS})
    etat = sorted((bool(x.get("holder_user_id")), bool(x.get("closed")), bool(x.get("revoked_at"))) for x in r.get("accesses", []))
    check("le propriétaire voit l'accès fermé, rien de révoqué", etat == [(False, False, False), (True, False, False), (True, True, False)], etat)
    st, r = geste("remove-member", {"hub_user_id": M})
    check("rejeu : même compte", r.get("removed") is False and r.get("closed_mail_accesses") == 1 and r.get("active_mail_accesses") == 2, r)
    geste("restore-member", {"hub_user_id": M})
    check("rétabli : son accès rouvre, même mot de passe", imap(*am) and smtp(*am) == (True, 250))

    # Compte supprimé au Hub : ni code par e-mail, ni lien déjà émis, ni session neuve.
    st, _r = nc.call_anon(ENV, "POST", "/api/user.signin", {"email": MAILS[M]})
    check("avant suppression : la connexion répond", st == 200, st)
    am2 = acces(entrer("membre") or non_abouti("connexion du membre avant suppression"))
    check("avant suppression : accès neuf ouvert", imap(*am2))
    hub("POST", "/api/hub/users/sync", {"hub_user_id": M, "deleted": True})
    st, _r = nc.call_anon(ENV, "POST", "/api/user.signin", {"email": MAILS[M]})
    check("supprimé : user.signin refusé", st == 400, st)
    check("supprimé : connexion neuve par le Hub refusée", entrer("membre") is None)
    check("supprimé (encore membre) : IMAP refusé", imap(*am2) is False)
    st, r = geste("transfer-owner", {"owner_hub_user_id": OWNER, "reason": "e2e"})
    check("gestes du Hub toujours possibles", st in (200, 409), f"{st} {r}")
finally:
    if "--keep" not in sys.argv:
        hub("POST", "/api/hub/users/sync", {"hub_user_id": M, "deleted": True})
        hub("POST", "/api/veridian/admin/wipe-test-tenants", {"tenant_ids": [WS]})
    for c in CPT.values():
        c.supprimer()
print("PROUVÉ" if not bad else f"DÉFAUT : {len(bad)}")
sys.exit(1 if bad else 0)

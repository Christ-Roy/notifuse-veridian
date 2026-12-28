#!/usr/bin/env python3
"""Une boîte de retour que son serveur refuse alors que l'envoi a un autre mot de passe : vue et réparable, en préproduction (28/12/2026, fiche 123).

Un compte de test relie un compte Gmail INVENTÉ : lecture et envoi, deux mots de passe. La préproduction n'a pas le droit de joindre Google
(valeurs-staging.yaml, « aucun envoi réel ») : la vraie relève y écrit donc « injoignable », premier état jugé. Le refus de mot de passe est
ensuite posé dans la base de l'espace jetable, avec le message exact relevé en production, une fois les relèves espacées d'une heure.
  état : injoignable, puis refusée ; deux mots de passe, et quel profil peut servir ; le même verdict dans la boîte de réception
  réparation : le serveur ne répond pas, c'est dit et rien ne change ; un second essai dans la minute est refusé ; une personne d'un autre espace aussi
  écran : en français, sur ordinateur et téléphone, le geste et sa réponse
  retour : le même mot de passe des deux côtés, et la proposition disparaît
Les réponses « refusé » et « accepté » de Google ne se jouent pas ici : tests du paquet boxpassword, et la boîte d'arnaudcapitaine07, le 28/12.
    python3 scripts/e2e/boite-illisible.py [dossier des captures]
Sortie : 0 prouvé, 1 défaut, 2 non abouti. Compte et espace supprimés à la fin, échec compris."""
import base64
import json
import os
import re
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request

ICI = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, ICI)
import jeton_admin_hub  # noqa: E402
from hub_session import MAIL_STAGING, UA, CompteTest  # noqa: E402

RACINE = os.path.dirname(os.path.dirname(ICI))
ROUTE = "/api/veridian/emailProfiles.useSendingPassword"
ADRESSE = f"boite-illisible-{int(time.time())}@e2e.veridian.site"
COMMANDE = "D=$(mktemp -d) && cp scripts/e2e/boite-illisible.mjs $D/ && cd $D && npm init -y >/dev/null && npm i --no-audit --no-fund playwright@1.60.0 >/dev/null 2>&1 && node boite-illisible.mjs"
ANCIEN, NEUF = "anciensecretfaux", "nouveauxfauxmots"  # inventés ; l'app exige 16 caractères pour un compte Gmail
REFUS = "authentification IMAP: imap: NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)"  # relevé en production du 14/11 au 28/12
faux = []


def dire(ok, quoi, detail=""):
    print(("ok   " if ok else "FAUX ") + quoi + (f" : {detail}" if detail else ""), flush=True)
    if not ok:
        faux.append(quoi)


def appel(jwt, methode, route, corps=None, **params):
    url = MAIL_STAGING + route + ("?" + urllib.parse.urlencode(params) if params else "")
    for _ in range(5):
        req = urllib.request.Request(url, data=json.dumps(corps).encode() if corps is not None else None, method=methode,
                                     headers={"Authorization": "Bearer " + jwt, "Content-Type": "application/json", "User-Agent": UA})
        try:
            with urllib.request.urlopen(req, timeout=60) as r:
                return r.status, json.loads(r.read().decode() or "{}")
        except urllib.error.HTTPError as e:
            lu = e.read(2000).decode(errors="replace")
            if e.code in (502, 503, 504) and '"code"' not in lu:
                time.sleep(8)
                continue
            try:
                return e.code, json.loads(lu)
            except ValueError:
                return e.code, {"texte": lu[:200]}
    raise RuntimeError(f"{methode} {route} : la préproduction ne répond pas")


def exige(rendu, quoi):
    code, corps = rendu
    if code >= 300:
        raise RuntimeError(f"{quoi} : HTTP {code} {str(corps)[:200]}")
    return corps


def vue(jwt, ws):
    return exige(appel(jwt, "GET", "/api/veridian/emailProfiles.overview", workspace_id=ws), "vue des profils")


def lecture(jwt, ws, profil):
    p = next(p for p in vue(jwt, ws)["profiles"] if p["integration_id"] == profil)
    return (p.get("return_inbox") or {}).get("reading") or {}


def attendre(f, secondes):
    fin = time.time() + secondes
    while time.time() < fin:
        if f():
            return True
        time.sleep(10)
    return bool(f())


def relier(jwt, ws, imap):
    boite = exige(appel(jwt, "POST", "/api/workspaces.createIntegration", {
        "workspace_id": ws, "name": "Retours", "type": "imap", "imap_settings": {**imap, "password": ANCIEN}}), "boîte")["integration_id"]
    profil = exige(appel(jwt, "POST", "/api/workspaces.createIntegration", {"workspace_id": ws, "name": "Envoi", "type": "email", "provider": {
        "kind": "smtp", "smtp": {"host": "smtp.gmail.com", "port": 587, "use_tls": True, "username": ADRESSE, "password": NEUF},
        "rate_limit_per_minute": 1, "veridian_return_imap_integration_id": boite,
        "senders": [{"id": "s1", "email": ADRESSE, "name": "Essai", "is_default": True}]}}), "profil")["integration_id"]
    return boite, profil


def poser_refus(ws, boite):
    """Écrit le refus dans la base de l'espace JETABLE de préproduction, comme la relève l'écrit."""
    if not re.fullmatch(r"tst[0-9a-f]{6,}", ws) or not re.fullmatch(r"[0-9a-f-]{36}", boite):
        raise RuntimeError(f"{ws} n'est pas un espace jetable")
    q = f"UPDATE veridian_mail_sync_state SET last_error = '{REFUS}', last_run_at = now() WHERE integration_id = '{boite}' RETURNING 1"
    p = subprocess.run([os.path.expanduser("~/.local/opt/k8s/kubectl"), "--kubeconfig", os.path.expanduser("~/.kube/veridian.yaml"), "-n", "notifuse-staging",
                        "exec", "-i", "deploy/notifuse-staging-db", "--", "psql", "-U", "postgres", "-d", f"notifuse_ws_{ws}", "-v", "ON_ERROR_STOP=1", "-Atq"],
                       input=q, capture_output=True, text=True, timeout=60)
    if p.returncode or p.stdout.strip() != "1":
        raise RuntimeError(f"refus non posé : {p.stdout.strip()} {p.stderr.strip()[-200:]}")


def ecran(jwt, ws, dossier):
    """Rend vrai si l'écran a été jugé (bon ou faux)."""
    entree = {**os.environ, "JWT_MAIL": jwt, "MAIL_BASE": MAIL_STAGING, "ESPACE": ws}
    p = subprocess.run(["lourd", "--navigateur", "--secrets", "JWT_MAIL,MAIL_BASE,ESPACE", "--sans-deps", "bash", "-c", COMMANDE],
                       cwd=RACINE, stdout=subprocess.PIPE, text=True, timeout=1500, **{"env": entree})
    for ligne in p.stdout.splitlines():
        if ligne.startswith("CAPTURE "):
            _, nom, donnees = ligne.split(" ", 2)
            with open(os.path.join(dossier, nom + ".png"), "wb") as f:
                f.write(base64.b64decode(donnees))
            print("capture", os.path.join(dossier, nom + ".png"))
        else:
            print(ligne)
    if "ECRAN FAUX" in p.stdout:
        faux.append("écran")
    return "ECRAN VRAI" in p.stdout or "ECRAN FAUX" in p.stdout


def jouer(moi, voisin, dossier):
    jwt, ws = moi.session_mail()[0], moi.espace
    imap = {"host": "imap.gmail.com", "port": 993, "use_tls": True, "username": ADRESSE, "folder": "INBOX", "polling_interval_seconds": 3600}
    boite, profil = relier(jwt, ws, imap)
    if not attendre(lambda: lecture(jwt, ws, profil).get("state") not in (None, "unknown"), 600):
        raise RuntimeError("aucune relève en dix minutes")
    r = lecture(jwt, ws, profil)
    dire(r["state"] == "failing" and not r["last_ok_at"], "serveur injoignable : vu par la vraie relève, jamais pris pour un refus", r)
    poser_refus(ws, boite)
    r = lecture(jwt, ws, profil)
    dire(r["state"] == "refused" and r["password_differs"] and r["sending_profile_id"] == profil and not r["last_ok_at"], "vue des profils : refusée, deux mots de passe, le bon profil", r)
    boites = exige(appel(jwt, "GET", "/api/veridian/mail.mailboxes.list", workspace_id=ws), "boîtes")["mailboxes"]
    dire([b.get("reading") for b in boites if b.get("integration_id") == boite] == [r], "boîte de réception : le même verdict")
    rendu = json.dumps([boites, vue(jwt, ws)])
    dire(ANCIEN not in rendu and NEUF not in rendu, "aucun mot de passe rendu")

    corps = {"workspace_id": ws, "integration_id": boite}
    code, _ = appel(voisin.session_mail()[0], "POST", ROUTE, corps)
    dire(code in (401, 403), "la personne d'un autre espace est refusée", code)
    code, lu = appel(jwt, "POST", ROUTE, corps)
    dire((code, lu.get("code")) == (502, "unreachable"), "le serveur ne répond pas : dit, rien n'est enregistré", f"{code} {lu}")
    code, lu = appel(jwt, "POST", ROUTE, corps)
    dire((code, lu.get("code")) == (429, "too_soon"), "un seul essai par minute", f"{code} {lu}")
    dire(lecture(jwt, ws, profil)["password_differs"], "les deux mots de passe n'ont pas bougé")

    time.sleep(61)
    if not ecran(jwt, ws, dossier):
        raise RuntimeError("écran non jugé")

    exige(appel(jwt, "POST", "/api/workspaces.updateIntegration", {
        "workspace_id": ws, "integration_id": boite, "name": "Retours", "imap_settings": {**imap, "password": NEUF}}), "changement")
    r = lecture(jwt, ws, profil)
    dire(not r["password_differs"] and r["state"] == "checking", "même mot de passe des deux côtés : plus rien à proposer", r)
    code, lu = appel(jwt, "POST", ROUTE, corps)
    dire((code, lu.get("code")) == (409, "same_password"), "la réparation le dit aussi", f"{code} {lu}")


def main():
    dossier = sys.argv[1] if len(sys.argv) > 1 else tempfile.mkdtemp(prefix="boite-illisible-")
    os.makedirs(dossier, exist_ok=True)
    for nom in ("CLIENT_ID", "CLIENT_SECRET"):
        v = os.environ.get(f"NOTIFUSE_E2E_{nom}") or jeton_admin_hub._lire(f"NOTIFUSE_E2E_STAGING_{nom}", jeton_admin_hub.CREDS)
        if v:
            os.environ[f"NOTIFUSE_E2E_{nom}"] = v
    comptes = []
    try:
        for nom in ("illisible", "voisin"):
            comptes.append(CompteTest.creer(nom))
            comptes[-1].ouvrir_mail()
        jouer(*comptes, dossier)
        print("VERDICT FAUX" if faux else "VERDICT VRAI")
        return 1 if faux else 0
    except (RuntimeError, OSError) as e:
        print(f"NON ABOUTI : {e}")
        return 2
    finally:
        for c in comptes:
            c.retirer_mail()
            c.supprimer()


if __name__ == "__main__":
    sys.exit(main())

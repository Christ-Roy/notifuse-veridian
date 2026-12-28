#!/usr/bin/env python3
"""Une boîte de retour que son serveur refuse alors que l'envoi a un autre mot de passe : vue et réparable, en préproduction (28/12/2026, fiche 123).

Un compte de test relie un compte Gmail INVENTÉ : lecture et envoi, deux mots de passe. C'est le vrai Google qui refuse, le vrai relevé qui l'écrit.
  état : la vue des profils et la boîte de réception disent « refusée », deux mots de passe, et quel profil peut servir
  réparation : un essai, refusé par Google (les deux mots de passe sont inventés), rien ne change ; un second dans la minute est refusé ; un tiers aussi
  écran : en français, sur ordinateur et téléphone, le geste et sa réponse
  retour : le même mot de passe des deux côtés, et la proposition disparaît
L'essai ACCEPTÉ n'est pas joué ici (il faudrait un vrai compte) : tests du paquet boxpassword, et la boîte d'arnaudcapitaine07, le 28/12.
    python3 scripts/e2e/boite-illisible.py [dossier des captures]
Sortie : 0 prouvé, 1 défaut, 2 non abouti. Compte et espace supprimés à la fin, échec compris."""
import base64
import json
import os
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
        "workspace_id": ws, "name": "Retours", "type": "imap", "imap_settings": {**imap, "password": "ancien-invente"}}), "boîte")["integration_id"]
    profil = exige(appel(jwt, "POST", "/api/workspaces.createIntegration", {"workspace_id": ws, "name": "Envoi", "type": "email", "provider": {
        "kind": "smtp", "smtp": {"host": "smtp.gmail.com", "port": 587, "use_tls": True, "username": ADRESSE, "password": "neuf-invente"},
        "rate_limit_per_minute": 1, "veridian_return_imap_integration_id": boite,
        "senders": [{"id": "s1", "email": ADRESSE, "name": "Essai", "is_default": True}]}}), "profil")["integration_id"]
    return boite, profil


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
    imap = {"host": "imap.gmail.com", "port": 993, "use_tls": True, "username": ADRESSE, "folder": "INBOX"}
    boite, profil = relier(jwt, ws, imap)
    if not attendre(lambda: lecture(jwt, ws, profil).get("state") == "refused", 600):
        raise RuntimeError(f"pas de refus relevé en dix minutes ({lecture(jwt, ws, profil)})")
    r = lecture(jwt, ws, profil)
    dire(r["password_differs"] and r["sending_profile_id"] == profil and not r["last_ok_at"], "vue des profils : refusée, deux mots de passe, le bon profil", r)
    boites = exige(appel(jwt, "GET", "/api/veridian/mail.mailboxes.list", workspace_id=ws), "boîtes")["mailboxes"]
    dire([b.get("reading") for b in boites if b.get("integration_id") == boite] == [r], "boîte de réception : le même verdict")
    dire("invente" not in json.dumps([boites, vue(jwt, ws)]), "aucun mot de passe rendu")

    corps = {"workspace_id": ws, "integration_id": boite}
    code, _ = appel(voisin.session_mail()[0], "POST", ROUTE, corps)
    dire(code in (401, 403), "la personne d'un autre espace est refusée", code)
    code, lu = appel(jwt, "POST", ROUTE, corps)
    dire((code, lu.get("code")) == (422, "refused"), "Google refuse aussi ce mot de passe : dit, rien n'est enregistré", f"{code} {lu}")
    code, lu = appel(jwt, "POST", ROUTE, corps)
    dire((code, lu.get("code")) == (429, "too_soon"), "un seul essai par minute", f"{code} {lu}")
    dire(lecture(jwt, ws, profil)["password_differs"], "les deux mots de passe n'ont pas bougé")

    time.sleep(61)
    if not ecran(jwt, ws, dossier):
        raise RuntimeError("écran non jugé")

    exige(appel(jwt, "POST", "/api/workspaces.updateIntegration", {
        "workspace_id": ws, "integration_id": boite, "name": "Retours", "imap_settings": {**imap, "password": "neuf-invente"}}), "changement")
    r = lecture(jwt, ws, profil)
    dire(not r["password_differs"] and r["state"] in ("checking", "refused"), "même mot de passe des deux côtés : plus rien à proposer", r)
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

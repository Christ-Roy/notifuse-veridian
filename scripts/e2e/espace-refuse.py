#!/usr/bin/env python3
"""Un espace auquel on n'a pas accès, vu par une vraie personne, en préproduction (28/12/2026, fiche 67).

Le 28/12, deux `workspaces.get` sur un espace supprimé ont rendu 500 et déclenché l'alerte critique du budget d'erreur. L'épreuve
appelle TOUTES les routes de docs/API.md avec le jeton d'un compte de test, sur un espace disparu et sur celui d'un autre : jamais
un 5xx, et 403 net sur les lectures courantes. Puis la console : un écran qui le dit, sans données ni page vide.
    python3 scripts/e2e/espace-refuse.py [dossier des captures] [--api]      (--api : sans navigateur)
Sortie : 0 prouvé, 1 défaut, 2 non abouti. Les comptes et espaces sont supprimés à la fin, échec compris."""
import base64, collections, json, os, re, subprocess, sys, tempfile, time, urllib.error, urllib.request

ICI = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, ICI)
import jeton_admin_hub  # noqa: E402
from hub_session import MAIL_STAGING, UA, CompteTest  # noqa: E402

RACINE = os.path.dirname(os.path.dirname(ICI))
DISPARU = "espacedisparu28"
# Hors épreuve : elles agissent sur la personne ou la plateforme, pas sur un espace ; mail.events est un flux sans fin.
HORS = re.compile(r"^/api/(user\.|setup|hub/|tenants|veridian/admin|users/|detect|cron|tasks\.execute)|mail\.events$|logout")
NETTES = ["/api/workspaces.get", "/api/contacts.list", "/api/broadcasts.list", "/api/templates.list", "/api/messages.list",
          "/api/messages.broadcastStats", "/api/lists.list", "/api/automations.list", "/api/timeline.list", "/api/segments.list"]
COMMANDE = "D=$(mktemp -d) && cp scripts/e2e/espace-refuse.mjs $D/ && cd $D && npm init -y >/dev/null && npm i --no-audit --no-fund playwright@1.60.0 >/dev/null 2>&1 && node espace-refuse.mjs"


def appel(jwt, methode, route, espace):
    champs = {"workspace_id": espace, "id": espace, "email": "personne@example.com", "broadcast_id": "b", "automation_id": "a"}
    url, corps = MAIL_STAGING + route, None
    if methode == "GET":
        url += "?" + "&".join(f"{k}={v}" for k, v in champs.items())
    else:
        corps = json.dumps(champs).encode()
    for _ in range(6):
        req = urllib.request.Request(url, data=corps, method=methode, headers={
            "Authorization": "Bearer " + jwt, "Content-Type": "application/json", "User-Agent": UA})
        try:
            with urllib.request.urlopen(req, timeout=30) as r:
                return r.status, r.read(300).decode(errors="replace")
        except urllib.error.HTTPError as e:
            if e.code != 429:
                return e.code, e.read(300).decode(errors="replace")
            time.sleep(10)
        except OSError as e:
            return 0, str(e)
    return 429, "limite de débit"


def main():
    args = [a for a in sys.argv[1:] if not a.startswith("--")]
    dossier = args[0] if args else tempfile.mkdtemp(prefix="espace-refuse-")
    os.makedirs(dossier, exist_ok=True)
    for nom in ("CLIENT_ID", "CLIENT_SECRET"):
        v = os.environ.get(f"NOTIFUSE_E2E_{nom}") or jeton_admin_hub._lire(f"NOTIFUSE_E2E_STAGING_{nom}", jeton_admin_hub.CREDS)
        if v:
            os.environ[f"NOTIFUSE_E2E_{nom}"] = v
    with open(os.path.join(RACINE, "docs", "API.md")) as f:
        routes = sorted(r for r in set(re.findall(r"`(/api/[A-Za-z0-9._/-]+)`", f.read())) if not HORS.search(r))
    if len(routes) < 150:
        print(f"NON ABOUTI : {len(routes)} routes lues dans docs/API.md, la liste n'est pas lisible")
        return 2
    comptes, faux, muets, codes = [], [], [], collections.Counter()
    servies = set()
    try:
        for nom in ("refuse", "voisin"):
            comptes.append(CompteTest.creer(nom))
            comptes[-1].ouvrir_mail()
        moi, voisin = comptes
        jwt, _ = moi.session_mail()
        # Témoin : le jeton est bon, sinon tous les refus ci-dessous ne prouveraient rien.
        code, _ = appel(jwt, "GET", "/api/workspaces.get", moi.espace)
        if code != 200:
            print(f"NON ABOUTI : son propre espace répond {code}")
            return 2
        print("ok   témoin : son propre espace répond 200")
        for quoi, espace in (("disparu", DISPARU), ("d'un autre", voisin.espace)):
            for route in routes:
                for methode in ("GET", "POST"):
                    code, texte = appel(jwt, methode, route, espace)
                    codes[code] += 1
                    if code < 300:
                        servies.add(f"{methode} {route} (espace {quoi}) : {texte.strip()[:90]}")
                    if code >= 500:
                        faux.append(f"{methode} {route}, espace {quoi} : {code} {texte.strip()[:120]}")
                    elif code in (0, 429):
                        muets.append(f"{methode} {route} : {texte[:80]}")
                    elif methode == "GET" and route in NETTES and code != 403:
                        faux.append(f"GET {route}, espace {quoi} : {code} au lieu de 403")
        print(f"{len(routes)} routes, réponses : " + ", ".join(f"{c} x{n}" for c, n in sorted(codes.items())))
        for ligne in sorted(servies):
            print("SERVIE", ligne)
        for ligne in faux:
            print("FAUX", ligne)
        for ligne in muets:
            print("MUET", ligne)
        if not faux:
            print("ok   aucune route ne rend d'erreur serveur à qui n'a pas accès")
        if "--api" not in sys.argv:
            entree = {**os.environ, "JWT_MAIL": jwt, "MAIL_BASE": MAIL_STAGING, "ESPACE": moi.espace, "DISPARU": DISPARU, "VOISIN": voisin.espace}
            r = subprocess.run(["lourd", "--navigateur", "--secrets", "JWT_MAIL,MAIL_BASE,ESPACE,DISPARU,VOISIN", "--sans-deps", "bash", "-c", COMMANDE],
                               cwd=RACINE, stdout=subprocess.PIPE, text=True, timeout=1500, **{"env": entree})
            for ligne in r.stdout.splitlines():
                if ligne.startswith("CAPTURE "):
                    _, nom, donnees = ligne.split(" ", 2)
                    with open(os.path.join(dossier, nom + ".png"), "wb") as f:
                        f.write(base64.b64decode(donnees))
                    print("capture", os.path.join(dossier, nom + ".png"))
                else:
                    print(ligne)
            if "ECRAN FAUX" in r.stdout:
                faux.append("écran")
            elif "ECRAN VRAI" not in r.stdout:
                muets.append("écran")
        if faux:
            print("VERDICT FAUX")
            return 1
        if muets:
            print(f"NON ABOUTI : {len(muets)} mesure(s) sans réponse")
            return 2
        print("VERDICT VRAI")
        return 0
    finally:
        for c in comptes:
            c.retirer_mail()
            c.supprimer()


if __name__ == "__main__":
    sys.exit(main())

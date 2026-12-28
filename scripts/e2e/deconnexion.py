#!/usr/bin/env python3
"""« Se déconnecter » de Mail, vu par une vraie personne, en préproduction (28/12/2026, fiche 109).

Un compte de test entre dans Mail avec sa session du Hub, se déconnecte par le menu : Mail ET le Hub doivent être fermés, sans second écran, et
revenir sur Mail ne doit pas le reconnecter. Une session sans id_token (ouverte avant le correctif) tombe sur la confirmation du Hub.
    python3 scripts/e2e/deconnexion.py [dossier des captures]
Sortie : 0 prouvé, 1 défaut, 2 non abouti. Le compte et l'espace sont supprimés à la fin, échec compris."""
import base64, json, os, subprocess, sys, tempfile

ICI = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, ICI)
import jeton_admin_hub  # noqa: E402
from hub_session import HUB_STAGING, MAIL_STAGING, CompteTest  # noqa: E402

COMMANDE = "D=$(mktemp -d) && cp scripts/e2e/deconnexion.mjs $D/ && cd $D && npm init -y >/dev/null && npm i --no-audit --no-fund playwright@1.60.0 >/dev/null 2>&1 && node deconnexion.mjs"


def cookies_hub(jar):
    """Les cookies du Hub, au format de Playwright : une vraie session, aucun mot de passe dans le navigateur."""
    return [{"name": c.name, "value": c.value, "url": HUB_STAGING, "httpOnly": True, "secure": True, "sameSite": "Lax"}
            for c in jar if "hub.staging" in c.domain and "session-token" in c.name]


def main():
    dossier = sys.argv[1] if len(sys.argv) > 1 else tempfile.mkdtemp(prefix="deconnexion-")
    os.makedirs(dossier, exist_ok=True)
    for nom in ("CLIENT_ID", "CLIENT_SECRET"):
        v = os.environ.get(f"NOTIFUSE_E2E_{nom}") or jeton_admin_hub._lire(f"NOTIFUSE_E2E_STAGING_{nom}", jeton_admin_hub.CREDS)
        if v:
            os.environ[f"NOTIFUSE_E2E_{nom}"] = v
    compte = None
    try:
        compte = CompteTest.creer("deconnexion")
        compte.ouvrir_mail()
        entree = {**os.environ, "COOKIES_HUB": json.dumps(cookies_hub(compte.jar)), "HUB_BASE": HUB_STAGING, "MAIL_BASE": MAIL_STAGING,
                  "ESPACE": compte.espace}
        r = subprocess.run(["lourd", "--navigateur", "--secrets", "COOKIES_HUB,HUB_BASE,MAIL_BASE,ESPACE", "--sans-deps", "bash", "-c", COMMANDE],
                           cwd=os.path.dirname(os.path.dirname(ICI)), stdout=subprocess.PIPE, text=True, timeout=1500, **{"env": entree})
        for ligne in r.stdout.splitlines():
            if ligne.startswith("CAPTURE "):
                _, nom, donnees = ligne.split(" ", 2)
                with open(os.path.join(dossier, nom + ".png"), "wb") as f:
                    f.write(base64.b64decode(donnees))
                print("capture", os.path.join(dossier, nom + ".png"))
            else:
                print(ligne)
        if "VERDICT VRAI" not in r.stdout and "VERDICT FAUX" not in r.stdout:
            print(f"NON ABOUTI : le navigateur n'a rien pu juger (code {r.returncode})")
            return 2
        return 0 if "VERDICT VRAI" in r.stdout else 1
    finally:
        if compte:
            compte.retirer_mail()
            compte.supprimer()


if __name__ == "__main__":
    sys.exit(main())

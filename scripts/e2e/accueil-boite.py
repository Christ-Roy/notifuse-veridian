#!/usr/bin/env python3
"""« Reliez la boîte qui enverra vos mails » vu par une vraie personne, en préproduction (27/12/2026).

Un compte de test du Hub et un espace neuf, sans boîte d'envoi : l'accueil s'ouvre seul, propose trois façons dans l'ordre, l'assistant se
charge, « Plus tard » laisse la bannière, le téléphone ne déborde pas. Le navigateur tourne par lourd (accueil-boite.mjs), en lecture seule.
    python3 scripts/e2e/accueil-boite.py [dossier des captures]
Sortie : 0 prouvé, 1 défaut, 2 non abouti. Le compte et l'espace sont supprimés à la fin, échec compris."""
import base64, os, subprocess, sys, tempfile

ICI = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, ICI)
import jeton_admin_hub  # noqa: E402
from hub_session import MAIL_STAGING, CompteTest  # noqa: E402

COMMANDE = "D=$(mktemp -d) && cp scripts/e2e/accueil-boite.mjs $D/ && cd $D && npm init -y >/dev/null && npm i --no-audit --no-fund playwright@1.60.0 >/dev/null 2>&1 && node accueil-boite.mjs"


def main():
    dossier = sys.argv[1] if len(sys.argv) > 1 else tempfile.mkdtemp(prefix="accueil-boite-")
    os.makedirs(dossier, exist_ok=True)
    for nom in ("CLIENT_ID", "CLIENT_SECRET"):  # compte de service de l'épreuve : environnement (CI), sinon le trousseau du bastion
        v = os.environ.get(f"NOTIFUSE_E2E_{nom}") or jeton_admin_hub._lire(f"NOTIFUSE_E2E_STAGING_{nom}", jeton_admin_hub.CREDS)
        if v:
            os.environ[f"NOTIFUSE_E2E_{nom}"] = v
    compte = None
    try:
        compte = CompteTest.creer("accueil")
        compte.ouvrir_mail()
        jeton, _ = compte.session_mail(f"/console/workspace/{compte.espace}")
        env = {**os.environ, "JETON": jeton, "MAIL_BASE": MAIL_STAGING, "ESPACE": compte.espace}
        r = subprocess.run(["lourd", "--navigateur", "--secrets", "JETON,MAIL_BASE,ESPACE", "--sans-deps", "bash", "-c", COMMANDE],
                           cwd=os.path.dirname(os.path.dirname(ICI)), env=env, stdout=subprocess.PIPE, text=True, timeout=1500)
        for ligne in r.stdout.splitlines():
            if ligne.startswith("CAPTURE "):
                _, nom, donnees = ligne.split(" ", 2)
                with open(os.path.join(dossier, nom + ".png"), "wb") as f:
                    f.write(base64.b64decode(donnees))
                print("capture", os.path.join(dossier, nom + ".png"))
            else:
                print(ligne)
        if "VERDICT " not in r.stdout:
            print(f"NON ABOUTI : le navigateur n'a pas rendu de verdict (code {r.returncode})")
            return 2
        return 0 if "VERDICT VRAI" in r.stdout else 1
    finally:
        if compte:
            compte.retirer_mail()
            compte.supprimer()


if __name__ == "__main__":
    sys.exit(main())

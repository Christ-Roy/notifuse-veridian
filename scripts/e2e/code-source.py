#!/usr/bin/env python3
"""Le lien « Code source » vu et cliqué par une vraie personne, en préproduction (fiche 140).

Un compte de test du Hub et un espace neuf : le lien est au pied de la console, à l'ordinateur et au téléphone, et un clic télécharge l'archive de
la version servie, comparée ici à celle de l'adresse publique. Le navigateur tourne par lourd (code-source.mjs), en lecture seule.
    python3 scripts/e2e/code-source.py [dossier des captures]
Sortie : 0 prouvé, 1 défaut, 2 non abouti. Le compte et l'espace sont supprimés à la fin, échec compris."""
import base64, hashlib, os, subprocess, sys, tempfile, urllib.request

ICI = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, ICI)
import jeton_admin_hub  # noqa: E402
from hub_session import MAIL_STAGING, UA, CompteTest  # noqa: E402

COMMANDE = "D=$(mktemp -d) && cp scripts/e2e/code-source.mjs $D/ && cd $D && npm init -y >/dev/null && npm i --no-audit --no-fund playwright@1.60.0 >/dev/null 2>&1 && node code-source.mjs"


def main():
    dossier = sys.argv[1] if len(sys.argv) > 1 else tempfile.mkdtemp(prefix="code-source-")
    os.makedirs(dossier, exist_ok=True)
    for nom in ("CLIENT_ID", "CLIENT_SECRET"):  # compte de service de l'épreuve : environnement (CI), sinon le trousseau du bastion
        v = os.environ.get(f"NOTIFUSE_E2E_{nom}") or jeton_admin_hub._lire(f"NOTIFUSE_E2E_STAGING_{nom}", jeton_admin_hub.CREDS)
        if v:
            os.environ[f"NOTIFUSE_E2E_{nom}"] = v
    compte = None
    try:
        compte = CompteTest.creer("source")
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
        with urllib.request.urlopen(urllib.request.Request(MAIL_STAGING + "/code-source.tar.gz", headers={"User-Agent": UA}), timeout=90) as f:
            meme = f"EMPREINTE {hashlib.sha256(f.read()).hexdigest()}" in r.stdout
        print("ok   " if meme else "FAUX ", "l'archive cliquée est celle de l'adresse publique")
        return 0 if meme and "VERDICT VRAI" in r.stdout else 1
    finally:
        if compte:
            compte.retirer_mail()
            compte.supprimer()


if __name__ == "__main__":
    sys.exit(main())

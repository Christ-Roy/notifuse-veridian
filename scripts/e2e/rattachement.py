#!/usr/bin/env python3
"""Se connecter à Mail par le Hub quand le compte Mail n'est pas encore relié, dans un vrai navigateur (02/01/2027, fiche 109).

En préproduction : un compte jetable, créé et supprimé ici. En PRODUCTION : un seul compte d'essai à nous (adresse en @test.veridian.site, prouvée
au Hub), jamais un compte client.
  1. son compte Mail est relié à une autre personne (identifiant inventé) : refus dit en clair, aucun jeton, le lien n'est pas remplacé ;
  2. son compte Mail n'a aucun lien : la personne entre dans son espace, et le lien posé est le sien ;
  3. le lien d'origine est remis quoi qu'il arrive, et aucun autre compte n'a bougé.
En production, le cas 1 laisse une ligne `connexion_hub_echec` : all-cron/notifuse/connexions-hub doit alerter dans les dix minutes, rang avertissement.
    python3 scripts/e2e/rattachement.py --preprod
    python3 scripts/e2e/rattachement.py --email <essai> --ws <espace> [--captures <dossier>]
Sortie : 0 prouvé, 1 défaut, 2 non abouti."""
import argparse
import base64
import json
import os
import re
import subprocess
import sys
import tempfile
import uuid

ICI = os.path.dirname(os.path.abspath(__file__))
KUBECTL = os.path.expanduser("~/.local/opt/k8s/kubectl")
sys.path.insert(0, ICI)
ENV = {**os.environ, "KUBECONFIG": os.path.expanduser("~/.kube/veridian.yaml")}
MAIL, HUB = "https://notifuse.app.veridian.site", "https://app.veridian.site"
PREPROD = False
COMMANDE = "D=$(mktemp -d) && cp scripts/e2e/rattachement.mjs $D/ && cd $D && npm init -y >/dev/null && npm i --no-audit --no-fund playwright@1.60.0 >/dev/null 2>&1 && node rattachement.mjs"


class NonAbouti(Exception):
    pass


def sql(requete, **v):
    """Base système, sur le maître. Les valeurs passent par des variables psql, jamais dans le texte."""
    if PREPROD:
        return lancer_sql(["-n", "notifuse-staging", "exec", "-i", "deploy/notifuse-staging-db", "--", "psql", "-U", "postgres"], requete, v)
    maitre = subprocess.run([KUBECTL, "-n", "bases", "get", "cluster", "pg-saas", "-o", "jsonpath={.status.currentPrimary}"], env=ENV, capture_output=True, text=True, timeout=30).stdout
    if not maitre:
        raise NonAbouti("maître de la base introuvable")
    return lancer_sql(["-n", "bases", "exec", "-i", maitre, "-c", "postgres", "--", "psql"], requete, v)


def lancer_sql(ou, requete, v):
    cmd = [KUBECTL, *ou, "-X", "-At", "-F|", "-v", "ON_ERROR_STOP=1", "-d", "notifuse_system"]
    for k, x in v.items():
        cmd += ["-v", f"{k}={x}"]
    r = subprocess.run(cmd, input=requete, env=ENV, capture_output=True, text=True, timeout=60)
    if r.returncode:
        raise NonAbouti("base : " + r.stderr.strip()[:200])
    return [ligne.split("|") for ligne in r.stdout.splitlines() if not re.match(r"^UPDATE \d+$", ligne)]


def lien(email):
    lignes = sql("select 'lien', coalesce(hub_user_id::text,'') from users where type='user' and email=:'e';", e=email)
    if len(lignes) != 1:
        raise NonAbouti(f"{len(lignes)} compte(s) pour cette adresse d'essai")
    return lignes[0][1]


def poser(email, valeur):
    sql("update users set hub_user_id = nullif(:'h','')::uuid where type='user' and email=:'e';", e=email, h=valeur)


def autres(email):
    """{compte: lien} de tous les autres. Comparé compte par compte : en préproduction, d'autres batteries en créent et en suppriment au même moment."""
    return {c: h for c, h in sql("select id, coalesce(hub_user_id::text,'') from users where type='user' and email<>:'e';", e=email)}


def naviguer(cas, session, espace, dossier):
    entree = {**os.environ, "COOKIES_HUB": session, "HUB_BASE": HUB, "MAIL_BASE": MAIL, "ESPACE": espace, "CAS": cas}
    r = subprocess.run(["lourd", "--navigateur", "--secrets", "COOKIES_HUB,HUB_BASE,MAIL_BASE,ESPACE,CAS", "--sans-deps", "bash", "-c", COMMANDE],
                       cwd=os.path.dirname(os.path.dirname(ICI)), stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, timeout=1500, env=entree)
    for ligne in r.stdout.splitlines():
        if ligne.startswith("CAPTURE "):
            _, nom, donnees = ligne.split(" ", 2)
            with open(os.path.join(dossier, nom + ".png"), "wb") as f:
                f.write(base64.b64decode(donnees))
            print("    capture", os.path.join(dossier, nom + ".png"))
        elif ligne.startswith(("ok ", "FAUX ", "VERDICT ", "arrivée ")):
            print("    " + ligne)
    if "VERDICT VRAI" not in r.stdout and "VERDICT FAUX" not in r.stdout:
        raise NonAbouti(f"{cas} : le navigateur n'a rien pu juger (code {r.returncode})")
    return "VERDICT VRAI" in r.stdout


def session_production(email):
    """La session du Hub du compte d'essai : fichier 0600, effacé aussitôt lu."""
    fd, fichier = tempfile.mkstemp(prefix="hub-", suffix=".json")
    os.close(fd)
    try:
        r = subprocess.run(["hub", "--env", "prod", "session-epreuve", email, "--cookie-fichier", fichier], capture_output=True, text=True, timeout=90)
        if r.returncode:
            raise NonAbouti("session du Hub refusée")
        with open(fichier, encoding="utf-8") as f:
            brut = json.load(f)
        return json.dumps(brut if isinstance(brut, list) else brut.get("cookies", [brut]))
    finally:
        os.remove(fichier)


def en_preproduction(dossier):
    global MAIL, HUB, PREPROD
    import jeton_admin_hub
    from deconnexion import cookies_hub
    from hub_session import HUB_STAGING, MAIL_STAGING, CompteTest
    for nom in ("CLIENT_ID", "CLIENT_SECRET"):
        v = os.environ.get(f"NOTIFUSE_E2E_{nom}") or jeton_admin_hub._lire(f"NOTIFUSE_E2E_STAGING_{nom}", jeton_admin_hub.CREDS)
        if v:
            os.environ[f"NOTIFUSE_E2E_{nom}"] = v
    MAIL, HUB, PREPROD = MAIL_STAGING, HUB_STAGING, True
    compte = CompteTest.creer("rattachement")
    try:
        compte.ouvrir_mail()
        return eprouver(compte.email, compte.espace, lambda: json.dumps(cookies_hub(compte.jar)), dossier)
    finally:
        compte.retirer_mail()
        compte.supprimer()


def main():
    a = argparse.ArgumentParser()
    a.add_argument("--preprod", action="store_true")
    a.add_argument("--email", default="")
    a.add_argument("--ws", default="")
    a.add_argument("--captures", default="")
    o = a.parse_args()
    dossier = o.captures or tempfile.mkdtemp(prefix="rattachement-")
    os.makedirs(dossier, exist_ok=True)
    if o.preprod:
        return en_preproduction(dossier)
    if not o.email.endswith("@test.veridian.site") or not o.ws.startswith("e2e"):
        sys.exit("refus : un compte d'essai à nous seulement")
    return eprouver(o.email, o.ws, lambda: session_production(o.email), dossier)


def eprouver(email, espace, ouvrir_session, dossier):
    faux, origine = [], ""

    def dire(ok, quoi):
        print(("OK  " if ok else "FAUX ") + quoi, flush=True)
        if not ok:
            faux.append(quoi)

    try:
        origine = lien(email)
        if not origine:
            raise NonAbouti("le compte d'essai n'a pas de lien d'origine à remettre")
        avant = autres(email)
        session = ouvrir_session()

        inconnu = str(uuid.uuid4())
        poser(email, inconnu)
        dire(naviguer("refus", session, espace, dossier), "1. compte relié à une autre personne : refus dit en clair, aucun jeton")
        dire(lien(email) == inconnu, "1. le lien existant n'est pas remplacé")

        poser(email, "")
        dire(naviguer("entree", session, espace, dossier), "2. compte sans lien : la personne entre dans son espace")
        dire(lien(email) == origine, "2. le lien posé est celui de cette personne")
        apres = autres(email)
        bouges = [c for c in avant if c in apres and apres[c] != avant[c]]
        print(f"    {len(avant)} autres comptes avant, {len(set(apres) - set(avant))} créé(s) et {len(set(avant) - set(apres))} supprimé(s) par d'autres entre-temps")
        dire(len(avant) > 0 and not bouges, "3. aucun autre compte n'a changé de lien" + (" : " + ", ".join(bouges) if bouges else ""))
    except (NonAbouti, subprocess.TimeoutExpired, OSError, ValueError) as e:
        print("NON ABOUTI :", str(e)[:250])
        return 2
    finally:
        if origine and lien(email) != origine:
            poser(email, origine)
            print("lien d'origine remis")
    print("VERDICT", "FAUX" if faux else "VRAI")
    return 1 if faux else 0


if __name__ == "__main__":
    sys.exit(main())

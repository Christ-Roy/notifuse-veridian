"""Mise en service d'un domaine d'envoi acheté, et tour planifié (fiche 121).

mettre_en_service(domaine, relais) enchaîne, sans rien refaire de ce qui existe déjà :
  1. Notifuse : domaine d'envoi de l'espace (clé DKIM) ;
  2. zone Cloudflare : DKIM, SPF -all, DMARC, MX vers Notifuse (`ops lease … -p "DNS Write" -z <domaine>`) ;
  3. relais : un compte SMTP propre au domaine (suivi par sasl_username), mot de passe aléatoire posé au coffre seul ;
  4. Notifuse : profil d'envoi HORS rotation et EN PAUSE (rien ne part avant la fin du vieillissement, 30 jours) ;
  5. valeurs-prod.yaml : domaine reçu par le MX Notifuse et surveillé par la tâche `domaines-envoi`, commit et push.
tour() : tâche du bastion (all-cron, toutes les 15 min). N'achète que si le parc est sous sa cible (parc.tsv, fixée par
Robert), au créneau tiré (règle 1), le premier nom libre et propre du vivier (règle 2). L'achat sonne : c'est le go.
"""
from __future__ import annotations

import json
import os
import re
import secrets
import string
import subprocess
import sys
import tempfile
from datetime import datetime, timedelta
from pathlib import Path

import domaines as d

DEPOT = d.ICI.parent.parent
VALEURS = DEPOT / "deploy/k8s/valeurs-prod.yaml"
VIVIER = d.ICI / "vivier.tsv"
PARC = d.ICI / "parc.tsv"
ETAT = Path(os.environ.get("DOMAINES_ETAT", Path.home() / "all-cron/_state/domaines-envoi.json"))
ESPACE = "robertbrunon"
# Relais Veridian : nœud k3s (étiquette veridian.site/noeud), hôte SMTP, domaine des comptes SASL.
RELAIS = {
    "ovh-dev": ("smtp.agence-veridian.fr", "agence-veridian.fr"),
    "nord": ("smtp.messagerie-nord-776.fr", "messagerie-nord-776.fr"),
}
KUBE = {**os.environ, "KUBECONFIG": str(Path.home() / ".kube/veridian.yaml"),
        "PATH": f"{Path.home()}/.local/opt/k8s:{os.environ.get('PATH', '')}"}


def sh(cmd: list[str], entree: str | None = None, env: dict | None = None) -> subprocess.CompletedProcess:
    return subprocess.run(cmd, input=entree, capture_output=True, text=True, env=env or os.environ)


def etape(nom: str, ok: bool, detail: str = "") -> bool:
    print(f"{'✓' if ok else '✗'} {nom}{' : ' + detail if detail else ''}")
    return ok


def domaine_notifuse(domaine: str) -> dict | None:
    r = sh(["notifuse-admin", "domains", ESPACE, "--json"])
    try:
        trouve = [o for o in _objets(json.loads(r.stdout)) if o.get("domain") == domaine and o.get("records")]
    except json.JSONDecodeError:
        return None
    if trouve:
        return trouve[0]
    r = sh(["notifuse-admin", "domains:add", ESPACE, "--domain", domaine, "--json"])
    try:
        return json.loads(r.stdout).get("domain")
    except json.JSONDecodeError:
        return None


def _objets(x):
    if isinstance(x, dict):
        yield x
        for v in x.values():
            yield from _objets(v)
    elif isinstance(x, list):
        for v in x:
            yield from _objets(v)


def ouvrir_en_lot(domaine: str) -> None:
    """UNE empreinte pour les accès oranges de la mise en service : la zone neuve (DNS) et le projet de la page (wrangler).
    L'achat, rouge et payant, reste seul (le coffre ne met jamais un rouge dans un lot, 24/12). Refus ou échec : chaque
    accès redemandera le sien, rien n'est perdu."""
    elements = [
        {"type": "lease", "fournisseur": "cloudflare", "portee": {"permissions": ["DNS Write"], "zones": [domaine]}},
        {"type": "lease", "fournisseur": "cloudflare", "portee": {"projet": d.etiquette(domaine)}},
    ]
    with tempfile.NamedTemporaryFile("w", suffix=".json", delete=False) as f:
        json.dump(elements, f)
    try:
        r = sh(["ops", "lot", "-r", f"mise en service du domaine d'envoi {domaine} : sa zone DNS et sa page (fiche 121)",
                "--elements", f.name])
    finally:
        os.unlink(f.name)
    etape("accès en lot (une empreinte)", r.returncode == 0, "" if r.returncode == 0 else "refusé ou échoué : un accès à la fois")


def poser_dns(domaine: str, notifuse: dict) -> bool:
    with tempfile.NamedTemporaryFile("w", suffix=".json", delete=False) as f:
        json.dump({k: v for k, v in notifuse.items() if k != "private_key"}, f)
    try:
        r = sh(["ops", "lease", "cloudflare", "-r", f"DNS mail du domaine d'envoi {domaine} (fiche 121)", "-p", "DNS Write",
                "-z", domaine, "--", sys.executable, str(d.ICI / "domaines.py"), "dns-poser", domaine, f.name])
    finally:
        os.unlink(f.name)
    print(r.stdout.strip())
    return r.returncode == 0


def compte_relais(domaine: str, relais: str) -> tuple[str, str | None]:
    """(utilisateur SASL, mot de passe s'il vient d'être créé, sinon None)."""
    _, dom_sasl = RELAIS[relais]
    user = f"envoi-{d.etiquette(domaine)}@{dom_sasl}"
    pod = sh(["kubectl", "-n", "mail-relay", "get", "pod", "-l", f"veridian.site/noeud={relais}", "-o", "name"], env=KUBE).stdout.split()
    if not pod:
        raise RuntimeError(f"relais {relais} introuvable dans k3s")
    comptes = sh(["kubectl", "-n", "mail-relay", "exec", pod[0], "--", "cut", "-d|", "-f1",
                  "/tmp/docker-mailserver/postfix-accounts.cf"], env=KUBE).stdout.split()
    if user in comptes:
        return user, None
    mdp = "".join(secrets.choice(string.ascii_letters + string.digits) for _ in range(32))
    r = sh(["kubectl", "-n", "mail-relay", "exec", "-i", pod[0], "--", "sh", "-c",
            f'read -r P; setup email add {user} "$P" >/dev/null 2>&1'], entree=mdp + "\n", env=KUBE)
    if r.returncode != 0:
        raise RuntimeError(f"création du compte {user} refusée par le relais")
    cle = "SMTP_ENVOI_" + re.sub(r"[^A-Z0-9]", "_", d.etiquette(domaine).upper())
    if sh(["ops", "magasin", "poser", "relais-mail", cle, "--coffre-seul"], entree=mdp).returncode != 0:
        raise RuntimeError(f"mot de passe de {user} non posé au coffre : compte créé, à reposer (ops magasin poser relais-mail {cle})")
    return user, mdp


def profil(domaine: str, relais: str, user: str, mdp: str | None) -> bool:
    nom = f"{d.etiquette(domaine)}-1"
    vue = sh(["notifuse-admin", "profiles:overview", ESPACE]).stdout
    if re.search(rf"^● {re.escape(nom)} ", vue, re.M):
        return etape("profil", True, f"{nom} existe déjà")
    if mdp is None:
        return etape("profil", False, f"compte {user} déjà là mais pas de profil : mot de passe au coffre, créer le profil à la main")
    with tempfile.NamedTemporaryFile("w", delete=False) as f:
        os.chmod(f.name, 0o600)
        f.write(mdp)
    try:
        r = sh(["notifuse-admin", "profiles:create", ESPACE, "--type", "smtp", "--name", nom, "--from-email", f"r.brunon@{domaine}",
                "--from-name", "Robert Brunon", "--host", RELAIS[relais][0], "--port", "587", "--user", user, "--secret-file", f.name])
    finally:
        os.unlink(f.name)
    try:
        ident = json.loads(r.stdout)["integration_id"]
    except (json.JSONDecodeError, KeyError):
        return etape("profil", False, "création refusée par Notifuse")
    pause = sh(["notifuse-admin", "profiles:pause", ESPACE, "--id", ident])
    return etape("profil", pause.returncode == 0, f"{nom} créé hors rotation et en pause ({ident})")


def page(domaine: str) -> bool:
    """Génère sites/<nom>/, le déploie (ops wrangler, projet du nom) et vérifie qu'il répond sur le domaine."""
    import urllib.request
    import sites
    dossier = sites.generer(domaine, datetime.now(d.PARIS).strftime("%d/%m/%Y"))
    r = subprocess.run(["ops", "wrangler", d.etiquette(domaine), "-r", f"page d'accueil du domaine d'envoi {domaine} (fiche 121)",
                        "--", "deploy"], cwd=dossier, capture_output=True, text=True)
    if r.returncode != 0:
        return etape("page", False, r.stdout[-300:] + r.stderr[-300:])
    fichiers = [str(dossier / "public"), str(dossier / "wrangler.toml"), str(dossier / "style.json")]
    sh(["git", "-C", str(DEPOT), "add", "--", *fichiers])
    sh(["git", "-C", str(DEPOT), "commit", "-q", "-m", f"[risk:low] domaines d'envoi : page d'accueil de {domaine}", "--", *fichiers])
    import time
    for _ in range(40):  # le certificat du domaine personnalisé met plusieurs minutes (harnwick, 27/12 : plus de 3 min)
        try:
            with urllib.request.urlopen(f"https://{domaine}/", timeout=15) as rep:
                if rep.status == 200:
                    return etape("page", True, f"https://{domaine}/ répond 200")
        except OSError:
            pass
        time.sleep(15)
    return etape("page", False, f"https://{domaine}/ ne répond pas encore (certificat ?) : relancer la veille plus tard")


def declarer_valeurs(domaine: str, selecteur: str) -> bool:
    """Ajoute le domaine au MX Notifuse et à la veille, dans valeurs-prod.yaml (une seule édition, puis commit du fichier seul)."""
    texte = VALEURS.read_text()
    neuf = d.ajouter_valeurs(texte, domaine, ESPACE, selecteur)
    if neuf == texte:
        return etape("valeurs-prod", True, "déjà déclaré")
    VALEURS.write_text(neuf)
    msg = (f"[risk:low] domaines d'envoi : {domaine} reçu par le MX Notifuse et surveillé (fiche 121)\n\n"
           "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>\n")
    c = sh(["git", "-C", str(DEPOT), "commit", "-q", "-F", "-", "--", str(VALEURS)], entree=msg)
    p = sh(["git", "-C", str(DEPOT), "push", "-q", "origin", "veridian"]) if c.returncode == 0 else c
    return etape("valeurs-prod", p.returncode == 0, "commité et poussé" if p.returncode == 0 else p.stderr[-300:])


def mettre_en_service(domaine: str, relais: str = "ovh-dev") -> int:
    if relais not in RELAIS:
        print(f"relais inconnu : {relais} (connus : {', '.join(RELAIS)})")
        return 2
    n = domaine_notifuse(domaine)
    if not etape("Notifuse, domaine d'envoi", bool(n), n and f"sélecteur {n.get('selector')}"):
        return 2
    ouvrir_en_lot(domaine)
    ok = etape("DNS", poser_dns(domaine, n))
    try:
        user, mdp = compte_relais(domaine, relais)
        etape("compte relais", True, f"{user}{' créé, mot de passe au coffre' if mdp else ' existe déjà'}")
        ok &= profil(domaine, relais, user, mdp)
    except RuntimeError as e:
        ok = etape("compte relais", False, str(e))
    ok &= page(domaine)
    ok &= declarer_valeurs(domaine, n["selector"])
    import time
    statut = None
    for _ in range(10):  # le DNS neuf met quelques minutes à être servi partout
        v = sh(["notifuse-admin", "domains:verify", ESPACE, "--id", n["id"], "--json"])
        try:
            dom = json.loads(v.stdout)
            dom = dom.get("domain", dom) if isinstance(dom.get("domain"), dict) else dom
            statut = (dom.get("status"), dom.get("complete"))
        except (json.JSONDecodeError, AttributeError):
            statut = None
        if statut == ("verified", True):
            break
        time.sleep(30)
    ok &= etape("vérification Notifuse", statut == ("verified", True), f"statut {statut} (DKIM, SPF, DMARC)")
    return 0 if ok else 1


def tour(maintenant: datetime | None = None) -> int:
    """Une passe de la tâche planifiée. Silencieuse quand il n'y a rien à faire."""
    t = (maintenant or datetime.now(d.PARIS)).astimezone(d.PARIS)
    if maintenant is None:  # passage planifié : la cible (parc.tsv) et le journal se lisent à jour de la branche
        sh(["git", "-C", str(DEPOT), "pull", "-q", "--ff-only", "origin", "veridian"])
    parc = {l[0]: int(l[1]) for l in d.lire_tsv(PARC)[1:] if l[0] in RELAIS}  # relais -> cible (Robert)
    achetes = d.achats()
    besoin = [(rel,) for rel, cible in parc.items() if sum(1 for a in achetes if a.get("relais") == rel) < cible]
    if not besoin:
        return 0
    etat = json.loads(ETAT.read_text()) if ETAT.exists() else {}
    creneau = datetime.fromisoformat(etat["creneau"]) if etat.get("creneau") else None
    if creneau is None or creneau < t - timedelta(hours=1) or d.verifier_creneau(creneau, achetes):
        creneau = d.proposer(achetes, t)
        ETAT.parent.mkdir(parents=True, exist_ok=True)
        ETAT.write_text(json.dumps({"creneau": creneau.isoformat()}))
        print(f"prochain achat possible : {creneau:%d/%m/%Y %H:%M} (parc sous sa cible : {besoin[0][0]})")
        return 0
    if t < creneau:
        return 0
    connus = d.domaines_connus()
    for nom in (l[0] for l in d.lire_tsv(VIVIER)):
        if not d.verifier_nom(nom, connus) and d.rdap_libre(nom):
            code = d.acheter(nom, relais=besoin[0][0])
            ETAT.unlink(missing_ok=True)
            if code == 0:
                return mettre_en_service(nom, besoin[0][0])
            return code
    print("ALERTE : vivier vide ou épuisé, ajouter des noms à scripts/domaines-envoi/vivier.tsv")
    return 1

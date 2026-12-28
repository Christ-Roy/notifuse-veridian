#!/usr/bin/env python3
"""Épreuve d'envoi bloquante (28/12/2026) : une version qui touche à l'envoi ne va pas en production avant d'avoir été vue, en préproduction,
face à un vrai mot de passe refusé (535). Un lot a failli partir sans : la promotion automatique n'attendait que la CI. Fiche 123.

L'épreuve a besoin du cluster. Ce dépôt est public : la CI n'en reçoit pas l'accès. Le bastion la joue donc, et pose son verdict sur le
commit (statut GitHub « epreuve-envoi ») ; la CI attend ce verdict.
  epreuve_envoi.py attendre SHA   en CI, avant « Deploy prod ». 0 : prouvé, ou l'envoi n'est pas touché. 1 : rouge, ou aucun verdict à temps.
  epreuve_envoi.py jouer          sur le bastion (all-cron notifuse/epreuve-envoi) : joue ce que la préproduction sert et n'a pas de verdict.
  epreuve_envoi.py --autotest
Un verdict vaut pour tout commit identique hors deploy/k8s/valeurs-*.yaml (la CI y commite la version déployée).
Passer outre, à la main seulement : workflow_dispatch avec sans_epreuve=true."""
import contextlib
import io
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time

CONTEXTE = "epreuve-envoi"
DEPOT = "Christ-Roy/notifuse-veridian"
ATTENTE = 45 * 60
# Ce qui décide d'un envoi, d'un essai ou d'une sortie de séquence, et l'épreuve elle-même.
TOUCHE = re.compile(r"^(internal/service/queue/|internal/service/(smtp|email|automation_|veridian_(email|automation|cold))|pkg/emailerror/"
                    r"|internal/veridian/(suppression|adressesmortes|replystop)/|internal/(domain|repository)/(email_queue|veridian_email|veridian_send)|scripts/e2e/(boite|autopause)|scripts/ci/epreuve_envoi)")


def git(*args, check=True):
    r = subprocess.run(["git", *args], capture_output=True, text=True)
    if check and r.returncode:
        raise RuntimeError(f"git {args[0]} : {r.stderr.strip()[:200]}")
    return r.stdout.strip() if r.returncode == 0 else None


def touches(fichiers):
    return sorted(f for f in fichiers if TOUCHE.match(f) and not f.endswith("_test.go"))


def concernes(sha):
    """Fichiers d'envoi qui séparent la production servie de ce commit."""
    m = re.search(r'tag:\s*"?v[\d.]+-veridian\.([0-9a-f]{7,40})', git("show", f"{sha}:deploy/k8s/valeurs-prod.yaml"))
    if not m:
        raise RuntimeError("version de production illisible dans deploy/k8s/valeurs-prod.yaml")
    return touches(git("diff", "--name-only", m[1], sha).splitlines())


def jumeaux(sha):
    """Ce commit et ses ancêtres directs au même contenu, versions déployées mises à part."""
    out = []
    for c in git("rev-list", "--first-parent", "-n", "12", sha).splitlines():
        if git("diff", "--name-only", c, sha, "--", ".", ":(exclude)deploy/k8s/valeurs-*.yaml"):
            break
        out.append(c)
    return out


def verdict(sha):
    for c in jumeaux(sha):
        r = subprocess.run(["gh", "api", f"repos/{DEPOT}/commits/{c}/statuses"], capture_output=True, text=True)
        if r.returncode:
            raise RuntimeError(f"statuts illisibles : {r.stderr.strip()[:200]}")
        for s in json.loads(r.stdout):  # du plus récent au plus ancien
            if s["context"] == CONTEXTE:
                return s["state"], s["description"] or ""
    return None, ""


def poser(sha, etat, texte):
    subprocess.run(["gh", "api", "-X", "POST", f"repos/{DEPOT}/statuses/{sha}", "-f", f"state={etat}", "-f", f"context={CONTEXTE}", "-f", f"description={texte[:138]}"],
                   check=True, capture_output=True)


def attendre(sha):
    if os.environ.get("SANS_EPREUVE") == "true":
        print("::warning::épreuve d'envoi SAUTÉE à la main (sans_epreuve=true)")
        return 0
    f = concernes(sha)
    if not f:
        print("Rien de l'envoi ne change par rapport à la production : épreuve non requise.")
        return 0
    print(f"{len(f)} fichier(s) d'envoi changent ({', '.join(f[:6])}) : le verdict du bastion est requis.")
    fin = time.time() + ATTENTE
    dernier = None
    while True:
        etat, texte = verdict(sha)
        if etat != dernier:
            print(f"{time.strftime('%H:%M:%S')} {etat or 'aucun verdict'} {texte}", flush=True)
            dernier = etat
        if etat == "success":
            return 0
        if etat == "failure":
            print("::error::épreuve d'envoi ROUGE : la production ne reçoit pas cette version")
            return 1
        if time.time() > fin:
            print("::error::épreuve d'envoi NON ABOUTIE : aucun verdict. Sur le bastion : all-cron logs notifuse/epreuve-envoi")
            return 1
        time.sleep(30)


def servie():
    r = subprocess.run([os.path.expanduser("~/.local/opt/k8s/kubectl"), "--kubeconfig", os.path.expanduser("~/.kube/veridian.yaml"), "-n", "notifuse-staging", "get",
                        "deploy", "notifuse-staging-notifuse", "-o", "jsonpath={.spec.template.spec.containers[*].image}"], capture_output=True, text=True)
    m = re.search(r"veridian\.([0-9a-f]{7,40})", r.stdout)  # l'image, pas l'adresse : lire l'adresse réveillerait la préproduction
    if not m:
        raise RuntimeError(f"version de préproduction illisible : {r.stderr.strip()[:200]}")
    return m[1]


def jouer():
    git("fetch", "-q", "origin", "veridian")
    sha = git("rev-parse", servie() + "^{commit}")
    etat, texte = verdict(sha)
    if etat in ("success", "failure") or not concernes(sha):
        return 0
    essais = int((re.search(r"essai (\d+)", texte) or [0, 0])[1])
    if etat == "error" and essais >= 3:
        return 0  # déjà signalé trois fois « non abouti » ; la CI le dira
    print(f"épreuve d'envoi sur {sha[:9]}, essai {essais + 1}", flush=True)
    poser(sha, "pending", f"épreuve en cours sur le bastion (essai {essais + 1})")
    d = tempfile.mkdtemp(prefix="epreuve-")
    try:
        # Le banc de la version éprouvée, pas celui de l'arbre de travail.
        a = subprocess.run(["git", "archive", sha, "scripts/e2e"], capture_output=True, check=True)
        subprocess.run(["tar", "x", "-C", d], input=a.stdout, check=True)
        r = subprocess.run([sys.executable, "scripts/e2e/boite-refusee.py"], cwd=d, env={**os.environ, "EPREUVE_RAPIDE": "1"}, capture_output=True, text=True, timeout=ATTENTE - 300)
        code, sortie = r.returncode, r.stdout + r.stderr
    except (subprocess.SubprocessError, OSError) as e:
        code, sortie = 2, f"NON ABOUTI : {type(e).__name__}"
    finally:
        shutil.rmtree(d, ignore_errors=True)
    print(sortie)
    vues, rouges = len(re.findall(r"^(?:OK|ÉCHEC)\b", sortie, re.M)), re.findall(r"^ÉCHEC\s+(.*)", sortie, re.M)
    if code == 0 and vues >= 7:
        poser(sha, "success", f"{vues} cases vertes, vrai 535 en préproduction")
    elif code == 1 and rouges:
        poser(sha, "failure", f"{len(rouges)} case(s) rouge(s) : {rouges[0]}")
    else:
        poser(sha, "error", f"non abouti (essai {essais + 1}) : {(re.search('NON ABOUTI : (.*)', sortie) or [0, 'voir le journal'])[1]}")
        return 2
    return 0 if code == 0 else 1


def autotest():
    ok = touches(["internal/service/queue/worker.go", "docs/x.md", "internal/service/queue/worker_test.go", "console/src/a.tsx", "internal/service/smtp_service.go"])
    assert ok == ["internal/service/queue/worker.go", "internal/service/smtp_service.go"], ok
    global verdict, concernes, ATTENTE
    vrais, pause = (verdict, concernes, ATTENTE), time.sleep
    time.sleep = lambda s: None
    try:
        for suite, touche, want in (([("success", "")], ["x"], 0), ([("failure", "")], ["x"], 1), ([(None, ""), ("pending", ""), ("success", "")], ["x"], 0), ([(None, "")], [], 0)):
            it = iter(suite)
            verdict, concernes = (lambda sha, it=it: next(it)), (lambda sha, t=touche: t)
            with contextlib.redirect_stdout(io.StringIO()):  # ses « ::error:: » passeraient pour ceux de la CI
                rendu = attendre("x")
            assert rendu == want, (suite, want)
        ATTENTE, verdict = -1, lambda sha: ("error", "")
        concernes = lambda sha: ["x"]
        with contextlib.redirect_stdout(io.StringIO()):
            rendu = attendre("x")
        assert rendu == 1, "aucun verdict à temps : jamais un feu vert"
    finally:
        (verdict, concernes, ATTENTE), time.sleep = vrais, pause
    print("autotest vert")
    return 0


if __name__ == "__main__":
    geste = sys.argv[1] if len(sys.argv) > 1 else ""
    try:
        if geste == "attendre" and len(sys.argv) == 3:
            sys.exit(attendre(sys.argv[2]))
        if geste in ("jouer", "--autotest"):
            sys.exit(jouer() if geste == "jouer" else autotest())
    except RuntimeError as e:
        print(f"NON ABOUTI : {e}")
        sys.exit(1 if geste == "attendre" else 2)
    print(__doc__)
    sys.exit(2)

#!/usr/bin/env python3
"""promotion-dependances.py : la CI de `veridian`, relancée par la fusion automatique d'une PR Dependabot, peut-elle
promouvoir la prod sans humain ? (chantier « patch auto », Robert 11/12/2026)

Oui seulement si :
  1. le run est un workflow_dispatch sur refs/heads/veridian lancé par github-actions[bot] (la fusion automatique) ;
  2. le commit de tête est un commit Dependabot (auteur dependabot[bot]) ;
  3. chaque commit entre ce que la prod SERT (/api/version, git_sha) et la tête est lui-même promouvable seul :
     `[risk:low]` en première ligne, commit Dependabot, ou ne touche que des chemins ignorés par la CI (doc, todo).
Sinon un commit 🔴 en attente de go partirait en prod caché derrière une mise à jour de dépendance.

Sortie : `ok=true|false` et `raison=...` (format GITHUB_OUTPUT). Codes : 0 décidé (oui ou non), 2 NON ABOUTI (mesure
impossible : prod injoignable, API GitHub muette) ; le job traite 2 comme « non ».
"""
import fnmatch
import json
import os
import subprocess
import sys
import urllib.request

DEPENDABOT = "dependabot[bot]"
FUSION = "github-actions[bot]"
# Mêmes motifs que `paths-ignore` de veridian-ci.yml : ces commits ne déploient rien.
IGNORES = ["*.md", "docs/*", "todo/*", "CHANGELOG.md", "runbooks/*", "plans/*"]


def chemin_ignore(f):
    return any(fnmatch.fnmatch(f, m) for m in IGNORES)


def commit_sur(c):
    """c = {sha, auteur, sujet, fichiers}. Vrai si ce commit pourrait partir en prod seul."""
    sujet = (c["sujet"] or "").splitlines()[0] if c["sujet"] else ""
    if "[risk:low]" in sujet:
        return True
    if c["auteur"] == DEPENDABOT:
        return True
    return bool(c["fichiers"]) and all(chemin_ignore(f) for f in c["fichiers"])


def decider(evenement, ref, acteur, commits):
    """commits : du plus ancien au plus récent, ceux qui sont dans la tête et pas dans la prod. Retourne (ok, raison)."""
    if evenement != "workflow_dispatch" or ref != "refs/heads/veridian" or acteur != FUSION:
        return False, f"pas une relance de la fusion automatique ({evenement} {ref} par {acteur})"
    if not commits:
        return False, "la prod sert déjà ce commit"
    tete = commits[-1]
    if tete["auteur"] != DEPENDABOT:
        return False, f"tête {tete['sha'][:8]} pas Dependabot ({tete['auteur']})"
    for c in commits[:-1]:
        if not commit_sur(c):
            return False, f"{c['sha'][:8]} « {c['sujet'].splitlines()[0][:60]} » attend une promotion humaine"
    return True, f"{len(commits)} commit(s) sûrs entre la prod et {tete['sha'][:8]}"


def gh(*args):
    return json.loads(subprocess.check_output(["gh", "api", *args], text=True))


def mesurer(depot, tete, url_version):
    with urllib.request.urlopen(url_version, timeout=15) as r:
        prod = json.load(r)["git_sha"]
    cmp = gh(f"repos/{depot}/compare/{prod}...{tete}")
    if cmp.get("behind_by", 0):
        raise RuntimeError(f"la prod {prod[:8]} n'est pas un ancêtre de {tete[:8]}")
    commits = []
    for c in cmp["commits"]:
        detail = gh(f"repos/{depot}/commits/{c['sha']}")
        commits.append({
            "sha": c["sha"],
            "auteur": (c.get("author") or {}).get("login", ""),
            "sujet": c["commit"]["message"],
            "fichiers": [f["filename"] for f in detail.get("files", [])],
        })
    return commits


def main():
    e = os.environ
    try:
        commits = []
        if e.get("GITHUB_EVENT_NAME") == "workflow_dispatch" and e.get("GITHUB_ACTOR") == FUSION:
            commits = mesurer(e["GITHUB_REPOSITORY"], e["GITHUB_SHA"],
                              e.get("URL_VERSION", "https://notifuse.app.veridian.site/api/version"))
        ok, raison = decider(e.get("GITHUB_EVENT_NAME", ""), e.get("GITHUB_REF", ""), e.get("GITHUB_ACTOR", ""), commits)
        rc = 0
    except Exception as x:  # noqa: BLE001 — toute mesure ratée = NON ABOUTI, jamais un oui
        ok, raison, rc = False, f"NON ABOUTI : {x}", 2
    print(f"ok={'true' if ok else 'false'}")
    print(f"raison={raison}")
    return rc


if __name__ == "__main__":
    sys.exit(main())

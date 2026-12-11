#!/usr/bin/env python3
"""Tout domaine de suivi déclaré dans iac/*/workspace.yaml (veridian_tracking_domain) a son routeur Traefik dans
deploy/notifuse.nomad.hcl. Pourquoi : le 08/11/2026 la reprise du jobspec a perdu le routeur de track.agences-veridian.fr ;
pixel et clics des prospects en 404 pendant un mois, vu le 11/12 par une autre session.
Codes : 0 vert, 1 domaine sans routeur, 2 non abouti (aucun domaine lu : rien n'est prouvé). --selftest : le détecteur
échoue sur un jobspec sans routeur et passe avec."""
import glob, os, re, sys

RACINE = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
DOMAINE = re.compile(r"^\s*veridian_tracking_domain:\s*['\"]?([A-Za-z0-9.-]+)", re.M)


def domaines(textes):
    return sorted({d for t in textes for d in DOMAINE.findall(t)})


def manquants(doms, jobspec):
    hotes = set(re.findall(r"traefik\.http\.routers\.[^.]+\.rule=Host\(`([^`]+)`\)", jobspec))
    return [d for d in doms if d not in hotes]


def selftest():
    iac = ["  veridian_tracking_domain: track.exemple.fr   # commentaire"]
    sans = '"traefik.http.routers.web.rule=Host(`app.exemple.fr`)"'
    avec = sans + '\n"traefik.http.routers.trk.rule=Host(`track.exemple.fr`)"'
    ok = manquants(domaines(iac), sans) == ["track.exemple.fr"] and manquants(domaines(iac), avec) == []
    print("SELFTEST OK" if ok else "SELFTEST ÉCHEC")
    return 0 if ok else 1


def main():
    if sys.argv[1:] == ["--selftest"]:
        return selftest()
    textes = [open(p).read() for p in glob.glob(os.path.join(RACINE, "iac", "*", "workspace.yaml"))]
    doms = domaines(textes)
    if not doms:
        print("NON ABOUTI : aucun veridian_tracking_domain lu dans iac/*/workspace.yaml")
        return 2
    jobspec = open(os.path.join(RACINE, "deploy", "notifuse.nomad.hcl")).read()
    m = manquants(doms, jobspec)
    if m:
        print("ROUGE : domaine(s) de suivi sans routeur Traefik dans deploy/notifuse.nomad.hcl : " + ", ".join(m))
        return 1
    print(f"VERT : {len(doms)} domaine(s) de suivi routé(s) : " + ", ".join(doms))
    return 0


if __name__ == "__main__":
    sys.exit(main())

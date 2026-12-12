#!/usr/bin/env python3
"""Tout chemin de variable Nomad lu par un jobspec (nomadVar, nomadVarExists, nomadVarList) doit être lisible par
l'identité du job : nomad/jobs/<job>, nomad/jobs/<job>/<groupe> ou nomad/jobs/<job>/<groupe>/<tâche>.
Pourquoi : le 12/12/2026, nomad/jobs/notifuse/oidc (ni groupe ni tâche) a rendu 403 au gabarit, la tâche n'a jamais
démarré et le déploiement prod est reparti en arrière (délai de progression dépassé). Le staging, sans ce chemin, passait.
Usage : check-nomad-var-paths.py <jobspec>... | --selftest. Codes : 0 vert, 1 chemin illisible, 2 non abouti."""
import re, sys

VAR = re.compile(r'nomadVar(?:Exists|List)?\s+"([^"]+)"')


def chemins_permis(texte):
    job = re.search(r'^\s*job\s+"([^"]+)"', texte, re.M)
    if not job:
        return None
    j = job.group(1)
    permis = {f"nomad/jobs/{j}"}
    groupe = None
    for ligne in texte.splitlines():
        g = re.match(r'^\s*group\s+"([^"]+)"', ligne)
        if g:
            groupe = g.group(1)
            permis.add(f"nomad/jobs/{j}/{groupe}")
            continue
        t = re.match(r'^\s*task\s+"([^"]+)"', ligne)
        if t and groupe:
            permis.add(f"nomad/jobs/{j}/{groupe}/{t.group(1)}")
    return permis


def illisibles(texte):
    permis = chemins_permis(texte)
    if permis is None:
        return None
    return sorted({p for p in VAR.findall(texte) if p not in permis})


def selftest():
    spec = 'job "app" {\n  group "web" {\n    task "srv" {\n'
    bon = spec + '{{ with nomadVar "nomad/jobs/app/web/srv" }}{{ end }} {{ nomadVarExists "nomad/jobs/app" }}'
    mauvais = spec + '{{ with nomadVar "nomad/jobs/app/oidc" }}{{ end }}'
    ok = illisibles(bon) == [] and illisibles(mauvais) == ["nomad/jobs/app/oidc"] and illisibles("rien") is None
    print("SELFTEST OK" if ok else "SELFTEST ÉCHEC")
    return 0 if ok else 1


def main(args):
    if args == ["--selftest"]:
        return selftest()
    if not args:
        print(__doc__)
        return 2
    rc = 0
    for chemin in args:
        texte = open(chemin).read()
        m = illisibles(texte)
        if m is None:
            print(f"NON ABOUTI : {chemin} : aucun bloc job lu")
            return 2
        if m:
            print(f"ROUGE : {chemin} : chemin(s) de variable illisible(s) par le job : " + ", ".join(m))
            rc = 1
    if rc == 0:
        print("VERT : chemins de variables Nomad lisibles par leur job")
    return rc


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))

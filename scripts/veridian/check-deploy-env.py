#!/usr/bin/env python3
"""check-deploy-env.py : rend le gabarit d'environnement des jobs Notifuse avec des valeurs factices et vérifie
les clés du classifieur (fiche 104). Garde-fou du bug du 01/12/2026 : URL et jeton rendus sur une même ligne
(« CLASSIFIEUR_URL=…CLASSIFIEUR_TOKEN=… ») parce que le gabarit n'avait pas de retour à la ligne.

Moteur : sous-ensemble de consul-template utilisé par les deploy/*.nomad.hcl (with/if/end, nomadVar,
nomadVarExists, .CLE). Une balise hors de ce sous-ensemble = rc 2 (non abouti), jamais un vert silencieux.

Rc : 0 vert, 1 rouge (bloque), 2 non abouti. Usage : check-deploy-env.py FICHIER... | --selftest
"""
import re
import sys

PROD_PATH = "nomad/jobs/notifuse"
# Valeurs factices : jamais de secret réel dans ce dépôt.
PROD_CLASSIF = {"CLASSIFIEUR_URL": "http://10.0.0.1:8098", "CLASSIFIEUR_TOKEN": "jeton-factice"}
VARS = {PROD_PATH: PROD_CLASSIF, "nomad/jobs/notifuse-staging": {}}
TAG = re.compile(r"\{\{\s*(.*?)\s*\}\}")
CLE = re.compile(r"CLASSIFIEUR_[A-Z]+=")


class NonAbouti(Exception):
    pass


def lookup(ctx, key):
    if ctx is None:
        raise NonAbouti(f"clé .{key} hors de tout nomadVar")
    if key in ctx:
        return ctx[key]
    if key.startswith("CLASSIFIEUR_"):
        return None  # absente : rien ne s'imprime, la ligne n'existe pas
    return "x"  # autres clés : valeur neutre, hors de notre périmètre


def render(text):
    out = []
    stack = [{"kind": "root", "active": True, "ctx": None}]
    pos = 0
    for m in TAG.finditer(text):
        if stack[-1]["active"]:
            out.append(text[pos:m.start()])
        pos = m.end()
        tag = m.group(1).strip()
        cur = stack[-1]
        parent_active = cur["active"]
        if tag.startswith("with nomadVar "):
            path = tag.split('"')[1]
            if parent_active and path not in VARS:
                raise NonAbouti(f"nomadVar {path} non modélisée")
            stack.append({"kind": "with", "active": parent_active, "ctx": VARS.get(path, {})})
        elif tag.startswith("if nomadVarExists "):
            path = tag.split('"')[1]
            stack.append({"kind": "if", "active": parent_active and path in VARS, "ctx": cur["ctx"]})
        elif tag.startswith("if ."):
            key = tag[4:].strip()
            val = lookup(cur["ctx"], key) if parent_active else None
            stack.append({"kind": "if", "active": parent_active and bool(val), "ctx": cur["ctx"]})
        elif tag == "end":
            if len(stack) == 1:
                raise NonAbouti("end sans ouverture")
            stack.pop()
        elif tag.startswith("."):
            if parent_active:
                val = lookup(cur["ctx"], tag[1:].strip())
                if val is None:
                    raise NonAbouti(f"{tag} rendu alors qu'il est absent")
                out.append(str(val))
        else:
            raise NonAbouti(f"balise non modélisée : {{{{ {tag} }}}}")
    if len(stack) != 1:
        raise NonAbouti("with/if non fermé")
    out.append(text[pos:])
    return "".join(out)


def verdict(path, text):
    """Rend et juge un fichier. Retourne (rc, message)."""
    try:
        rendu = render(text)
    except NonAbouti as e:
        return 2, f"{path} : non abouti ({e})"
    lignes = rendu.split("\n")
    for ligne in lignes:
        if len(CLE.findall(ligne)) > 1:
            return 1, f"{path} : deux clés du classifieur sur la même ligne : {ligne!r}"
    attendues = {"CLASSIFIEUR_URL=http://10.0.0.1:8098", "CLASSIFIEUR_TOKEN=jeton-factice"}
    presentes = {l for l in lignes if l.startswith("CLASSIFIEUR_")}
    if "staging" in path:
        if presentes:
            return 1, f"{path} : clés du classifieur attendues absentes (staging), rendu : {sorted(presentes)}"
        return 0, f"{path} : staging sans clés, rien rendu, sans erreur"
    if presentes != attendues:
        return 1, f"{path} : rendu attendu {sorted(attendues)}, obtenu {sorted(presentes)}"
    return 0, f"{path} : URL et jeton chacun sur sa ligne"


def selftest():
    bug = (
        '{{ with nomadVar "nomad/jobs/notifuse" }}{{ if .CLASSIFIEUR_URL }}CLASSIFIEUR_URL={{ .CLASSIFIEUR_URL }}{{ end }}'
        '{{ if .CLASSIFIEUR_TOKEN }}CLASSIFIEUR_TOKEN={{ .CLASSIFIEUR_TOKEN }}{{ end }}{{ end }}\n'
    )
    ok = (
        '{{ with nomadVar "nomad/jobs/notifuse" }}{{ if .CLASSIFIEUR_URL }}\nCLASSIFIEUR_URL={{ .CLASSIFIEUR_URL }}{{ end }}'
        '{{ if .CLASSIFIEUR_TOKEN }}\nCLASSIFIEUR_TOKEN={{ .CLASSIFIEUR_TOKEN }}{{ end }}{{ end }}\n'
    )
    rc_bug, _ = verdict("selftest-prod-bogue", bug)
    rc_ok, _ = verdict("selftest-prod-ok", ok)
    rc_stg, _ = verdict("selftest-staging-ok", ok.replace("nomad/jobs/notifuse\"", "nomad/jobs/notifuse-staging\""))
    if rc_bug != 1 or rc_ok != 0 or rc_stg != 0:
        print(f"selftest ROUGE : bogue={rc_bug} ok={rc_ok} staging={rc_stg}")
        return 1
    print("selftest VERT : bogue détecté, correct accepté, staging sans clé accepté")
    return 0


def main(args):
    if args == ["--selftest"]:
        return selftest()
    if not args:
        print("usage : check-deploy-env.py FICHIER... | --selftest", file=sys.stderr)
        return 2
    pire = 0
    for p in args:
        with open(p, encoding="utf-8") as f:
            rc, msg = verdict(p, f.read())
        print(("OK  " if rc == 0 else "ROUGE " if rc == 1 else "NON ABOUTI ") + msg)
        if rc == 1 or (rc == 2 and pire == 0):
            pire = rc
    return pire


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))

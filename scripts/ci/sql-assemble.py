#!/usr/bin/env python3
"""Refuse tout nouvel assemblage de SQL non déclaré (parente, 01/01/2027).

Un texte SQL où une valeur est collée (Sprintf %s, %v, %q, ou concaténation) est dangereux dès que la valeur vient de dehors. Les endroits connus sont
dans sql-assemble.txt ; ceux qui peuvent recevoir un texte de dehors ont été vérifiés le 01/01/2027. Un endroit nouveau ou modifié arrête la poussée et la CI :
  1. passer la valeur en paramètre ($1) : rien à déclarer ;
  2. sinon (nom de table, colonne, DDL) : la valeur est une constante du code, ou contrôlée par un format strict juste avant ; puis `--declarer`.
La clé est le fichier, le texte et la valeur, jamais la ligne. Recherche par motif : un SQL assemblé autrement peut lui échapper.
Sortie : 0 rien de neuf, 1 un endroit non déclaré, 2 non abouti.   Usage : sql-assemble.py [--declarer | --autotest]"""
import pathlib
import re
import sys

RACINE = pathlib.Path(__file__).resolve().parents[2]
LISTE = pathlib.Path(__file__).with_suffix(".txt")
DOSSIERS = ("internal", "pkg", "cmd")
HORS = ("/testpg/", "/mailboxtest/", "/foldertest/", "/mocks/")
MOTS = re.compile(r"\b(SELECT|INSERT INTO|UPDATE|DELETE FROM|FROM|WHERE|ORDER BY|JOIN|DROP|CREATE|ALTER|GRANT|REVOKE|TRUNCATE|AND|LIMIT|GROUP BY|HAVING|VALUES|"
                  r"INTERVAL|LIKE|RETURNING)\b")
TEXTE = r'(`[^`]*`|"(?:[^"\\\n]|\\.)*")'
FORMAT = re.compile(r"Sprintf\(\s*" + TEXTE + r"\s*,([^;{}]*?)\)\s*(?:\n|,|\)|;|\+)", re.S)
COLLE = re.compile(TEXTE + r"\s*\+\s*([A-Za-z_][\w.\[\]()]*)")


def assemblages(source):
    """(position, texte, valeur) de chaque assemblage d'un fichier Go."""
    for m in FORMAT.finditer(source):
        if re.search(r"%(\[\d+\])?[svq]", m[1]) and MOTS.search(m[1]):
            yield m.start(), m[1], m[2]
    for m in COLLE.finditer(source):
        if MOTS.search(m[1]):
            yield m.start(), m[1], m[2]


def releve():
    vus = {}
    for d in DOSSIERS:
        for p in sorted((RACINE / d).rglob("*.go")):
            nom = p.relative_to(RACINE).as_posix()
            if nom.endswith("_test.go") or any(h in "/" + nom for h in HORS):
                continue
            s = p.read_text(encoding="utf-8")
            for pos, texte, valeur in assemblages(s):
                cle = f"{nom} | {' '.join(texte.split())} | {' '.join(valeur.split())}"
                vus.setdefault(cle, s.count("\n", 0, pos) + 1)
    return vus


def autotest():
    for bon in ('db.Exec("DROP TABLE " + nom)', 'fmt.Sprintf("SELECT %s FROM t", col)', 'fmt.Sprintf(`DELETE FROM t\n WHERE id = \'%s\'`, id)',
                '`SELECT 1 FROM t WHERE a = ` + x'):
        assert list(assemblages(bon + "\n")), "non vu : " + bon
    for rien in ('db.Query("SELECT a FROM t WHERE id = $1", id)', 'fmt.Sprintf("$%d", n)', 'fmt.Sprintf("bonjour %s", nom)', 'fmt.Sprintf("SELECT 1 LIMIT %d", n)'):
        assert not list(assemblages(rien + "\n")), "vu à tort : " + rien


def main():
    autotest()
    if sys.argv[1:] == ["--autotest"]:
        print("AUTOTEST OK")
        return 0
    vus = releve()
    if len(vus) < 50:
        print(f"NON ABOUTI : {len(vus)} assemblage(s) lus, la recherche ne voit plus le code", file=sys.stderr)
        return 2
    if sys.argv[1:] == ["--declarer"]:
        LISTE.write_text("\n".join(sorted(vus)) + "\n", encoding="utf-8")
        print(f"{len(vus)} assemblages déclarés")
        return 0
    connus = set(LISTE.read_text(encoding="utf-8").splitlines())
    neufs = [(c, l) for c, l in vus.items() if c not in connus]
    for c, l in neufs:
        nom, texte, valeur = c.split(" | ", 1)[0], c.split(" | ", 1)[1][:150], c.rsplit(" | ", 1)[1][:80]
        print(f"✗ {nom}:{l} : {texte}\n    valeur collée : {valeur}")
    if neufs:
        print(f"\n{len(neufs)} assemblage(s) de SQL non déclaré(s). Passez la valeur en paramètre ($1). Impossible (nom de table, DDL) : contrôlez-la par un "
              "format strict, puis `python3 scripts/ci/sql-assemble.py --declarer`.")
        return 1
    print(f"sql-assemble : {len(vus)} assemblages, tous déclarés")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, UnicodeDecodeError, AssertionError) as e:
        print(f"NON ABOUTI : {e}", file=sys.stderr)
        sys.exit(2)

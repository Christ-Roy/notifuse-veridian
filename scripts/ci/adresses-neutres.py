#!/usr/bin/env python3
"""Les adresses e-mail de ce dépôt sont inventées, et cela se voit : domaine réservé aux exemples (.example, .test, example.com, exemple.fr) ou à nous.

Toute autre adresse doit être déclarée, par son empreinte, dans adresses-neutres.txt. Le contrôle lit tout le dépôt suivi par git, sauf samples/.
    adresses-neutres.py              0 : rien à dire, 1 : adresse non déclarée, 2 : non abouti
    adresses-neutres.py --declarer   ajoute celles d'aujourd'hui, en les montrant : à relire une par une, chacune doit être inventée
    adresses-neutres.py --autotest   le contrôle refuse bien ce qu'il doit refuser"""
import hashlib
import os
import re
import subprocess
import sys

ICI = os.path.dirname(os.path.abspath(__file__))
RACINE, LISTE = os.path.join(ICI, "..", ".."), os.path.join(ICI, "adresses-neutres.txt")
ADRESSE = re.compile(r"[A-Za-z0-9._%+'-]+@(?:[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z]{2,24}\b")
RESERVES = re.compile(r"(^|\.)(example|test|invalid|localhost|local|internal)$|(^|\.)(example|exemple)\.(com|org|net|fr)$|"
                      r"(^|\.)(veridian\.site|veridian\.fr|agences?-veridian\.fr|messagerie-nord-776\.fr|notifuse\.com)$|^(users\.noreply\.github\.com|noreply\.github\.com|anthropic\.com)$")
FICHIERS = re.compile(r"\.(png|jpe?g|svg|gif|webp|css|scss|js|mjs|ts|tsx|json|ya?ml|md|html|so|dylib|map|service|timer)$")


def empreinte(a):
    return hashlib.sha256(a.encode()).hexdigest()


def adresses(texte):
    for a in ADRESSE.findall(texte):
        a = a.strip(".'").lower()
        domaine = a.rsplit("@", 1)[1]
        if not RESERVES.search(domaine) and not FICHIERS.search(domaine):
            yield a


def depot():
    vues = {}
    fichiers = subprocess.run(["git", "-C", RACINE, "ls-files", "-z"], capture_output=True, text=True, check=True).stdout.split("\0")
    for f in fichiers:
        if not f or f.startswith("samples/"):
            continue
        try:
            with open(os.path.join(RACINE, f), encoding="utf-8") as h:
                for n, ligne in enumerate(h, 1):
                    if "@" in ligne:
                        for a in adresses(ligne.replace("\\.", ".")):  # une adresse dans une expression régulière en est une
                            vues.setdefault(a, f"{f}:{n}")
        except (UnicodeDecodeError, FileNotFoundError, IsADirectoryError):
            continue
    if len(fichiers) < 500:
        raise OSError(f"{len(fichiers)} fichiers lus : dépôt incomplet")
    return vues


def declarees():
    with open(LISTE, encoding="utf-8") as h:
        return {x.strip() for x in h if re.fullmatch(r"[0-9a-f]{64}", x.strip())}


def autotest():
    refusees = ["camille.roussel" + "@" + "gmail.com", "Contact" + "@" + "garage-du-pont.fr", "a%20b" + "@" + "mail.garage-du-pont.fr"]
    admises = ["a@b.example", "x@sous.exemple.fr", "r@veridian.site", "image@2x.png", "paquet@1.2.3", "moi@client.test"]
    assert [next(adresses(f"<{a}>"), None) for a in refusees] == [a.lower() for a in refusees], "une adresse à refuser passe"
    assert not [a for t in admises for a in adresses(t)], "une adresse réservée est refusée"
    assert not {empreinte(a.lower()) for a in refusees} & declarees(), "l'adresse d'autotest est déclarée"


def main():
    autotest()
    if "--autotest" in sys.argv:
        print("autotest OK")
        return 0
    vues, connues = depot(), declarees()
    neuves = {a: ou for a, ou in sorted(vues.items()) if empreinte(a) not in connues}
    if "--declarer" in sys.argv:
        for a, ou in neuves.items():
            print(f"déclarée, est-elle inventée ? {a} ({ou})")
        with open(LISTE, "w", encoding="utf-8") as h:
            h.write("# Empreintes des adresses inventées hors domaines réservés (adresses-neutres.py --declarer). Une adresse retirée du dépôt en sort.\n")
            h.write("\n".join(sorted(empreinte(a) for a in vues)) + "\n")
        print(f"{len(vues)} adresses déclarées")
        return 0
    for a, ou in neuves.items():
        print(f"✗ {ou} : adresse hors domaine réservé")
    if neuves:
        print(f"\n{len(neuves)} adresse(s) à remplacer par une adresse inventée en .example. Vraiment impossible (le domaine compte pour l'essai) : inventez la\n"
              "partie de gauche, puis `python3 scripts/ci/adresses-neutres.py --declarer`.")
        return 1
    print(f"adresses-neutres : {len(vues)} déclarées, aucune autre")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, subprocess.CalledProcessError, AssertionError) as e:
        print(f"NON ABOUTI : {type(e).__name__} {e}")
        sys.exit(2)

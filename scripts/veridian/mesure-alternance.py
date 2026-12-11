#!/usr/bin/env python3
"""Mesure réelle de l'alternance des éditeurs de passerelle (fiche 107) : envois PARTIS de classe security_gateway
d'un espace, dans l'ordre, éditeur déduit du MX du destinataire. Sortie JSON : envois, éditeurs, plus longue série.
Usage : mesure-alternance.py <espace> <depuis RFC3339> [jusqu'à RFC3339]   |   mesure-alternance.py --selftest
Codes : 0 mesure rendue, 2 non abouti (logs:decisions en échec). Lecture seule : notifuse-admin + dig."""
import json, subprocess, sys


def plus_longue_serie(editeurs):
    """(longueur, index de fin) de la plus longue suite d'un même éditeur."""
    run = best = 0
    prev, fin = None, -1
    for i, ed in enumerate(editeurs):
        run = run + 1 if ed == prev else 1
        if run > best:
            best, fin = run, i
        prev = ed
    return best, fin


def selftest():
    cas = [([], 0), (["a"], 1), (["a", "b", "a"], 1), (["a", "a", "b"], 2), (["b", "a", "a", "a", "b"], 3)]
    for seq, attendu in cas:
        if plus_longue_serie(seq)[0] != attendu:
            print(f"SELFTEST ÉCHEC {seq} -> {plus_longue_serie(seq)[0]} (attendu {attendu})")
            return 1
    print("SELFTEST OK")
    return 0


def editeur(dom, cache):
    if dom not in cache:
        r = subprocess.run(["dig", "+short", "MX", dom], capture_output=True, text=True, timeout=20).stdout.split()
        hosts = sorted(r[i + 1].rstrip(".") for i in range(0, len(r) - 1, 2)) if r else []
        h = hosts[0] if hosts else "?"
        parts = h.split(".")
        cache[dom] = ".".join(parts[-2:]) if len(parts) >= 2 else h
    return cache[dom]


def main(argv):
    if argv[:1] == ["--selftest"]:
        return selftest()
    if len(argv) < 2:
        print(__doc__)
        return 2
    ws, since = argv[0], argv[1]
    until = argv[2] if len(argv) > 2 else "9999"
    out = subprocess.run(["notifuse-admin", "logs:decisions", ws, "--outcome", "sent", "--since", since, "--limit", "200",
                          "--trace", "--all", "--json"], capture_output=True, text=True, timeout=300)
    if out.returncode != 0:
        print("NON ABOUTI : logs:decisions", out.stderr[-300:])
        return 2
    dec = [x for x in json.loads(out.stdout).get("decisions", [])
           if (x.get("trace") or {}).get("class") == "security_gateway" and x["at"] < until]
    dec.sort(key=lambda x: x["at"])
    cache = {}
    seq = [(x["at"][11:16], editeur(x["contact_email"].rsplit("@", 1)[-1].lower(), cache)) for x in dec]
    best, fin = plus_longue_serie([e for _, e in seq])
    print(json.dumps({"envois_passerelle": len(seq), "plus_longue_serie": best, "fin_de_serie": seq[fin][0] if seq else "",
                      "editeurs_distincts": len({e for _, e in seq}), "sequence": [f"{a} {e}" for a, e in seq]},
                     ensure_ascii=False, indent=1))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))

#!/usr/bin/env python3
"""Un espace suspendu n'envoie plus rien, même ce qui était déjà lancé, puis reprend (fiche 138). PRÉPRODUCTION seulement.

Une séquence à deux mails part vers C. Après le premier, l'espace est suspendu : le second, échu, doit rester en file avec le motif
`workspace_suspended`. Puis reprise : il part, ce qui prouve que seule la suspension le retenait. Aucun mail ne sort : puits local.
Sortie : 0 tout tient, 1 un défaut, 2 non abouti."""
import os
import signal
import subprocess
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import opposition as o  # noqa: E402


def parcours(compte):
    o.preparer(compte)
    o.liste("susp")
    o.importer("susp", o.C)
    o.sequence("susp", [("j0", "email", {"template_id": "un"}), ("d", "delay", {"duration": 2, "unit": "minutes"}), ("j1", "email", {"template_id": "deux"})])
    o.inscrire("susp", o.C)
    if not o.attendre(lambda: o.parti(o.C, "un"), 600):
        raise o.NonAbouti("le premier mail n'est pas parti")
    o.cli("tenants:suspend", "--data", '{"tenant_id":"%s","reason":"quota_exceeded"}' % o.WS)
    retenu = o.attendre(lambda: o.file_par_raison().get("workspace_suspended"), 420)
    o.case("le second mail attend en file, motif « espace suspendu »", bool(retenu), str(o.file_par_raison()))
    o.patienter(200)
    o.case("rien n'est parti pendant la suspension", not o.parti(o.C, "deux"))
    o.cli("tenants:resume", "--data", '{"tenant_id":"%s"}' % o.WS)
    o.case("après la reprise, il part sans geste de plus", bool(o.attendre(lambda: o.parti(o.C, "deux"), 300)), str(o.file_par_raison()))


def main():
    compte = None
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(2))
    try:
        compte = o.CompteTest.creer("oppo", hub=o.HUB)
        parcours(compte)
    except o.NonAbouti as e:
        o.non_abouti("arrêt", str(e))
    except (subprocess.TimeoutExpired, KeyError, ValueError) as e:
        o.non_abouti("arrêt", f"{type(e).__name__} : {str(e)[:200]}")
    finally:
        try:
            o.menage(False)
        finally:
            o.retirer_personne(compte, False)
    etats = [e for e, _, _ in o.RESULT]
    print(f"\n{etats.count('OK')} OK, {etats.count('ÉCHEC')} ÉCHEC, {etats.count('NON ABOUTI')} NON ABOUTI")
    return 1 if "ÉCHEC" in etats else 2 if "NON ABOUTI" in etats or not etats else 0


if __name__ == "__main__":
    sys.exit(main())

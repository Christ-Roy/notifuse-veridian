#!/usr/bin/env python3
"""Retenir puis relâcher les mails d'une boîte refusée, avec l'outil de production, en préproduction (fiche 123).

Six relances attendent une boîte que son serveur refuse. L'outil ~/all-cron/notifuse/retenue-ilumphotos.sh les retient, la boîte est
réparée, l'outil les relâche TOUTES EN MÊME TEMPS (le pire cas : en production il les espace de deux minutes). On vérifie que :
  retenues : rien ne part, personne n'avance ni ne sort
  relâchées : le débit de la boîte gouverne (pas de rafale), chacune part une seule fois, de sa boîte, et toutes partent
Sortie : 0 tient, 1 une case est fausse, 2 non abouti.   Usage : relache-retenue.py [--keep]"""
import json
import os
import subprocess
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import autopause as ap  # noqa: E402
import boite_refusee_banc as banc  # noqa: E402

N, PAR_MINUTE = 6, 3
OUTIL = os.path.expanduser("~/all-cron/notifuse/retenue-ilumphotos.sh")


def outil(geste, boite):
    p = subprocess.run([OUTIL, geste], capture_output=True, text=True, timeout=180,
                       **{"env": {**os.environ, "RETENUE_ESSAI": ap.WS, "RETENUE_BOITE": boite, "RETENUE_PAS": "0"}})
    ap.log(f"{geste} : code {p.returncode} {p.stdout.strip()[-200:]} {p.stderr.strip()[-200:]}")
    if p.returncode != 0:
        raise ap.NonAbouti(f"l'outil n'a pas abouti ({geste}, code {p.returncode})")
    return p.stdout


def file(statut):
    return int(ap.sql(f"SELECT count(*) FROM email_queue WHERE source_id = 'suivi' AND status = '{statut}'") or 0)


def run():
    a, _ = banc.preparer(seconde_boite=False)
    gens = ap.mails("suivi", "a", N)
    banc.premiers_mails(gens, a)
    banc.refuser()
    if not ap.wait(lambda: len(banc.en_file()) >= N, 1200, 5):
        raise ap.NonAbouti(f"{len(banc.en_file())} relances en file sur {N}")
    banc.patienter(90)  # chacune a rencontré le refus
    outil("tenir", a)
    ap.case("l'outil retient les six relances", file("paused") == N and file("pending") == 0, f"{file('paused')} retenues, {file('pending')} en attente")
    banc.patienter(150)
    banc.refus_tenu()
    etapes = ap.sql("SELECT string_agg(DISTINCT status || ' ' || coalesce(current_node_id,''), ', ') FROM contact_automations WHERE automation_id = 'suivi'")
    ap.case("retenues : rien ne part, personne n'avance ni ne sort", banc.partis(gens, a) == N and etapes == "sending j1", f"{banc.partis(gens, a)} mails partis, {etapes}")

    banc.accepter()
    banc.nouveau_secret(a, par_minute=PAR_MINUTE)
    outil("relacher", a)
    ap.wait(lambda: banc.partis(gens, a) >= 2 * N, 900, 5)
    time.sleep(60)  # un double partirait dans la foulée
    noms = ",".join(f"'{g}'" for g in gens)
    lignes = json.loads(ap.sql(f"SELECT coalesce(json_agg(json_build_array(contact_email, extract(epoch FROM sent_at)) ORDER BY sent_at), '[]') FROM message_history "
                               f"WHERE contact_email IN ({noms}) AND sent_at IS NOT NULL"))
    relances = lignes[N:]
    ap.case("chacune part, une seule fois", len(relances) == N and len({r[0] for r in relances}) == N, f"{len(relances)} relances pour {len({r[0] for r in relances})} personnes")
    heures = [r[1] for r in relances]
    pire = max((sum(1 for h in heures if t <= h < t + 60) for t in heures), default=0)
    ap.case(f"pas de rafale : au plus {PAR_MINUTE + 1} en une minute, pour un débit de {PAR_MINUTE}", 0 < pire <= PAR_MINUTE + 1,
            f"pire minute {pire}, écarts {[round(y - x) for x, y in zip(heures, heures[1:])]} s")
    ap.case("toutes de leur boîte", banc.partis(gens, a) == 2 * N, f"{banc.partis(gens, a)} mails par A")
    ap.case("rien ne reste en file, personne n'est sorti sur un échec", len(banc.en_file()) == 0 and banc.sorties() == "", f"{len(banc.en_file())} en file, {banc.sorties() or 'aucune sortie'}")


if __name__ == "__main__":
    banc.lancer(run)

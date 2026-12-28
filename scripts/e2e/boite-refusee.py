#!/usr/bin/env python3
"""Un échec d'envoi qui vient de notre côté n'use jamais l'essai d'une personne : en vrai, en préproduction (fiche 123).

1. Le cas d'ilumphotos (28/12/2026) : le premier mail part de la boîte A, puis son serveur la refuse (535). Deux boîtes, A et B.
     relance de A         : elle attend A, ne part pas de B, n'use aucun essai, personne ne sort de sa séquence
     premier contact      : il part de B
     nouveau mot de passe : les relances repartent, de A
2. Le cas d'animalsd (06/11/2026) : le serveur de la seule boîte ne répond plus (port fermé). Le mail attend sans user d'essai, puis part.
Avant le correctif : trois essais usés en quelques minutes, puis les personnes sortent de la séquence. Aucun mail ne sort du puits local.
Sortie : 0 tient, 1 une case est fausse, 2 non abouti.   Usage : boite-refusee.py [--keep]"""
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import autopause as ap  # noqa: E402
import boite_refusee_banc as banc  # noqa: E402

TROIS_ESSAIS = 480  # avant le correctif, les trois essais (1, 2 puis 4 min) et la sortie tiennent dans ce délai


def run():
    a, b = banc.preparer(seconde_boite=True)
    anciens, nouveaux, tardif = ap.mails("suivi", "a", 2), ap.mails("suivi", "b", 2), ap.mails("suivi", "c", 1)
    banc.premiers_mails(anciens, a)
    banc.refuser()
    banc.usage(b, "commercial")
    ap.log("premiers mails partis de A ; A est maintenant refusée, B est dans la rotation")
    if not ap.wait(lambda: len(banc.en_file()) >= 2 or banc.echecs() > 0, 900, 5):
        raise ap.NonAbouti("les relances ne sont pas passées en file")
    banc.patienter(TROIS_ESSAIS)
    banc.refus_tenu()
    file = banc.en_file()
    ap.case("les relances attendent leur boîte, sans essai usé", file == [f"mailbox_auth_refused|{a}|0"] * 2, file)
    ap.case("aucune relance n'est partie de l'autre boîte", banc.partis(anciens, b) == 0, f"{banc.partis(anciens, b)} par B")
    ap.case("personne n'est sorti de sa séquence", banc.sorties() == "", banc.sorties() or "personne")
    ap.case("aucun échec inscrit à l'historique", banc.echecs() == 0, banc.echecs())
    ex = ap.api("GET", "/api/veridian/queue.explain", workspace_id=ap.WS, group_by="reason")
    motifs = [(g.get("reason"), g.get("count")) for g in ex.get("groups") or []]
    ap.case("queue.explain dit pourquoi", ("mailbox_auth_refused", 2) in motifs, motifs)

    ap.enroll("suivi", nouveaux)
    ap.wait(lambda: banc.partis(nouveaux, b) >= 2, 600, 5)
    ap.case("un premier contact part de l'autre boîte", banc.partis(nouveaux, b) >= 2 and banc.partis(nouveaux, a) == 0,
            f"{banc.partis(nouveaux, b)} par B, {banc.partis(nouveaux, a)} par A")

    banc.accepter()
    banc.nouveau_secret(a)
    ap.wait(lambda: banc.partis(anciens, a) >= 4, 300, 5)
    ap.case("nouveau mot de passe : les relances repartent, de leur boîte", banc.partis(anciens, a) == 4 and banc.partis(anciens, b) == 0,
            f"{banc.partis(anciens, a)} par A, {banc.partis(anciens, b)} par B")

    if os.environ.get("EPREUVE_RAPIDE") == "1":
        return  # étape bloquante de la promotion : le vrai 535 seul (scripts/ci/epreuve_envoi.py)
    ap.wait(lambda: not banc.en_file() and banc.partis(nouveaux, b) >= 4, 600, 5)
    banc.usage(b, "unassigned")
    banc.port(a, 1026)  # port fermé, autorisé par la garde réseau de préproduction
    ap.enroll("suivi", tardif)
    if not ap.wait(lambda: len(banc.en_file()) >= 1 or banc.echecs() > 0, 600, 5):
        raise ap.NonAbouti("le mail vers le serveur muet n'est pas passé en file")
    banc.patienter(TROIS_ESSAIS)
    file = banc.en_file()
    ap.case("serveur muet : le mail attend, sans essai usé", len(file) == 1 and file[0].endswith("|0"), file)
    ap.case("serveur muet : personne ne sort, aucun échec inscrit", banc.sorties() == "" and banc.echecs() == 0, banc.sorties() or f"{banc.echecs()} échec")
    banc.port(a, 1025)
    ap.wait(lambda: banc.partis(tardif, a) >= 1, 400, 5)
    ap.case("serveur revenu : le mail part", banc.partis(tardif, a) >= 1, f"{banc.partis(tardif, a)} par A")


if __name__ == "__main__":
    banc.lancer(run)

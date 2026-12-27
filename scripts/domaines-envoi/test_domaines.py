"""Tests des trois règles d'achat (python3 -m unittest scripts/domaines-envoi/test_domaines.py).
Chaque règle est vue rouge : un cas qui doit être refusé l'est, un cas propre passe."""
import random
import sys
import unittest
from datetime import datetime
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import domaines as d  # noqa: E402

P = d.PARIS
JOURNAL = [{"domaine": "obrilune.com", "achete_le": "2026-12-26T16:28:56Z"}]  # samedi 17 h 28 à Paris
CONNUS = ["messagerie-nord-776.fr", "agences-veridian.fr", "ilumphotos.es", "obrilune.com"]


def check(nom, tier="standard", achat="11.17", renouv="11.17", libre=True):
    return {"result": {"domains": [{"name": nom, "registrable": libre, "tier": tier,
                                    "pricing": {"currency": "USD", "registration_cost": achat, "renewal_cost": renouv}}]}}


class Nom(unittest.TestCase):
    def test_nom_propre_passe(self):
        self.assertEqual(d.verifier_nom("harnwick.com", CONNUS), [])

    def test_refus(self):
        for nom, motif in [
            ("obrilune.com", "déjà à nous"),
            ("brisepost.com", "post"),            # mot du courrier
            ("talmail.com", "mail"),
            ("kelvo-ra.com", "lettres"),           # tiret
            ("kelvora7.com", "lettres"),           # chiffre
            ("kelvora.fr", ".com"),
            ("lunefarde.com", "lune"),             # suite de 4 lettres d'obrilune
            ("obrafenk.com", "commence"),          # mêmes 3 premières lettres
            ("castelune.com", "lune"),
            ("pratikune.com", "finit"),            # mêmes 3 dernières lettres
            ("ilumvera.com", "ilum"),              # partagé avec ilumphotos
            ("veridiano.com", "veridian"),
        ]:
            with self.subTest(nom=nom):
                m = d.verifier_nom(nom, CONNUS)
                self.assertTrue(any(motif in x for x in m), f"{nom} devait être refusé pour « {motif} » : {m}")


class Creneau(unittest.TestCase):
    def ok(self, t):
        return d.verifier_creneau(t, JOURNAL)

    def test_meme_date_refusee(self):
        self.assertTrue(any("ce jour-là" in x for x in self.ok(datetime(2026, 12, 26, 10, 5, tzinfo=P))))

    def test_trop_tot_refuse(self):
        self.assertTrue(any("jours" in x for x in self.ok(datetime(2026, 12, 28, 11, 0, tzinfo=P))))

    def test_meme_heure_refusee(self):
        self.assertTrue(any("heure déjà prise" in x for x in self.ok(datetime(2027, 1, 4, 17, 40, tzinfo=P))))

    def test_meme_jour_de_semaine_refuse(self):
        self.assertTrue(any("semaine" in x for x in self.ok(datetime(2027, 1, 2, 11, 0, tzinfo=P))))  # samedi

    def test_nuit_refusee(self):
        self.assertTrue(any("hors" in x for x in self.ok(datetime(2027, 1, 4, 3, 0, tzinfo=P))))

    def test_creneau_propre(self):
        self.assertEqual(self.ok(datetime(2027, 1, 4, 11, 13, tzinfo=P)), [])  # lundi

    def test_proposer_toujours_autorise(self):
        h = random.Random(7)
        for _ in range(200):
            t = d.proposer(JOURNAL, datetime(2026, 12, 27, 20, 0, tzinfo=P), h)
            self.assertEqual(d.verifier_creneau(t, JOURNAL), [], t)


class Prix(unittest.TestCase):
    def test_prix_coutant_passe(self):
        self.assertEqual(d.verifier_prix(check("harnwick.com"), "harnwick.com"), [])

    def test_refus(self):
        for cas, motif in [
            (check("x.com", tier="premium"), "premium"),
            (check("x.com", achat="8.00"), "renouvellement"),       # promotion la première année
            (check("x.com", achat="14.00", renouv="14.00"), "plafond"),
            (check("x.com", libre=False), "non disponible"),
            ({"result": {"domains": []}}, "absent"),
            (check("x.com", achat=None), "illisible"),
        ]:
            with self.subTest(motif=motif):
                m = d.verifier_prix(cas, "x.com")
                self.assertTrue(any(motif in x for x in m), m)


if __name__ == "__main__":
    unittest.main()

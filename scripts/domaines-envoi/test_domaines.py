"""Tests des trois règles d'achat (python3 -m unittest scripts/domaines-envoi/test_domaines.py).
Chaque règle est vue rouge : un cas qui doit être refusé l'est, un cas propre passe."""
import json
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


VALEURS = """      VERIDIAN_MX_DOMAINS: messagerie-nord-776.fr=robertbrunon
    env:
      DOMAINES_SURVEILLES: obrilune.com:vd1
"""


class MiseEnService(unittest.TestCase):
    def test_enregistrements(self):
        n = {"records": [{"kind": "dkim", "name": "s1._domainkey.x.com", "value": "v=DKIM1; k=rsa; p=AB"}]}
        r = {e["name"] + e["type"]: e["content"] for e in d.enregistrements("x.com", n)}
        self.assertEqual(r["x.comTXT"], "v=spf1 include:_spf-envoi.veridian.site -all")
        self.assertIn("rua=mailto:dmarc@x.com", r["_dmarc.x.comTXT"])      # aucun point commun entre domaines
        self.assertEqual(r["x.comMX"], "mx.veridian.site")
        self.assertEqual(r["s1._domainkey.x.comTXT"], "v=DKIM1; k=rsa; p=AB")

    def test_valeurs_ajoute_puis_idempotent(self):
        t = d.ajouter_valeurs(VALEURS, "harnwick.com", "robertbrunon", "vd2")
        self.assertIn("messagerie-nord-776.fr=robertbrunon,harnwick.com=robertbrunon", t)
        self.assertIn("obrilune.com:vd1,harnwick.com:vd2", t)
        self.assertEqual(d.ajouter_valeurs(t, "harnwick.com", "robertbrunon", "vd2"), t)

    def test_valeurs_refuse_a_l_aveugle(self):
        with self.assertRaises(ValueError):
            d.ajouter_valeurs("rien: ici\n", "harnwick.com", "robertbrunon", "vd2")


class Tour(unittest.TestCase):
    def tour(self, cible):
        """Le tour sur un parc et un état jetables : jamais le vrai parc.tsv ni l'état de la tâche planifiée."""
        import tempfile
        import service
        appels = []
        with tempfile.TemporaryDirectory() as tmp:
            parc, etat = Path(tmp) / "parc.tsv", Path(tmp) / "etat.json"
            parc.write_text(f"relais\tcible\novh-dev\t{cible}\n")
            anc = (service.PARC, service.ETAT, d.acheter, d.achats)
            service.PARC, service.ETAT = parc, etat
            d.acheter = lambda *a, **k: appels.append(a) or 0
            d.achats = lambda: [dict(JOURNAL[0], relais="ovh-dev")]
            try:
                code = service.tour(datetime(2026, 12, 28, 11, 0, tzinfo=P))
                ecrit = etat.exists()
            finally:
                service.PARC, service.ETAT, d.acheter, d.achats = anc
        return code, appels, ecrit

    def test_parc_plein_silence_et_aucun_achat(self):
        self.assertEqual(self.tour(1), (0, [], False))

    def test_sous_la_cible_tire_un_creneau_sans_acheter_avant(self):
        code, appels, ecrit = self.tour(4)        # le 28/12 : trop tôt après le 26/12, un créneau est tiré, rien n'est acheté
        self.assertEqual((code, appels, ecrit), (0, [], True))


class Manuel(unittest.TestCase):
    def test_regle_de_robert_seule(self):
        self.assertEqual(d.creneau_manuel(datetime(2026, 12, 27, 21, 40, tzinfo=P), JOURNAL), [])   # autre date, autre heure
        self.assertTrue(d.creneau_manuel(datetime(2026, 12, 26, 9, 0, tzinfo=P), JOURNAL))         # même date
        self.assertTrue(d.creneau_manuel(datetime(2027, 1, 9, 17, 5, tzinfo=P), JOURNAL))          # même heure (17 h)


class Pages(unittest.TestCase):
    def test_deux_domaines_ne_partagent_ni_palette_ni_police(self):
        import tempfile
        import sites
        anc = sites.SITES
        with tempfile.TemporaryDirectory() as tmp:
            sites.SITES = Path(tmp)
            try:
                vus = []
                for dom in ["obrilune.com", "harnwick.com", "casterfen.com", "brumquist.com", "fendrago.com"]:
                    dossier = sites.generer(dom, "27/12/2026")
                    vus.append(json.loads((dossier / "style.json").read_text()))
                    self.assertIn("Veridian", (dossier / "public/index.html").read_text())
            finally:
                sites.SITES = anc
        self.assertEqual(len({v["palette"] for v in vus}), len(vus))
        self.assertEqual(len({v["police"] for v in vus}), len(vus))


if __name__ == "__main__":
    unittest.main()

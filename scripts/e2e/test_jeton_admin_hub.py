"""Hors ligne : jeton_admin_hub.py (Ed25519 de RFC 8032, jeton de service du Hub). Aucune connexion, aucune vraie clé.

    nice -n 19 python3 -m unittest scripts/e2e/test_jeton_admin_hub.py"""
import base64
import json
import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import jeton_admin_hub as jah  # noqa: E402

# RFC 8032 §7.1, TEST 1 (message vide) et TEST 2 (un octet).
VECTEURS = [
    ("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60",
     "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a", "",
     "e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e065224901555fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b"),
    ("4ccd089b28ff96da9db6c346ec114e0f5b8a319f35aba624da8cf6ed4fb8a6fb",
     "3d4017c3e843895a92b70aa74d1b7ebc9c982ccf2ec4968cc0cd55f12af4660c", "72",
     "92a009a9f0d4cab8720e820b5f642540a2b27b5416503f8fb3762223ebdb69da085ac1e43e15996e458f3613d0f11d8c387b2eaeb4302aeeb00d291612bb0c00"),
]


def decoder(jeton):
    t, c, s = jeton.split(".")
    dec = lambda p: base64.urlsafe_b64decode(p + "=" * (-len(p) % 4))
    return json.loads(dec(t)), json.loads(dec(c)), dec(s), f"{t}.{c}".encode()


class Ed25519(unittest.TestCase):
    def test_vecteurs_rfc8032(self):
        for graine, pub, msg, sig in VECTEURS:
            g, m = bytes.fromhex(graine), bytes.fromhex(msg)
            self.assertEqual(jah.publique(g).hex(), pub)
            self.assertEqual(jah.signer_pur(g, m).hex(), sig)
            self.assertTrue(jah.verifier(bytes.fromhex(pub), m, bytes.fromhex(sig)))

    def test_falsification_refusee(self):
        graine, pub, _, sig = VECTEURS[1]
        s = bytearray(bytes.fromhex(sig))
        s[5] ^= 1
        self.assertFalse(jah.verifier(bytes.fromhex(pub), b"\x72", bytes(s)))
        self.assertFalse(jah.verifier(bytes.fromhex(pub), b"\x73", bytes.fromhex(sig)))
        self.assertFalse(jah.verifier(bytes.fromhex(VECTEURS[0][1]), b"\x72", bytes.fromhex(sig)))

    def test_pur_identique_a_cryptography(self):
        try:
            from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey  # noqa: F401
        except ImportError:
            self.skipTest("cryptography absent (runner CI) : le vecteur RFC couvre le calcul pur")
        for _ in range(5):
            g, m = os.urandom(32), os.urandom(40)
            self.assertEqual(jah.signer_pur(g, m), jah.signer(g, m))


class Coffre(unittest.TestCase):
    """Le repli du bastion : un faux `ops` qui rend ce qu'il a reçu, puis un coffre qui refuse."""

    def faux_ops(self, corps):
        d = tempfile.mkdtemp()
        chemin = os.path.join(d, "ops")
        with open(chemin, "w", encoding="utf-8") as f:
            f.write("#!/bin/sh\n" + corps)
        os.chmod(chemin, 0o755)
        return chemin

    def test_signe_la_methode_et_le_chemin(self):
        trace = tempfile.mktemp()
        s = jah.SigneurCoffre(self.faux_ops(f'echo "$@" > {trace}; cat >> {trace}; echo a.b.c\n'), sub="essai")
        self.assertEqual(s("delete", "https://hub.staging.veridian.site/api/admin/delete-tenant?x=1"), {jah.EN_TETE: "a.b.c"})
        args, charge = open(trace, encoding="utf-8").read().split("\n", 1)
        self.assertEqual(args, "signer hub-admin courant --staging")
        self.assertEqual(json.loads(charge), {"sub": "essai", "htm": "DELETE", "htu": "/api/admin/delete-tenant"})

    def test_refus_du_coffre_et_prod_interdite(self):
        with self.assertRaises(RuntimeError):
            jah.SigneurCoffre(self.faux_ops("exit 1\n"))("POST", "https://hub.staging.veridian.site/x")
        with self.assertRaises(RuntimeError):
            jah.SigneurCoffre(self.faux_ops("echo a.b.c\n"))("POST", "https://app.veridian.site/x")

    def test_absent_donne_none(self):
        self.assertIsNone(jah.SigneurCoffre.si_present("ops-qui-n-existe-pas"))


class Jeton(unittest.TestCase):
    def setUp(self):
        self.graine = os.urandom(32)
        self.s = jah.Signeur(self.graine, "kid-test", sub="ci-test")

    def test_contrat_du_hub(self):
        t, c, sig, signant = decoder(self.s.jeton("delete", "https://hub.staging.veridian.site/api/admin/delete-tenant?x=1",
                                                  maintenant=1000))
        self.assertEqual(t, {"alg": "EdDSA", "typ": "JWT", "kid": "kid-test"})
        self.assertEqual((c["sub"], c["aud"], c["htm"], c["htu"]),
                         ("ci-test", "https://hub.staging.veridian.site", "DELETE", "/api/admin/delete-tenant"))
        self.assertEqual((c["iat"], c["exp"]), (1000, 1060))
        self.assertLessEqual(c["exp"] - c["iat"], 120, "le Hub refuse au-delà de 120 s")
        self.assertTrue(jah.verifier(jah.publique(self.graine), signant, sig))

    def test_un_jeton_par_requete(self):
        jtis = {decoder(self.s.jeton("POST", "https://h/api/admin/users/create"))[1]["jti"] for _ in range(20)}
        self.assertEqual(len(jtis), 20, "jti à usage unique : jamais deux fois le même")
        self.assertEqual(list(self.s("POST", "https://h/x")), [jah.EN_TETE])

    def test_pem_aller_retour_et_refus(self):
        pem = jah.pem_depuis_graine(self.graine)
        self.assertEqual(jah.graine_depuis_pem(pem), self.graine)
        self.assertEqual(jah.graine_depuis_pem(pem.replace("\n", "\\n")), self.graine, "`\\n` littéraux du fichier d'identifiants")
        with self.assertRaises(ValueError):
            jah.graine_depuis_pem("-----BEGIN PRIVATE KEY-----\nQUJD\n-----END PRIVATE KEY-----")

    def test_cles_absentes_donne_none(self):
        sauve = {k: os.environ.pop(k) for k in (jah.NOM_CLE, jah.NOM_KID) if k in os.environ}
        try:
            with tempfile.NamedTemporaryFile("w", suffix=".env") as f:
                f.write("AUTRE=1\n")
                f.flush()
                self.assertIsNone(jah.Signeur.depuis_env(f.name))
                pem_une_ligne = jah.pem_depuis_graine(self.graine).strip().replace("\n", "\\n")
                f.write(f"{jah.NOM_CLE}='{pem_une_ligne}'\n")
                f.write(f"{jah.NOM_KID}=kid-fichier\n")
                f.flush()
                s = jah.Signeur.depuis_env(f.name)
                self.assertEqual((s.kid, s._graine), ("kid-fichier", self.graine))
        finally:
            os.environ.update(sauve)


if __name__ == "__main__":
    unittest.main()

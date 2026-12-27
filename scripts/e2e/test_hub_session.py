"""Hors ligne : hub_session.py contre un faux Hub et un faux Mail locaux (127.0.0.1, ports libres). Aucune connexion réelle.

    nice -n 19 python3 -m unittest scripts/e2e/test_hub_session.py   (ou python3 scripts/e2e/test_hub_session.py)
Mutant : E2E_SABOTER=1 omet l'étape csrf, le parcours nominal doit alors échouer."""
import json, os, sys, threading, unittest
from unittest import mock
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import hub_session as hs  # noqa: E402
import jeton_admin_hub as jah  # noqa: E402

SECRET, JETON, JWT = "secret-de-test", "jeton-d-invitation", "eyJhbGciOiJFUzI1NiJ9.corps-de-test.signature"
GRAINE, KID = bytes(range(32)), "kid-epreuve"  # clé Ed25519 d'épreuve, jamais une vraie
SIGNEUR = jah.Signeur(GRAINE, KID, sub="test-hors-ligne")
CLIENT_ID, CLIENT_SECRET, JWT_SERVICE = "client-e2e", "secret-client-e2e", "jwt-du-compte-de-service"


class Faux:
    """Réglages de ce que les faux serveurs rendent."""
    csrf = True
    erreur_oidc = False
    indisponible = 0  # nombre de réponses temporarily_unavailable avant de servir (réveil du staging)
    autorisations = 0
    jeton_dans_page = True
    jeton_accepte = True
    exige_compte_mail = False  # vrai pour main() : le parcours complet provisionne d'abord l'espace Mail
    mdp = None
    supprimes = []
    refus_jeton = []  # raisons des jetons refusés par le faux Hub
    auth_mail = []  # en-tête d'authentification vu par le faux Mail : « hmac » ou « bearer »


def serveur(handler):
    s = ThreadingHTTPServer(("127.0.0.1", 0), handler)
    threading.Thread(target=s.serve_forever, daemon=True).start()
    return s, f"http://127.0.0.1:{s.server_address[1]}"


class Base(BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def rendre(self, code, corps="", type="application/json", entetes=()):
        b = corps.encode() if isinstance(corps, str) else json.dumps(corps).encode()
        self.send_response(code)
        self.send_header("Content-Type", type)
        self.send_header("Content-Length", str(len(b)))
        for k, v in entetes:
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(b)

    def lire(self):
        return self.rfile.read(int(self.headers.get("Content-Length") or 0)).decode()

    def cookies(self):
        return dict(c.strip().split("=", 1) for c in (self.headers.get("Cookie") or "").split(";") if "=" in c)


class FauxHub(Base):
    mail = ""
    jtis = set()

    def jeton_ok(self, methode):
        """Comme lib/admin/jeton-service.ts du Hub : signature, kid, aud, htm, htu, durée, jti à usage unique."""
        brut = self.headers.get("x-admin-jeton") or ""
        try:
            t, c, s = brut.split(".")
            dec = lambda p: __import__("base64").urlsafe_b64decode(p + "=" * (-len(p) % 4))
            entete, charge = json.loads(dec(t)), json.loads(dec(c))
        except ValueError:
            Faux.refus_jeton.append("malforme")
            return False
        verdicts = [
            ("signature", jah.verifier(jah.publique(GRAINE), f"{t}.{c}".encode(), dec(s))),
            ("kid", entete.get("kid") == KID and entete.get("alg") == "EdDSA"),
            ("aud", charge.get("aud") == f"http://{self.headers.get('Host')}"),
            ("htm", charge.get("htm") == methode),
            ("htu", charge.get("htu") == self.path.split("?")[0]),
            ("duree", 0 < charge.get("exp", 0) - charge.get("iat", 0) <= 120),
            ("rejeu", charge.get("jti") not in FauxHub.jtis),
        ]
        for raison, ok in verdicts:
            if not ok:
                Faux.refus_jeton.append(raison)
                return False
        FauxHub.jtis.add(charge["jti"])
        return True

    def do_POST(self):
        corps = self.lire()
        if self.path == "/api/admin/users/create":
            ok = self.jeton_ok("POST")
            return self.rendre(200 if ok else 401, {"supabase_user_id": "uuid-hub-1"})
        if self.path == "/api/oauth/token":
            f = dict(p.split("=", 1) for p in corps.split("&"))
            if f.get("grant_type") == "client_credentials":
                ok = f.get("client_id") == CLIENT_ID and f.get("client_secret") == CLIENT_SECRET
                return self.rendre(200 if ok else 401, {"access_token": "mcps_test"} if ok else {"error": "invalid_client"})
            if f.get("subject_token") == "mcps_test" and f.get("audience") == "notifuse":
                return self.rendre(200, {"access_token": JWT_SERVICE, "expires_in": 900})
            return self.rendre(400, {"error": "invalid_grant"})
        if self.path == "/api/admin/onboarding/invite":
            if not self.jeton_ok("POST"):
                return self.rendre(401, {"error": "jeton"})
            return self.rendre(200, {"invite_url": f"https://hub.test/onboard/{JETON}"})
        if self.path == f"/api/onboarding/{JETON}/activate":
            Faux.mdp = json.loads(corps)["password"]
            return self.rendre(200, {"ok": True})
        if self.path == "/api/auth/callback/credentials":
            f = dict(p.split("=", 1) for p in corps.split("&"))
            if f.get("csrfToken") != "csrf-1" or "csrf" not in self.cookies().get("authjs.csrf-token", "csrf"):
                return self.rendre(401, {"error": "MissingCSRF"})
            return self.rendre(302, "", entetes=[("Location", "/dashboard"), ("Set-Cookie", "authjs.session-token=sess; Path=/")])
        self.rendre(404, {})

    def do_DELETE(self):
        d = json.loads(self.lire())
        if not self.jeton_ok("DELETE"):
            return self.rendre(401, {"error": "jeton"})
        Faux.supprimes.append((d["email"], d.get("confirm")))
        self.rendre(200, {"ok": True})

    def do_GET(self):
        if self.path == "/api/health":
            return self.rendre(200, {"status": "ok"})
        if self.path == "/api/auth/csrf":
            return self.rendre(200, {"csrfToken": "csrf-1"} if Faux.csrf else {})
        if self.path.startswith("/authorize"):
            Faux.autorisations += 1
            if Faux.indisponible:
                Faux.indisponible -= 1
                return self.rendre(302, "", entetes=[("Location", f"{FauxHub.mail}/veridian/oidc/callback?error=temporarily_unavailable&state=s")])
            connecte = "authjs.session-token" in self.cookies()
            if connecte and not Faux.erreur_oidc:
                return self.rendre(302, "", entetes=[("Location", f"{FauxHub.mail}/veridian/oidc/callback?code=c&state=s")])
            return self.rendre(302, "", entetes=[("Location", f"{FauxHub.mail}/veridian/oidc/callback?error=login_required&state=s")])
        self.rendre(404, {})


class FauxMail(Base):
    hub = ""
    provisions = []

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        corps = json.loads(self.rfile.read(n) or b"{}")
        if self.headers.get("Authorization") == f"Bearer {JWT_SERVICE}":
            Faux.auth_mail.append("bearer")
        elif self.headers.get("X-Veridian-Hub-Signature"):
            Faux.auth_mail.append("hmac")
        else:
            return self.rendre(401, '{"error":"signature"}')
        if self.path == "/api/tenants/provision":
            FauxMail.provisions.append(corps.get("tenant_id"))
            return self.rendre(200, '{"created":true}')
        if self.path == "/api/veridian/admin/wipe-test-tenants":
            for tid in corps.get("tenant_ids", []):
                FauxMail.provisions.remove(tid)
            return self.rendre(200, '{"wiped":1}')
        self.rendre(404, "")

    def do_GET(self):
        if self.path.startswith("/veridian/oidc/start"):
            return self.rendre(302, "", entetes=[("Location", f"{FauxMail.hub}/authorize?client=mail")])
        if self.path.startswith("/veridian/oidc/callback"):
            if "error=" in self.path:
                return self.rendre(302, "", entetes=[("Location", "/console/signin")])
            if not FauxMail.provisions and Faux.exige_compte_mail:
                # Comme le vrai callback (fiche 109) : aucun compte Mail pour cette personne, aucune session, rien de créé.
                return self.rendre(200, "<html><body>Aucun compte Mail pour cette personne</body></html>", "text/html")
            return self.rendre(200, PAGE if Faux.jeton_dans_page else "<html><body>Connexion en cours</body></html>", "text/html")
        if self.path == "/console/signin":
            return self.rendre(200, "<html>connexion</html>", "text/html")
        if self.path == "/api/user.me":
            bon = self.headers.get("Authorization") == f"Bearer {JWT}" and Faux.jeton_accepte
            return self.rendre(200 if bon else 401, '{"user":{}}' if bon else '{"error":"unauthorized"}', "application/json")
        self.rendre(404, "")


PAGE = f"""<html><script nonce="n">(function(){{try{{localStorage.setItem('auth_token', "{JWT}");}}catch(e){{return;}}
window.location.replace("\\/console?rebond=1");}})();</script></html>"""


def poser_cle():
    os.environ[jah.NOM_CLE], os.environ[jah.NOM_KID] = jah.pem_depuis_graine(GRAINE).replace("\n", "\\n"), KID


def retirer_cle():
    os.environ.pop(jah.NOM_CLE, None)
    os.environ.pop(jah.NOM_KID, None)


class Cas(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.sh, cls.hub = serveur(FauxHub)
        cls.sm, cls.mail = serveur(FauxMail)
        FauxHub.mail, FauxMail.hub = cls.mail, cls.hub

    @classmethod
    def tearDownClass(cls):
        cls.sh.shutdown(); cls.sm.shutdown()

    # Identifiants que la CI pose au niveau du job : chaque test part sans eux (sinon le vrai compte de service
    # remplace le faux secret HMAC et les codes de sortie changent), et les retrouve après.
    ENV_ISOLE = ("NOTIFUSE_E2E_CLIENT_ID", "NOTIFUSE_E2E_CLIENT_SECRET", "HUB_API_SECRET_STAGING", jah.NOM_CLE, jah.NOM_KID)

    def setUp(self):
        Faux.csrf, Faux.erreur_oidc, Faux.jeton_dans_page, Faux.mdp, Faux.supprimes = True, False, True, None, []
        Faux.refus_jeton, Faux.indisponible, Faux.autorisations = [], 0, 0
        self.creds, jah.CREDS = jah.CREDS, "/chemin/absent/.all-creds.env"  # jamais les vrais identifiants du poste
        self.cle = os.environ.pop("E2E_SABOTER", None)
        self.env_ci = {k: os.environ.pop(k) for k in self.ENV_ISOLE if k in os.environ}

    def tearDown(self):
        jah.CREDS = self.creds
        for k in self.ENV_ISOLE:
            os.environ.pop(k, None)
        os.environ.update(self.env_ci)
        if self.cle is not None:
            os.environ["E2E_SABOTER"] = self.cle

    def lancer(self):
        return hs.CompteTest.creer("proprio", hub=self.hub, signeur=SIGNEUR)

    def test_attend_le_reveil_du_hub(self):
        # Run 50814995533 (21/12) : le Hub endormi se redirige vers lui-même ; on attend un vrai 200 avant tout appel.
        class Reveil(BaseHTTPRequestHandler):
            n = 0
            def log_message(self, *a): pass
            def do_GET(self):
                Reveil.n += 1
                self.send_response(200 if Reveil.n > 2 else 307)
                self.send_header("Location", self.path)
                self.end_headers()
        srv, url = serveur(Reveil)
        try:
            c, pauses = hs.CompteTest(url, "e2e-sso-x@veridian.site", SIGNEUR), []
            c._reveiller_hub(attendre=pauses.append)
            self.assertEqual((Reveil.n, pauses), (3, [5, 5]), "deux 307 de réveil, puis 200")
            Reveil.n = -100  # toujours endormi : non abouti, jamais un faux vert
            with self.assertRaises(hs.NonAbouti):
                c._reveiller_hub(attendre=lambda _: None, essais=4)
            self.assertEqual(Reveil.n, -96)
        finally:
            srv.shutdown()

    def test_provision_attend_le_reveil_du_staging(self):
        # Run 50554068424 (20/12) : le staging endormi répondait 307 ; la provision doit réessayer, pas abandonner.
        class Reveil(BaseHTTPRequestHandler):
            n = 0
            def log_message(self, *a): pass
            def do_POST(self):
                Reveil.n += 1
                self.send_response(307 if Reveil.n <= 2 else 200)
                self.send_header("Location", "/reveil")
                self.end_headers()
        srv, url = serveur(Reveil)
        try:
            c = hs.CompteTest.__new__(hs.CompteTest)
            c._mail, c._ids_service, c._jwt_service, c._attendre = url, ("id", "s"), "jeton", lambda _: None
            self.assertEqual(c._signe("(c bis) provision Mail", "POST", "/api/tenants/provision", {}), 200)
            self.assertEqual(Reveil.n, 3, "deux 307 de réveil, puis la provision passe")
            Reveil.n = -100  # toujours 307 : non abouti après tous les essais, jamais un faux vert
            with self.assertRaises(hs.NonAbouti):
                c._signe("(c bis) provision Mail", "POST", "/api/tenants/provision", {})
        finally:
            srv.shutdown()

    def test_provision_refus_definitif_non_reessaye(self):
        class Refus(BaseHTTPRequestHandler):
            n = 0
            def log_message(self, *a): pass
            def do_POST(self):
                Refus.n += 1
                self.send_response(403)
                self.end_headers()
        srv, url = serveur(Refus)
        try:
            c = hs.CompteTest.__new__(hs.CompteTest)
            c._mail, c._ids_service, c._jwt_service, c._attendre = url, ("id", "s"), "jeton", lambda _: None
            with self.assertRaises(hs.NonAbouti):
                c._signe("(c bis) provision Mail", "POST", "/api/tenants/provision", {})
            self.assertEqual(Refus.n, 1, "un 403 ne se réessaie pas")
        finally:
            srv.shutdown()

    def test_nominal(self):
        if self.cle:
            os.environ["E2E_SABOTER"] = self.cle
        c = self.lancer()
        self.assertTrue(c.email.startswith("e2e-sso-") and c.email.endswith("@veridian.site"))
        self.assertEqual(c.hub_user_id, "uuid-hub-1")
        jwt, arrivee = c.session_mail("/console", mail=self.mail)
        self.assertEqual(jwt, JWT)
        self.assertEqual(arrivee, "/console?rebond=1")
        self.assertGreaterEqual(len(Faux.mdp), 24)  # mot de passe aléatoire
        c.supprimer()
        self.assertEqual(Faux.supprimes, [(c.email, True)])

    def test_csrf_manquant_donne_2(self):
        Faux.csrf = False
        with self.assertRaises(SystemExit) as r:
            self.lancer()
        self.assertEqual(r.exception.code, 2)
        self.assertIn("csrf", r.exception.etape)
        self.assertEqual(len(Faux.supprimes), 1, "le compte de test est retiré même en échec")

    def test_oidc_login_required_donne_2(self):
        Faux.erreur_oidc = True
        c = self.lancer()
        with self.assertRaises(SystemExit) as r:
            c.session_mail("/console", mail=self.mail)
        self.assertEqual(r.exception.code, 2)
        self.assertIn("oidc", r.exception.etape)
        c.supprimer()

    def test_page_finale_sans_jeton_donne_2(self):
        Faux.jeton_dans_page = False
        c = self.lancer()
        with self.assertRaises(SystemExit) as r:
            c.session_mail("/console", mail=self.mail)
        self.assertEqual(r.exception.code, 2)
        self.assertIn("page finale", r.exception.etape)
        c.supprimer()

    def test_main_codes_de_sortie(self):
        poser_cle()
        os.environ["HUB_API_SECRET_STAGING"] = "secret-mail-de-test"
        Faux.exige_compte_mail = True
        try:
            self.assertEqual(hs.main(["--hub", self.hub, "--mail", self.mail]), 0)
            self.assertEqual(FauxMail.provisions, [], "l'espace Mail de l'épreuve est retiré à la fin")
            Faux.jeton_accepte = False
            self.assertEqual(hs.main(["--hub", self.hub, "--mail", self.mail]), 1, "jeton refusé par Mail : défaut")
            Faux.jeton_accepte = True
            Faux.jeton_dans_page = False
            self.assertEqual(hs.main(["--hub", self.hub, "--mail", self.mail]), 2)
        finally:
            retirer_cle()
            del os.environ["HUB_API_SECRET_STAGING"]
            Faux.exige_compte_mail = False


class CasReveilOidc(Cas):
    """Run 50968443738 (22/12) : le staging de Mail se réveillait, l'OIDC répondait temporarily_unavailable quelques secondes."""

    def test_indisponible_puis_servi(self):
        Faux.indisponible, pauses = 2, []
        c = self.lancer()
        jwt, _ = c.session_mail("/console", mail=self.mail, attendre=pauses.append)
        self.assertEqual((jwt, pauses, Faux.autorisations), (JWT, [5, 10], 3))
        c.supprimer()

    def test_toujours_indisponible_donne_2(self):
        Faux.indisponible = 99
        c = self.lancer()
        with self.assertRaises(SystemExit) as r:
            c.session_mail("/console", mail=self.mail, attendre=lambda _: None, essais=3)
        self.assertEqual((r.exception.code, Faux.autorisations), (2, 3))
        c.supprimer()

    def test_autre_erreur_jamais_reessayee(self):
        Faux.erreur_oidc = True
        c = self.lancer()
        with self.assertRaises(SystemExit):
            c.session_mail("/console", mail=self.mail, attendre=lambda _: self.fail("login_required ne se réessaie pas"))
        self.assertEqual(Faux.autorisations, 1)
        c.supprimer()


class CasJetonAdmin(Cas):
    """CASA C6 : le Hub n'ouvre l'admin qu'au jeton de service Ed25519, un par requête."""

    def test_chaque_appel_admin_porte_son_jeton(self):
        c = self.lancer()
        c.supprimer()
        self.assertEqual(Faux.refus_jeton, [])
        self.assertEqual(Faux.supprimes, [(c.email, True)], "delete-tenant au jeton DELETE")

    def test_ancienne_cle_statique_seule_donne_2(self):
        class AncienneCle:
            def __call__(self, methode, url):
                return {"x-admin-secret": SECRET}
        with self.assertRaises(SystemExit) as r:
            hs.CompteTest.creer("proprio", hub=self.hub, signeur=AncienneCle())
        self.assertEqual(r.exception.code, 2)
        self.assertIn("users/create", r.exception.etape)

    def test_cle_etrangere_refusee(self):
        with self.assertRaises(SystemExit) as r:
            hs.CompteTest.creer("proprio", hub=self.hub, signeur=jah.Signeur(os.urandom(32), KID))
        self.assertEqual(r.exception.code, 2)
        self.assertIn("signature", Faux.refus_jeton)

    def test_cle_absente_donne_2_nomme(self):
        retirer_cle()
        with mock.patch.object(jah.SigneurCoffre, "si_present", return_value=None), self.assertRaises(SystemExit) as r:
            hs.CompteTest.creer("proprio", hub=self.hub)
        self.assertEqual(r.exception.code, 2)
        self.assertIn("jeton admin", r.exception.etape)

    def test_coffre_qui_refuse_donne_2_nomme(self):
        retirer_cle()
        with mock.patch.object(jah.SigneurCoffre, "si_present", return_value=jah.SigneurCoffre("false")), self.assertRaises(SystemExit) as r:
            hs.CompteTest.creer("proprio", hub=self.hub.replace("127.0.0.1", "localhost"))
        self.assertEqual(r.exception.code, 2)
        self.assertIn("non signé", r.exception.etape)

    def test_cle_lue_dans_l_environnement(self):
        poser_cle()
        try:
            c = hs.CompteTest.creer("proprio", hub=self.hub)
            c.supprimer()
            self.assertEqual(Faux.refus_jeton, [])
        finally:
            retirer_cle()


class CasJetonDeService(Cas):
    """La CI n'a plus le secret HMAC : provision et retrait de l'espace Mail passent par le jeton du compte de service."""

    def test_main_au_jeton_de_service(self):
        poser_cle()
        os.environ.pop("HUB_API_SECRET_STAGING", None)
        os.environ["NOTIFUSE_E2E_CLIENT_ID"], os.environ["NOTIFUSE_E2E_CLIENT_SECRET"] = CLIENT_ID, CLIENT_SECRET
        Faux.exige_compte_mail, Faux.auth_mail = True, []
        try:
            self.assertEqual(hs.main(["--hub", self.hub, "--mail", self.mail]), 0)
            self.assertEqual(Faux.auth_mail, ["bearer", "bearer"], "provision puis retrait, au jeton, jamais en HMAC")
            self.assertEqual(FauxMail.provisions, [])
            os.environ["NOTIFUSE_E2E_CLIENT_SECRET"] = "mauvais"
            self.assertEqual(hs.main(["--hub", self.hub, "--mail", self.mail]), 2, "compte de service refusé : non abouti, nommé")
        finally:
            retirer_cle()
            for k in ("NOTIFUSE_E2E_CLIENT_ID", "NOTIFUSE_E2E_CLIENT_SECRET"):
                os.environ.pop(k, None)
            Faux.exige_compte_mail = False

    def test_sans_aucune_authentification_mail_donne_2(self):
        poser_cle()
        for k in ("HUB_API_SECRET_STAGING", "NOTIFUSE_E2E_CLIENT_ID", "NOTIFUSE_E2E_CLIENT_SECRET"):
            os.environ.pop(k, None)
        Faux.exige_compte_mail = True
        try:
            self.assertEqual(hs.main(["--hub", self.hub, "--mail", self.mail]), 2)
        finally:
            retirer_cle()
            Faux.exige_compte_mail = False


if __name__ == "__main__":
    unittest.main()

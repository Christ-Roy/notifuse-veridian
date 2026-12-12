"""Hors ligne : hub_session.py contre un faux Hub et un faux Mail locaux (127.0.0.1, ports libres). Aucune connexion réelle.

    nice -n 19 python3 -m unittest scripts/e2e/test_hub_session.py   (ou python3 scripts/e2e/test_hub_session.py)
Mutant : E2E_SABOTER=1 omet l'étape csrf, le parcours nominal doit alors échouer."""
import json, os, sys, threading, unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import hub_session as hs  # noqa: E402

SECRET, JETON, JWT = "secret-de-test", "jeton-d-invitation", "eyJhbGciOiJFUzI1NiJ9.corps-de-test.signature"


class Faux:
    """Réglages de ce que les faux serveurs rendent."""
    csrf = True
    erreur_oidc = False
    jeton_dans_page = True
    jeton_accepte = True
    exige_compte_mail = False  # vrai pour main() : le parcours complet provisionne d'abord l'espace Mail
    mdp = None
    supprimes = []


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

    def do_POST(self):
        corps = self.lire()
        if self.path == "/api/admin/users/create":
            ok = self.headers.get("x-admin-secret") == SECRET
            return self.rendre(200 if ok else 401, {"supabase_user_id": "uuid-hub-1"})
        if self.path == "/api/admin/onboarding/invite":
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
        Faux.supprimes.append((d["email"], d.get("confirm")))
        self.rendre(200, {"ok": True})

    def do_GET(self):
        if self.path == "/api/auth/csrf":
            return self.rendre(200, {"csrfToken": "csrf-1"} if Faux.csrf else {})
        if self.path.startswith("/authorize"):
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
        if not self.headers.get("X-Veridian-Hub-Signature"):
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


class Cas(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.sh, cls.hub = serveur(FauxHub)
        cls.sm, cls.mail = serveur(FauxMail)
        FauxHub.mail, FauxMail.hub = cls.mail, cls.hub

    @classmethod
    def tearDownClass(cls):
        cls.sh.shutdown(); cls.sm.shutdown()

    def setUp(self):
        Faux.csrf, Faux.erreur_oidc, Faux.jeton_dans_page, Faux.mdp, Faux.supprimes = True, False, True, None, []
        self.cle = os.environ.pop("E2E_SABOTER", None)

    def tearDown(self):
        if self.cle is not None:
            os.environ["E2E_SABOTER"] = self.cle

    def lancer(self):
        return hs.CompteTest.creer("proprio", hub=self.hub, secret=SECRET)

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
        os.environ["ADMIN_SECRET_STAGING"] = SECRET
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
            del os.environ["ADMIN_SECRET_STAGING"]
            del os.environ["HUB_API_SECRET_STAGING"]
            Faux.exige_compte_mail = False


if __name__ == "__main__":
    unittest.main()

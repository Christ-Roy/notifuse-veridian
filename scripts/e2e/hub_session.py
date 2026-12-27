#!/usr/bin/env python3
"""Une session de Mail obtenue comme un humain : une vraie connexion au Hub, en HTTP pur (ni navigateur, ni mail, ni emprunt).

Depuis le 12/12, /api/sso/issue-magic-link répond 410 rebond_coupe : plus aucune épreuve n'emprunte une identité. Chaque personne d'une épreuve
est un compte de test du Hub (`e2e-sso-…@veridian.site`), créé puis supprimé.

Cinq étapes :
  (a) compte de test : users/create (organisation), onboarding/invite sans mail (le lien sort en `invite_url`, <hub>/onboard/<jeton>) ;
  (b) mot de passe : POST /api/onboarding/<jeton>/activate {password}, mot de passe aléatoire, jamais affiché ni écrit ;
  (c) session Hub : GET /api/auth/csrf puis POST /api/auth/callback/credentials, cookie authjs.session-token ;
  (d) session Mail : <mail>/veridian/oidc/start?prompt=none&next=<chemin> suivi jusqu'à la page qui pose auth_token dans localStorage ;
  (e) ménage : DELETE delete-tenant (confirm).

Le compte de Mail doit exister (espace provisionné avec owner_hub_user_id = compte.hub_user_id, ou sync-member) AVANT l'étape (d).

    from hub_session import CompteTest
    c = CompteTest.creer("proprio")          # (a)(b)(c)
    try:
        jwt, arrivee = c.session_mail("/console")   # (d)
    finally:
        c.supprimer()                         # (e)

Admin du Hub : jeton de service Ed25519 par requête (CASA C6, en-tête x-admin-jeton ; jeton_admin_hub.py), clé ADMIN_JETON_CLE_PRIVEE_STAGING
et ADMIN_JETON_KID_STAGING lues dans l'environnement, sinon ~/credentials/.all-creds.env. Jamais affichées. La clé statique
x-admin-secret n'ouvre plus rien au Hub.
Sortie : 0 prouvé, 1 défaut, 2 non abouti. Toute étape HTTP inattendue sort en 2 et nomme l'étape avec son code.
Essai de bout en bout (comptes réels) : python3 hub_session.py [--hub URL] [--mail URL] [--chemin /console] ; E2E_SABOTER=1 omet l'étape csrf."""
import argparse, atexit, http.cookiejar, json, os, re, secrets, subprocess, sys, time, urllib.error, urllib.parse, urllib.request

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import jeton_admin_hub  # noqa: E402
import jeton_service  # noqa: E402

HUB_STAGING = "https://hub.staging.veridian.site"
MAIL_STAGING = "https://notifuse.staging.veridian.site"  # notifuse_common.BASES["staging"]
DOMAINE = "veridian.site"
PREFIXE = "e2e-sso-"
UA = "Veridian-E2E-HubSession/1.0"


class NonAbouti(SystemExit):
    """Étape inattendue : sortie 2, nommée."""

    def __init__(self, etape, detail=""):
        self.etape = etape
        msg = f"NON ABOUTI : {etape}" + (f" ({detail})" if detail else "")
        print(msg, file=sys.stderr)
        super().__init__(2)


class Defaut(SystemExit):
    def __init__(self, quoi):
        print(f"DÉFAUT : {quoi}", file=sys.stderr)
        super().__init__(1)


class _SansRedirection(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a, **k):
        return None


class _Journal(urllib.request.HTTPRedirectHandler):
    """Suit les redirections et en garde la trace (les erreurs OIDC s'y lisent)."""

    def __init__(self):
        self.vues = []

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        self.vues.append(newurl)
        return super().redirect_request(req, fp, code, msg, headers, newurl)


def _signeur_admin():
    """Signeur du jeton de service admin du Hub ; sortie 2 nommée si la clé ou le kid manque, ou si la clé est illisible."""
    try:
        s = jeton_admin_hub.Signeur.depuis_env() or jeton_admin_hub.SigneurCoffre.si_present()
    except ValueError as e:
        raise NonAbouti("jeton admin du Hub", str(e))
    if s is None:
        raise NonAbouti("jeton admin du Hub absent", f"{jeton_admin_hub.NOM_CLE} ou {jeton_admin_hub.NOM_KID}, et pas de coffre (ops)")

    def signe(methode, url):
        try:
            return s(methode, url)
        except (RuntimeError, OSError, subprocess.TimeoutExpired) as e:
            raise NonAbouti("jeton admin du Hub non signé", str(e)[:160])
    return signe


def _http(opener, etape, methode, url, corps=None, form=None, entetes=None, ok=(200, 201), timeout=60):
    """Une requête ; rend (code, texte). Un code hors `ok` sort en 2 en nommant l'étape."""
    data, h = None, {"User-Agent": UA, **(entetes or {})}
    if corps is not None:
        data, h["Content-Type"] = json.dumps(corps).encode(), "application/json"
    elif form is not None:
        data, h["Content-Type"] = urllib.parse.urlencode(form).encode(), "application/x-www-form-urlencoded"
    req = urllib.request.Request(url, data=data, method=methode, headers=h)
    try:
        with opener.open(req, timeout=timeout) as r:
            code, texte = r.status, r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        code, texte = e.code, e.read().decode("utf-8", "replace")
    except (urllib.error.URLError, OSError) as e:
        raise NonAbouti(etape, f"injoignable : {str(e)[:100]}")
    if code not in ok:
        raise NonAbouti(etape, f"HTTP {code}")
    return code, texte


def _json(etape, texte):
    try:
        v = json.loads(texte)
    except ValueError:
        raise NonAbouti(etape, "réponse non JSON")
    return v if isinstance(v, dict) else {}


class CompteTest:
    def __init__(self, hub, email, signeur):
        self.hub, self.email, self.hub_user_id = hub.rstrip("/"), email, None
        self._signeur = signeur  # (méthode, URL) -> en-tête x-admin-jeton, un jeton par requête
        self.jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(self.jar))
        self.vivant = False

    # -- (a) à (c)
    @classmethod
    def creer(cls, etiquette, hub=HUB_STAGING, signeur=None, saboter=None):
        etiquette = re.sub(r"[^a-z0-9]", "", etiquette.lower())[:20] or "x"
        email = f"{PREFIXE}{int(time.time()) % 10**8}-{secrets.token_hex(3)}-{etiquette}@{DOMAINE}"
        c = cls(hub, email, signeur or _signeur_admin())
        atexit.register(c.supprimer, True)  # filet : jamais de compte de test oublié, même sur une sortie anticipée
        try:
            c._reveiller_hub()
            c._ouvrir_compte()
            c._connecter_hub(saboter)
        except BaseException:
            c.supprimer(silencieux=True)
            raise
        return c

    def _reveiller_hub(self, attendre=time.sleep, essais=36):
        """Le staging du Hub dort (Sablier) et, pendant son réveil, redirige toute requête vers elle-même (302/307). Run
        50814995533 (21/12) : « users/create (HTTP 307) ». On attend un vrai 200 de /api/health, sans suivre, 3 min au plus."""
        sans, vu = urllib.request.build_opener(_SansRedirection), ""
        for essai in range(essais):
            try:
                with sans.open(urllib.request.Request(f"{self.hub}/api/health", headers={"User-Agent": UA}), timeout=15) as r:
                    if r.status == 200:
                        return
                    vu = f"HTTP {r.status}"
            except urllib.error.HTTPError as e:
                vu = f"HTTP {e.code}"
            except (urllib.error.URLError, OSError) as e:
                vu = f"injoignable : {str(e)[:100]}"
            if essai < essais - 1:
                attendre(5)
        raise NonAbouti("(a) réveil du Hub de staging", f"{vu} après {essais} essais")

    def _admin(self, etape, methode, route, corps):
        url = f"{self.hub}/api/admin/{route}"
        return _json(etape, _http(urllib.request.build_opener(), etape, methode, url, corps=corps,
                                  entetes=self._signeur(methode, url))[1])

    def _ouvrir_compte(self):
        r = self._admin("(a) users/create", "POST", "users/create", {"email": self.email, "name": "TEST E2E SSO", "organisation": True})
        self.vivant = True
        self.hub_user_id = r.get("supabase_user_id") or r.get("user_id") or (r.get("user") or {}).get("supabase_user_id")
        if not self.hub_user_id:
            raise NonAbouti("(a) users/create", "identifiant du compte absent de la réponse")
        r = self._admin("(a) onboarding/invite", "POST", "onboarding/invite", {"email": self.email, "sendEmail": False, "apps": ["hub"], "invitedBy": "TEST E2E SSO"})
        m = re.search(r"/onboard/([^/?#]+)", r.get("invite_url") or "")
        if not m:
            raise NonAbouti("(a) onboarding/invite", "invite_url absent ou sans jeton")
        mdp = secrets.token_urlsafe(24)  # jamais affiché, jamais écrit
        _http(self.opener, "(b) onboarding/activate", "POST", f"{self.hub}/api/onboarding/{m.group(1)}/activate", corps={"password": mdp},
              entetes={"Origin": self.hub})
        self._mdp = mdp

    def _connecter_hub(self, saboter=None):
        if saboter is None:
            saboter = os.environ.get("E2E_SABOTER") == "1"
        form = {"email": self.email, "password": self._mdp, "json": "true"}
        if not saboter:  # étape csrf (le mutant du test l'omet)
            _, t = _http(self.opener, "(c) auth/csrf", "GET", f"{self.hub}/api/auth/csrf")
            csrf = _json("(c) auth/csrf", t).get("csrfToken")
            if not csrf:
                raise NonAbouti("(c) auth/csrf", "csrfToken absent")
            form["csrfToken"] = csrf
        sans = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(self.jar), _SansRedirection)
        _http(sans, "(c) auth/callback/credentials", "POST", f"{self.hub}/api/auth/callback/credentials", form=form,
              entetes={"Origin": self.hub}, ok=(200, 302, 303))
        if not any("authjs" in k.name and ".session-token" in k.name for k in self.jar):
            raise NonAbouti("(c) session Hub", "cookie authjs.session-token absent")
        self._mdp = None

    # -- (d)
    def session_mail(self, chemin="/console", mail=MAIL_STAGING, attendre=time.sleep, essais=6):
        """Rend (JWT de Mail pour Authorization: Bearer, chemin d'arrivée). Jamais affiché. chemin=None : Mail choisit l'atterrissage.

        `temporarily_unavailable` (RFC 6749 §4.1.2.1 : réessayer plus tard) se réessaie, et lui seul : run 50968443738 (22/12),
        le staging de Mail endormi se réveillait sur la provision (04:51:24), son client OIDC se rebranchait à 04:51:33, et
        l'étape (d) tombait dans cet intervalle. Toute autre erreur OIDC sort en 2 tout de suite."""
        url = f"{mail.rstrip('/')}/veridian/oidc/start?" + urllib.parse.urlencode({"prompt": "none", **({"next": chemin} if chemin else {})})
        etape = "(d) oidc/start"
        for essai in range(1, essais + 1):
            journal = _Journal()
            op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(self.jar), journal)
            _, html = _http(op, etape, "GET", url)
            erreurs = [e for vue in journal.vues for e in urllib.parse.parse_qs(urllib.parse.urlparse(vue).query).get("error", [])]
            if not erreurs:
                break
            if erreurs[0] != "temporarily_unavailable" or essai == essais:
                raise NonAbouti(etape, f"redirection OIDC en erreur : {erreurs[0]}" + (f" ({essai} essais)" if essai > 1 else ""))
            attendre(5 * essai)
        if urllib.parse.urlparse(journal.vues[-1] if journal.vues else url).path == "/console/signin":
            raise NonAbouti(etape, "renvoyé à la page de connexion, pas de session Hub reconnue")
        m = re.search(r"localStorage\.setItem\('auth_token',\s*(\"(?:[^\"\\]|\\.)*\")", html)
        if not m:
            fin = urllib.parse.urlparse(journal.vues[-1] if journal.vues else url).path
            texte = re.sub(r"\s+", " ", re.sub(r"<(script|style)[^>]*>.*?</\1>|<[^>]+>", " ", html, flags=re.S)).strip()[:160]
            raise NonAbouti("(d) page finale de Mail", f"aucun jeton auth_token ; arrivée {fin} ; page : {texte!r}")
        jwt = json.loads(m.group(1))
        arrivee = re.search(r"window\.location\.replace\((\"(?:[^\"\\]|\\.)*\")\)", html)
        return jwt, (json.loads(arrivee.group(1)) if arrivee else None)

    # -- (c bis) le callback OIDC de Mail ne crée jamais de compte (fiche 109) : l'épreuve provisionne, comme le Hub, un espace
    # Mail jetable dont le compte de test est propriétaire (route signée /api/tenants/provision), retiré à la fin.
    # Authentification : le jeton du compte de service plateforme du Hub (NOTIFUSE_E2E_CLIENT_ID/_SECRET, la CI depuis le
    # 13/12/2026), sinon la signature HMAC (HUB_API_SECRET_STAGING, lancement local sur le bastion).
    def ouvrir_mail(self, mail=MAIL_STAGING, secret=None):
        secret = secret or os.environ.get("HUB_API_SECRET_STAGING", "")
        self._ids_service = jeton_service.identifiants()
        if not self._ids_service and not secret:
            raise NonAbouti("(c bis) provision Mail", "ni jeton de service (NOTIFUSE_E2E_CLIENT_ID/_SECRET) ni HUB_API_SECRET_STAGING")
        self.espace = "tst" + secrets.token_hex(5)
        self._mail, self._secret_mail, self._jwt_service = mail.rstrip("/"), secret, None
        self._signe("(c bis) provision Mail", "POST", "/api/tenants/provision",
                    {"tenant_id": self.espace, "owner_email": self.email, "owner_hub_user_id": self.hub_user_id, "plan": "free"})

    def _signe(self, etape, methode, route, corps):
        raw = json.dumps(corps)
        if getattr(self, "_ids_service", None):
            if not self._jwt_service:
                try:
                    self._jwt_service = jeton_service.jeton(self.hub, *self._ids_service)
                except (jeton_service.Refus, jeton_service.NonAbouti) as e:
                    raise NonAbouti(etape, f"jeton de service : {e}")
            entetes = {"Authorization": f"Bearer {self._jwt_service}"}
        else:
            sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "internal", "http", "agentcli"))
            from notifuse_common import hmac_headers  # signature v2 du Hub, la même que la CLI embarquée
            entetes = hmac_headers(self._secret_mail, raw, methode, route)
        # 20/12 : le staging de Mail s'endort (Sablier) ; le réveil répond 307 puis 50x pendant ~45 s. Run 50554068424 :
        # « (c bis) provision Mail (HTTP 307) » deux fois. Même régime que jeton_service : 16 essais, ~140 s au plus.
        attendre = getattr(self, "_attendre", time.sleep)
        derniere = ""
        for essai in range(1, jeton_service.ESSAIS + 1):
            req = urllib.request.Request(self._mail + route, data=raw.encode(), method=methode,
                                         headers={"Content-Type": "application/json", "User-Agent": UA, **entetes})
            try:
                with urllib.request.urlopen(req, timeout=60) as r:
                    return r.status
            except urllib.error.HTTPError as e:
                if e.code not in (307, 502, 503, 504):
                    raise NonAbouti(etape, f"HTTP {e.code}")
                derniere = f"HTTP {e.code}"
            except (urllib.error.URLError, OSError) as e:
                derniere = f"injoignable : {str(e)[:100]}"
            if essai < jeton_service.ESSAIS:
                attendre(jeton_service.pause(essai))
        raise NonAbouti(etape, f"{derniere} après {jeton_service.ESSAIS} essais (Mail de staging endormi ?)")

    def retirer_mail(self):
        if getattr(self, "espace", None):
            try:
                self._signe("(e) retrait espace Mail", "POST", "/api/veridian/admin/wipe-test-tenants",
                            {"tenant_ids": [self.espace], "safety_client_prefixes": ["canary", "robertbrunon", "robertstagingtest"],
                             "include_orphans": False})
            except SystemExit:
                print(f"note : espace de test {self.espace} non retiré (le GC staging le reprendra)", file=sys.stderr)
            self.espace = None

    # -- (e)
    def supprimer(self, silencieux=False):
        if not self.vivant:
            return
        self.vivant = False
        try:
            url = f"{self.hub}/api/admin/delete-tenant"
            _http(urllib.request.build_opener(), "(e) delete-tenant", "DELETE", url,
                  corps={"email": self.email, "confirm": True}, entetes=self._signeur("DELETE", url), ok=(200, 201, 404))
        except SystemExit:
            if not silencieux:
                raise


def verifier_jeton(jwt, mail=MAIL_STAGING):
    """Le jeton obtenu ouvre vraiment Mail : user.me répond 200 avec lui. Un refus (401/403) est un DÉFAUT (1)."""
    opener = urllib.request.build_opener()
    code, _ = _http(opener, "(e) user.me avec le jeton", "GET", mail.rstrip("/") + "/api/user.me",
                    entetes={"Authorization": "Bearer " + jwt}, ok=(200, 401, 403))
    if code != 200:
        raise Defaut(f"Mail refuse le jeton obtenu par la connexion (HTTP {code})")


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--hub", default=HUB_STAGING)
    ap.add_argument("--mail", default=MAIL_STAGING)
    ap.add_argument("--chemin", default="/console")
    a = ap.parse_args(argv)
    try:
        c = CompteTest.creer("essai", hub=a.hub)
        try:
            c.ouvrir_mail(mail=a.mail)
            jwt, arrivee = c.session_mail(a.chemin, mail=a.mail)
            verifier_jeton(jwt, mail=a.mail)
        finally:
            c.retirer_mail()
            c.supprimer()
    except SystemExit as e:
        return e.code if isinstance(e.code, int) else 2
    print(f"PROUVÉ : session de Mail obtenue, arrivée {arrivee}, jeton de {len(jwt)} caractères (non affiché)")
    return 0


if __name__ == "__main__":
    sys.exit(main())

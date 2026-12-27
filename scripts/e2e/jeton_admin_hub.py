"""Jeton de service admin du Hub (CASA C6) pour les épreuves de Mail : un jeton par requête, en-tête `x-admin-jeton`.

Le Hub refuse la clé statique `x-admin-secret` depuis C6. Contrat (veridian-hub, lib/admin/jeton-service.ts et
scripts/jeton-admin.py) : JWT EdDSA, en-tête {alg, typ, kid}, charge {sub, aud = origine du Hub, iat, exp (60 s ici,
120 au plus), jti à usage unique, htm = méthode, htu = chemin}. Sur `delete-tenant`, une clé courante ne vise qu'un compte
d'épreuve (`e2e-sso-…@veridian.site`), ce que sont les comptes de hub_session.

Clés : ADMIN_JETON_CLE_PRIVEE_STAGING (PEM PKCS8 Ed25519, `\\n` littéraux admis) et ADMIN_JETON_KID_STAGING, lues dans
l'environnement puis dans ~/credentials/.all-creds.env. Jamais affichées. Sur le bastion, aucune clé : le coffre signe (SigneurCoffre).

Signature : `cryptography` si la bibliothèque est là, sinon Ed25519 de RFC 8032 en Python pur (le runner CI n'a pas
`cryptography`). Les deux rendent les mêmes octets (Ed25519 est déterministe), ce que test_jeton_admin_hub.py vérifie,
avec le vecteur 1 du RFC. Le calcul pur n'est pas à temps constant : acceptable pour une clé d'épreuve signant sur le
runner, jamais pour un service exposé."""
import base64
import hashlib
import json
import os
import secrets
import shutil
import socket
import subprocess
import time
from urllib.parse import urlsplit

EN_TETE = "x-admin-jeton"
NOM_CLE, NOM_KID = "ADMIN_JETON_CLE_PRIVEE_STAGING", "ADMIN_JETON_KID_STAGING"
DUREE_S = 60
CREDS = os.path.expanduser("~/credentials/.all-creds.env")
_PREFIXE_PKCS8 = bytes.fromhex("302e020100300506032b657004220420")  # PKCS8 d'une clé Ed25519 : 16 octets puis la graine

# --------------------------------------------------------------------------- Ed25519, RFC 8032 §5.1 et §6
_P = 2 ** 255 - 19
_Q = 2 ** 252 + 27742317777372353535851937790883648493
_D = -121665 * pow(121666, _P - 2, _P) % _P
_RAC_M1 = pow(2, (_P - 1) // 4, _P)


def _inv(x):
    return pow(x, _P - 2, _P)


def _x_depuis_y(y, signe):
    if y >= _P:
        return None
    x2 = (y * y - 1) * _inv(_D * y * y + 1) % _P
    if x2 == 0:
        return None if signe else 0
    x = pow(x2, (_P + 3) // 8, _P)
    if (x * x - x2) % _P:
        x = x * _RAC_M1 % _P
    if (x * x - x2) % _P:
        return None
    return _P - x if (x & 1) != signe else x


_GY = 4 * _inv(5) % _P
_GX = _x_depuis_y(_GY, 0)
_G = (_GX, _GY, 1, _GX * _GY % _P)
_NEUTRE = (0, 1, 1, 0)


def _plus(a, b):
    A = (a[1] - a[0]) * (b[1] - b[0]) % _P
    B = (a[1] + a[0]) * (b[1] + b[0]) % _P
    C = 2 * a[3] * b[3] * _D % _P
    D = 2 * a[2] * b[2] % _P
    E, F, G, H = B - A, D - C, D + C, B + A
    return (E * F, G * H, F * G, E * H)


def _fois(s, pt):
    r = _NEUTRE
    while s > 0:
        if s & 1:
            r = _plus(r, pt)
        pt = _plus(pt, pt)
        s >>= 1
    return r


def _egal(a, b):
    return (a[0] * b[2] - b[0] * a[2]) % _P == 0 and (a[1] * b[2] - b[1] * a[2]) % _P == 0


def _compresser(pt):
    zi = _inv(pt[2])
    x, y = pt[0] * zi % _P, pt[1] * zi % _P
    return int.to_bytes(y | ((x & 1) << 255), 32, "little")


def _decompresser(octets):
    y = int.from_bytes(octets, "little")
    signe, y = y >> 255, y & ((1 << 255) - 1)
    x = _x_depuis_y(y, signe)
    return None if x is None else (x, y, 1, x * y % _P)


def _h_modq(octets):
    return int.from_bytes(hashlib.sha512(octets).digest(), "little") % _Q


def _etendre(graine):
    h = hashlib.sha512(graine).digest()
    a = int.from_bytes(h[:32], "little")
    a &= (1 << 254) - 8
    a |= 1 << 254
    return a, h[32:]


def publique(graine):
    """Clé publique (32 octets) d'une graine Ed25519."""
    return _compresser(_fois(_etendre(graine)[0], _G))


def signer_pur(graine, message):
    a, prefixe = _etendre(graine)
    A = _compresser(_fois(a, _G))
    r = _h_modq(prefixe + message)
    R = _compresser(_fois(r, _G))
    s = (r + _h_modq(R + A + message) * a) % _Q
    return R + int.to_bytes(s, 32, "little")


def verifier(cle_publique, message, signature):
    """Vérifie une signature Ed25519 (sert au faux Hub des tests et à l'autotest)."""
    if len(signature) != 64 or len(cle_publique) != 32:
        return False
    A, R = _decompresser(cle_publique), _decompresser(signature[:32])
    s = int.from_bytes(signature[32:], "little")
    if A is None or R is None or s >= _Q:
        return False
    h = _h_modq(signature[:32] + cle_publique + message)
    return _egal(_fois(s, _G), _plus(R, _fois(h, A)))


def signer(graine, message):
    try:
        from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
    except ImportError:
        return signer_pur(graine, message)
    return Ed25519PrivateKey.from_private_bytes(graine).sign(message)


# --------------------------------------------------------------------------- clés et jeton
def graine_depuis_pem(pem):
    """Graine (32 octets) d'un PEM PKCS8 Ed25519. ValueError si ce n'en est pas un."""
    corps = "".join(l for l in pem.replace("\\n", "\n").splitlines() if l.strip() and not l.startswith("-----"))
    der = base64.b64decode(corps)
    if len(der) != 48 or not der.startswith(_PREFIXE_PKCS8):
        raise ValueError("clé non Ed25519 (PKCS8 PEM attendu)")
    return der[16:]


def pem_depuis_graine(graine):
    b = base64.b64encode(_PREFIXE_PKCS8 + graine).decode()
    return f"-----BEGIN PRIVATE KEY-----\n{b}\n-----END PRIVATE KEY-----\n"


def _b64u(octets):
    return base64.urlsafe_b64encode(octets).rstrip(b"=").decode()


def _json_b64u(obj):
    return _b64u(json.dumps(obj, separators=(",", ":")).encode())


def _lire(nom, chemin):
    if os.environ.get(nom):
        return os.environ[nom]
    try:
        with open(chemin, encoding="utf-8") as f:
            lignes = f.read().splitlines()
    except OSError:
        return None
    for ligne in lignes:
        k, _, v = ligne.strip().partition("=")
        if k.replace("export ", "").strip() == nom and v.strip():
            v = v.strip()
            return v[1:-1] if len(v) >= 2 and v[0] == v[-1] and v[0] in "'\"" else v
    return None


class Signeur:
    """Fabrique l'en-tête `x-admin-jeton` d'UNE requête (méthode, URL complète)."""

    def __init__(self, graine, kid, sub=None):
        self._graine, self.kid = graine, kid
        self.sub = sub or os.environ.get("JETON_SUB") or f"e2e-mail@{socket.gethostname()}"[:128]

    @classmethod
    def depuis_env(cls, chemin=None):
        """None si la clé ou le kid manque (l'appelant sort en « non abouti »). ValueError si la clé n'est pas Ed25519."""
        chemin = chemin or CREDS
        pem, kid = _lire(NOM_CLE, chemin), _lire(NOM_KID, chemin)
        if not pem or not kid:
            return None
        return cls(graine_depuis_pem(pem), kid)

    def jeton(self, methode, url, maintenant=None):
        u = urlsplit(url)
        iat = int(maintenant if maintenant is not None else time.time())
        charge = {"sub": self.sub, "aud": f"{u.scheme}://{u.netloc}", "iat": iat, "exp": iat + DUREE_S,
                  "jti": secrets.token_urlsafe(18), "htm": methode.upper(), "htu": u.path}
        signant = f"{_json_b64u({'alg': 'EdDSA', 'typ': 'JWT', 'kid': self.kid})}.{_json_b64u(charge)}"
        return f"{signant}.{_b64u(signer(self._graine, signant.encode()))}"

    def __call__(self, methode, url):
        return {EN_TETE: self.jeton(methode, url)}


class SigneurCoffre:
    """Même contrat que Signeur, sans clé sur la machine : `ops signer hub-admin courant --staging` signe chaque requête (60 s, jti fixés
    par le coffre). Le niveau courant suffit : les épreuves ne visent que des comptes `e2e-sso-…`. RuntimeError si le coffre refuse."""

    def __init__(self, commande="ops", sub=None):
        self.commande = commande
        self.sub = sub or os.environ.get("JETON_SUB") or f"e2e-mail@{socket.gethostname()}"[:128]

    @classmethod
    def si_present(cls, commande="ops"):
        return cls(commande) if shutil.which(commande) else None

    def jeton(self, methode, url):
        u = urlsplit(url)
        if "staging" not in u.netloc:
            raise RuntimeError(f"le coffre ne signe ici que pour le staging, pas {u.netloc}")
        r = subprocess.run([self.commande, "signer", "hub-admin", "courant", "--staging"], capture_output=True, text=True, timeout=90,
                           input=json.dumps({"sub": self.sub, "htm": methode.upper(), "htu": u.path}))
        jeton = r.stdout.strip()
        if r.returncode != 0 or jeton.count(".") != 2:
            raise RuntimeError(f"signature au coffre non rendue (code {r.returncode})")
        return jeton

    def __call__(self, methode, url):
        return {EN_TETE: self.jeton(methode, url)}

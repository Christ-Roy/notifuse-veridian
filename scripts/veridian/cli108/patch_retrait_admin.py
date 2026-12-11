"""Phase 2 de la fiche 108 (NON APPLIQUÉE) : retrait de l'emprunt issue-magic-link et de la super-clé HMAC dans
`notifuse-admin`. À appliquer seulement quand le Hub sert l'échange RFC 8693 en prod ET qu'une commande admin passe en vrai
avec son jeton (preuve à joindre à la fiche 108).

Usage : python3 patch_retrait_admin.py <chemin/vers/notifuse_common.py>
Le script échoue si une ancre manque : il ne modifie rien à moitié (écriture en fin de passe).
"""
import re
import sys

path = sys.argv[1]
src = open(path, encoding="utf-8").read()


def sub_once(pattern, repl, text):
    new, n = re.subn(pattern, lambda m: repl, text, count=1, flags=re.S | re.M)
    assert n == 1, f"ancre introuvable : {pattern[:70]!r}"
    return new


# 1. owner_login_url (emprunt) supprimée : le propriétaire n'est plus emprunté, seul le jeton de la personne compte
src = sub_once(r"^def owner_login_url\(.*?(?=^def owner_jwt\()", "", src)

# 2. _owner_jwt_impl : jeton du Hub uniquement
src = sub_once(r"^def _owner_jwt_impl\(.*?(?=^def apikey_for\()",
               'def _owner_jwt_impl(env, tenant_id, email=DEFAULT_OWNER_EMAIL):\n'
               '    """Jeton de la personne (JWT d\'app du Hub). Plus d\'emprunt (fiche 108, phase 2)."""\n'
               '    return hub_app_jwt(env)\n\n\n', src)

# 3. call_hmac : Bearer du Hub partout, plus aucune signature HMAC de la super-clé
src = sub_once(r"^def call_hmac\(.*?(?=\n\n\ndef )",
               'def call_hmac(env, method, route, body=None):\n'
               '    """Tape une route du Hub avec le JWT d\'app de la personne. La super-clé HMAC n\'est plus utilisée (fiche 108)."""\n'
               '    url = BASES[env] + route\n'
               '    headers = {"Content-Type": "application/json", "Authorization": f"Bearer {hub_app_jwt(env)}"}\n'
               '    raw = json.dumps(body) if body is not None else None\n'
               '    return _request(url, method, headers, raw)',
               src)

# 4. magic-link : refusé partout
src = sub_once(r"^def cmd_magic_link\(a\):.*?(?=\n\n\ndef )",
               'def cmd_magic_link(a):\n'
               '    die("magic-link retiré (fiche 108, phase 2) : aucun lien de connexion pour un autre compte.", code=2)',
               src)

# 5. échappatoire et routage : plus de route d'emprunt
src = sub_once(r'^    \("sso:issue-magic-link", "POST", "/api/sso/issue-magic-link", "hmac", \[\]\),\n', '', src)
src = sub_once(r'^    "magic-link": \["/api/sso/issue-magic-link"\],\n', '', src)

open(path, "w", encoding="utf-8").write(src)
print("PHASE2 PATCH OK")

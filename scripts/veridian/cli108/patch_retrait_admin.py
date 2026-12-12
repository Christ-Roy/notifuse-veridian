"""Phase 2 de la fiche 108 : retrait de l'emprunt d'identité (issue-magic-link) dans `notifuse-admin`. Appliquée le 12/12/2026,
après la coupure du rebond côté serveur (410 rebond_coupe vu en prod sur 92ea45872) : le chemin était mort, on le retire.
La signature HMAC des routes d'administration (call_hmac) RESTE : elle sert le provisionnement du Hub, le GC staging,
orphelins-e2e.sh et tests/notifuse.sh, qui ne basculeront qu'avec client_credentials (VER-283, rotation du secret ensuite).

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


OWNER_JWT_IMPL = '''def _owner_jwt_impl(env, tenant_id, email=DEFAULT_OWNER_EMAIL):
    """Jeton de la personne (JWT d'app du Hub), avec SES droits. Plus d'emprunt d'un propriétaire (fiche 108, phase 2)."""
    if hub_token_present():
        return hub_app_jwt(env)
    die("aucun jeton du Hub : l'emprunt d'un propriétaire est retiré (fiche 108). "
        "Connectez-vous (veridian login) pour agir avec VOS droits, ou entrez chez le client par hub open.", code=2)


'''

CMD_MAGIC_LINK = '''def cmd_magic_link(a):
    die("magic-link retiré (fiche 108, phase 2) : aucun lien de connexion pour un autre compte ; "
        "l'assistance passe par hub open.", code=2)'''

# 1. owner_login_url (emprunt) supprimée : le propriétaire n'est plus emprunté, seul le jeton de la personne compte
src = sub_once(r"^def owner_login_url\(.*?(?=^# -+ jeton d'accès du Hub)", "", src)

# 2. _owner_jwt_impl : jeton du Hub uniquement, sinon arrêt net (aucun appel signé)
src = sub_once(r"^def _owner_jwt_impl\(.*?(?=^def apikey_for\()", OWNER_JWT_IMPL, src)

# 3. magic-link : refusé partout
src = sub_once(r"^def cmd_magic_link\(a\):.*?(?=\n\n\ndef )", CMD_MAGIC_LINK, src)

open(path, "w", encoding="utf-8").write(src)
print("PHASE2 PATCH OK")

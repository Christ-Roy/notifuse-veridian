#!/usr/bin/env python3
"""Déplacer un espace, le ramener, le nettoyer, depuis le bastion (fiche 128). L'outil tourne dans un conteneur de Mail, qui a déjà ses accès.

    python3 scripts/base-partagee/espace.py staging ramener  <espace>
    python3 scripts/base-partagee/espace.py staging nettoyer <espace>
    python3 scripts/base-partagee/espace.py staging deplacer <espace>      (aussi : comparer, degeler)
    python3 scripts/base-partagee/espace.py staging droits -               une fois, puis après chaque nouvelle table

Le rôle de déplacement n'a de mot de passe que le temps d'un geste : tiré au hasard, valable deux heures, posé sous forme de vérificateur SCRAM
(le mot de passe n'apparaît donc ni dans les journaux de PostgreSQL ni ici), passé par l'entrée standard, puis le rôle est refermé (NOLOGIN).
L'archive contient les données du client : elle reste dans le volume privé du conteneur et est effacée à la fin.
Sortie : celle de l'outil (0 fait, 1 différent, 2 non abouti)."""
import base64
import hashlib
import hmac
import os
import re
import secrets
import subprocess
import sys

K = [os.path.expanduser("~/.local/opt/k8s/kubectl"), "--kubeconfig", os.path.expanduser("~/.kube/veridian.yaml")]
ROLE, BASE = "notifuse_deplace", "notifuse_partagee"
AVEC_ARCHIVE, SANS_ARCHIVE = {"deplacer", "ramener"}, {"nettoyer", "degeler", "comparer", "droits"}


def non_abouti(m):
    print("NON ABOUTI : " + m, file=sys.stderr)
    sys.exit(2)


def verificateur(mdp, sel=None, tours=4096):
    """SCRAM-SHA-256 tel que PostgreSQL le range (RFC 5802) : SCRAM-SHA-256$tours:sel$StoredKey:ServerKey."""
    sel = sel or secrets.token_bytes(16)
    s = hashlib.pbkdf2_hmac("sha256", mdp.encode(), sel, tours)
    h = lambda m: hmac.new(s, m, hashlib.sha256).digest()
    b = lambda x: base64.b64encode(x).decode()
    return f"SCRAM-SHA-256${tours}:{b(sel)}${b(hashlib.sha256(h(b'Client Key')).digest())}:{b(h(b'Server Key'))}"


def psql_admin(env):
    if env == "staging":
        return K + ["-n", "notifuse-staging", "exec", "-i", "deploy/notifuse-staging-db", "--", "psql", "-U", "postgres"]
    p = subprocess.run(K + ["-n", "bases", "get", "cluster", "pg-saas", "-o", "jsonpath={.status.currentPrimary}"], capture_output=True, text=True, timeout=60)
    if p.returncode or not re.fullmatch(r"pg-saas-\d+", p.stdout):
        non_abouti("maître de pg-saas introuvable")
    return K + ["-n", "bases", "exec", "-i", p.stdout, "-c", "postgres", "--", "psql"]


def sql(admin, q):
    p = subprocess.run(admin + ["-X", "-Atq", "-v", "ON_ERROR_STOP=1", "-d", BASE], input=q, capture_output=True, text=True, timeout=120)
    if p.returncode:
        non_abouti("droits du rôle de déplacement : " + re.sub(r"SCRAM\S+", "…", p.stderr)[-300:])
    return p.stdout.strip()


def main():
    if len(sys.argv) != 4 or sys.argv[1] not in ("staging", "prod") or sys.argv[2] not in AVEC_ARCHIVE | SANS_ARCHIVE:
        print(__doc__)
        return 2
    env, geste, ws = sys.argv[1:]
    if not re.fullmatch(r"[a-z0-9_-]{1,40}", ws):
        non_abouti("identifiant d'espace refusé")
    admin = psql_admin(env)
    ns, app = ("notifuse-staging", "notifuse-staging-notifuse") if env == "staging" else ("notifuse", "notifuse")
    mdp = secrets.token_urlsafe(32)
    sql(admin, f"""SET lock_timeout = '5s';
DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '{ROLE}') THEN CREATE ROLE {ROLE}; END IF; END $$;
ALTER ROLE {ROLE} LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT CONNECTION LIMIT 10;
DO $$ BEGIN EXECUTE format('ALTER ROLE {ROLE} PASSWORD %L VALID UNTIL %L', '{verificateur(mdp)}', now() + interval '2 hours'); END $$;
GRANT CONNECT ON DATABASE {BASE} TO {ROLE};
GRANT SET ON PARAMETER session_replication_role TO {ROLE};""")
    try:
        archive = f"/tmp/archives/{ws}.jsonl"
        # /tmp est ici un volume privé au conteneur, effacé avec lui ; TMPDIR ailleurs, sinon l'outil refuse d'y poser des données personnelles.
        commande = "mkdir -p -m 700 /tmp/archives && " + ('rm -f "$3" && ' if geste in AVEC_ARCHIVE else "") + (
            'TMPDIR=/tmp/aucun ESPACE_MDP_ENTREE=1 /app/espace "$1" "$2"' + (' "$3"' if geste in AVEC_ARCHIVE else "") + '; c=$?; rm -f "$3"; exit $c')
        cible = ROLE if geste == "droits" else ws
        return subprocess.run(K + ["-n", ns, "exec", "-i", f"deploy/{app}", "--", "sh", "-c", commande, "espace", geste, cible, archive],
                              input=mdp + "\n", text=True, timeout=7200).returncode
    finally:
        sql(admin, f"ALTER ROLE {ROLE} NOLOGIN PASSWORD NULL;")


if __name__ == "__main__":
    # Vecteur de la RFC 7677 : sans ce contrôle, un vérificateur faux se lirait comme « mauvais mot de passe ».
    v = verificateur("pencil", base64.b64decode("W22ZaJ0SNY7soEsUEjb6gQ=="))
    if v != "SCRAM-SHA-256$4096:W22ZaJ0SNY7soEsUEjb6gQ==$WG5d8oPm3OtcPnkdi4Uo7BkeZkBFzpcXkuLmtbsT4qY=:wfPLwcE6nTWhTAmQ7tl2KeoiWGPlZqQxSrmfPwDl2dU=":
        non_abouti("vérificateur SCRAM faux")
    sys.exit(main())

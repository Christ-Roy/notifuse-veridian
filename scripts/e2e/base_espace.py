"""Ouvrir la base d'un espace de PRÉPRODUCTION, où qu'il vive (fiche 119).

Un espace a sa base (notifuse_ws_<id>) ou des lignes dans la base partagée. Dans la base partagée, l'administrateur `postgres` IGNORE la
protection par client : un UPDATE sans filtre toucherait tous les espaces. entree() prend donc l'identité du compte applicatif et le
contexte de CET espace : la même requête marche des deux côtés, et ne voit que lui.

    from base_espace import psql
    p = psql("tst123", "SELECT count(*) FROM contacts")      # p.returncode, p.stdout, p.stderr
    python3 scripts/e2e/base_espace.py <espace> 'SELECT …'   # à la main
    python3 scripts/e2e/base_espace.py --autotest"""
import os
import re
import subprocess
import sys

KUBECTL = [os.path.expanduser("~/.local/opt/k8s/kubectl"), "--kubeconfig", os.path.expanduser("~/.kube/veridian.yaml"), "-n", "notifuse-staging",
           "exec", "-i", "deploy/notifuse-staging-db", "--", "psql", "-X", "-U", "postgres", "-v", "ON_ERROR_STOP=1", "-Atq", "-d"]
PARTAGEE = "notifuse_partagee"
# Ce qui changerait de session ou de transaction. « UPDATE … SET col = » est permis : SET n'est refusé qu'en début d'instruction.
SESSION = re.compile(r"(?:^|;)\s*(?:set|reset|discard|begin|start|commit|end|rollback|abort)\b|set_config|\\", re.I)


def _lancer(base, q, timeout):
    return subprocess.run(KUBECTL + [base], input=q, capture_output=True, text=True, timeout=timeout)


def entree(ws, partage, q):
    """(base, requête) : où la jouer et sous quelle identité."""
    if not re.fullmatch(r"[a-z0-9_-]{1,40}", ws):
        raise ValueError("identifiant d'espace refusé")
    if not partage:
        return "notifuse_ws_" + ws.replace("-", "_"), q
    if SESSION.search(re.sub(r"'[^']*'", "''", q)):
        raise ValueError("dans la base partagée, une requête ne change ni de session ni de transaction")
    return PARTAGEE, f"SET app.workspace_id = '{ws}'; SET ROLE notifuse_app;\n{q}"


def est_partage(ws, timeout=60):
    if not re.fullmatch(r"[a-z0-9_-]{1,40}", ws):
        raise ValueError("identifiant d'espace refusé")
    p = _lancer("notifuse_system", "SELECT to_regclass('veridian_espace_partage') IS NOT NULL", timeout)
    if p.returncode == 0 and p.stdout.strip() == "f":
        return False
    if p.returncode == 0 and p.stdout.strip() == "t":
        p = _lancer("notifuse_system", f"SELECT count(*) FROM veridian_espace_partage WHERE workspace_id = '{ws}' AND etat = 'actif'", timeout)
    if p.returncode or p.stdout.strip() not in ("0", "1"):
        raise RuntimeError("placement de l'espace illisible : " + p.stderr.strip()[-200:])
    return p.stdout.strip() == "1"


def psql(ws, q, timeout=60):
    return _lancer(*entree(ws, est_partage(ws, timeout), q), timeout)


def autotest():
    assert entree("a-b", False, "SELECT 1") == ("notifuse_ws_a_b", "SELECT 1")
    b, q = entree("tst1", True, "UPDATE contacts SET first_name = 'set; role' WHERE email = 'x'")
    assert b == PARTAGEE and q.startswith("SET app.workspace_id = 'tst1'; SET ROLE notifuse_app;\n")
    for mauvais in ("RESET ROLE; SELECT 1", "SELECT 1; SET ROLE postgres", "set app.workspace_id = 'b'", "SELECT set_config('app.workspace_id','b',false)",
                    "\\c notifuse_system", "COMMIT"):
        try:
            entree("tst1", True, mauvais)
        except ValueError:
            continue
        raise AssertionError("laissé passer : " + mauvais)
    for ws in ("x'; DROP", "", "A B"):
        try:
            entree(ws, True, "SELECT 1")
        except ValueError:
            continue
        raise AssertionError("espace accepté : " + ws)
    print("AUTOTEST OK")


if __name__ == "__main__":
    if sys.argv[1:] == ["--autotest"]:
        autotest()
        sys.exit(0)
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    r = psql(sys.argv[1], sys.argv[2])
    sys.stdout.write(r.stdout)
    sys.stderr.write(r.stderr)
    sys.exit(2 if r.returncode else 0)

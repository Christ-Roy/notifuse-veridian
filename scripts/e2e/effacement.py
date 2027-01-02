#!/usr/bin/env python3
"""Effacer un espace tout de suite, sur le signal du Hub, en PRÉPRODUCTION (fiche 139, contrat §5.8.7).

Deux espaces : l'un dans la base partagée, l'autre avec sa base. Ce qui est jugé, pour chacun : un signal inconnu n'écrit rien ; « effacé » n'est
dit qu'une fois vrai, et l'épreuve le recompte elle-même, base par base et table par table ; la clé d'API meurt avec l'espace ; le rappel rend 404 ;
les voisins de la base partagée n'ont perdu aucun contact. Aucun mail ne part.
    python3 scripts/e2e/effacement.py
Sortie : 0 effacé et prouvé, 1 une case est fausse, 2 non abouti. Comptes d'essai retirés à la fin."""
import importlib.util
import json
import os
import secrets
import subprocess
import sys
import time
import urllib.error
import urllib.request

ICI = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, ICI)
import base_espace  # noqa: E402
import jeton_admin_hub  # noqa: E402
from hub_session import UA, CompteTest  # noqa: E402

_s = importlib.util.spec_from_file_location("suppression_reversible", os.path.join(ICI, "suppression-reversible.py"))
sr = importlib.util.module_from_spec(_s)
_s.loader.exec_module(sr)
case, api, reussi, NonAbouti = sr.case, sr.api, sr.reussi, sr.NonAbouti


def signal(compte, ws, cause, effacement):
    """(statut, corps) du DELETE signé comme le Hub."""
    return api_signee(compte, "DELETE", f"/api/tenants/{ws}", {"cause": cause, "effacement": effacement, "hub_user_id": compte.hub_user_id})


def api_signee(compte, methode, route, corps):
    """(statut, corps) d'un appel signé comme le Hub ; un refus est un résultat."""
    brut = json.dumps(corps)
    if getattr(compte, "_ids_service", None) and compte._jwt_service:
        entetes = {"Authorization": f"Bearer {compte._jwt_service}"}
    else:
        sys.path.insert(0, os.path.join(ICI, "..", "..", "internal", "http", "agentcli"))
        from notifuse_common import hmac_headers
        entetes = hmac_headers(compte._secret_mail, brut, methode, route)
    req = urllib.request.Request(compte._mail + route, data=brut.encode(), method=methode, headers={"Content-Type": "application/json", "User-Agent": UA, **entetes})
    try:
        with urllib.request.urlopen(req, timeout=150) as r:
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        t = e.read().decode(errors="replace")
        try:
            return e.code, json.loads(t)
        except ValueError:
            return e.code, {"error": t[:120]}
    except (urllib.error.URLError, TimeoutError) as e:
        raise NonAbouti(f"{methode} {route} : {e}")


def lire(base, q):
    p = base_espace._lancer(base, q, 120)
    if p.returncode:
        raise NonAbouti(f"{base} : " + p.stderr.strip()[-200:])
    return [x.split("|") for x in p.stdout.splitlines() if x]


def restes(base, ws):
    """Tables de la base qui portent encore l'espace, lues dans le catalogue : {table: lignes}."""
    cols = lire(base, """SELECT c.table_name, c.column_name FROM information_schema.columns c JOIN information_schema.tables t USING (table_schema, table_name)
        WHERE c.table_schema = 'public' AND t.table_type = 'BASE TABLE' AND c.column_name IN ('workspace_id', 'tenant_id') ORDER BY 1""")
    if len(cols) < 5:
        raise NonAbouti(f"{base} : catalogue illisible, {len(cols)} tables")
    q = " UNION ALL ".join(f"SELECT '{t}', count(*) FROM \"{t}\" WHERE \"{c}\"::text = '{ws}'" for t, c in cols)
    return {t: int(n) for t, n in lire(base, q) if int(n)}


def voisins(ws):
    """Contacts de chaque autre espace encore vivant. D'autres essais suppriment les leurs pendant ce temps : ceux-là ne comptent pas."""
    vivants = {x[0] for x in lire("notifuse_system", "SELECT id FROM workspaces")}
    n = lire(base_espace.PARTAGEE, f"SELECT workspace_id, count(*) FROM contacts WHERE workspace_id <> '{ws}' GROUP BY 1")
    return vivants, {w: int(k) for w, k in n if w in vivants}


def contacts_importes(compte, ws, n):
    """Rattache l'espace à l'organisation d'essai, puis y importe n contacts avec le jeton de la personne."""
    p = subprocess.run(["hub", "--env", "staging", "link", compte.email, "--app", "notifuse", "--ext-id", ws, "--ext-slug", ws, "--name", ws, "--plan", "free"],
                       capture_output=True, text=True, timeout=120)
    if p.returncode:
        raise NonAbouti("rattachement au Hub : " + (p.stdout + p.stderr).strip()[-200:])
    jeton = sr.jeton_de_la_personne(compte)
    reussi(api(jeton, "POST", "/api/contacts.import", {"workspace_id": ws, "contacts": [{"email": f"p{j}@exemple.fr"} for j in range(n)]}), "import")
    return jeton


def jouer(partage):
    compte, temoin = CompteTest.creer("effacement"), None
    try:
        compte.ouvrir_mail()
        ws = compte.espace
        if not partage:
            ws = "effac" + secrets.token_hex(5)
            compte._signe("espace ordinaire", "POST", "/api/tenants/provision",
                          {"tenant_id": ws, "owner_email": compte.email, "owner_hub_user_id": compte.hub_user_id, "plan": "free"})
        print(f"== {ws}, {'base partagée' if partage else 'base à lui'}", flush=True)
        if base_espace.est_partage(ws) != partage:
            raise NonAbouti(f"{ws} n'est pas né où l'épreuve l'attend")
        jeton = contacts_importes(compte, ws, 40)
        if partage:  # un voisin à nous, avec les MÊMES adresses : un effacement par adresse, ou sans filtre d'espace, le viderait
            temoin = CompteTest.creer("voisin")
            temoin.ouvrir_mail()
            contacts_importes(temoin, temoin.espace, 40)
            if not base_espace.est_partage(temoin.espace):
                raise NonAbouti("le voisin témoin n'est pas né dans la base partagée")
        cle = reussi(api(jeton, "POST", "/api/workspaces.createAPIKey", {"workspace_id": ws, "email_prefix": "essai" + secrets.token_hex(3)}), "clé d'API")["token"]
        case(api(cle, "GET", "/api/contacts.list", workspace_id=ws, limit=5)[0] == 200, "témoin : la clé d'API lit l'espace")
        avant_sys = restes("notifuse_system", ws)
        if "veridian_plan" not in avant_sys or len(avant_sys) < 3:
            raise NonAbouti(f"témoin : l'espace devrait se voir dans la base système, {avant_sys}")

        for cause, eff in (("menage", "immediat"), ("espace_supprime", "immediat"), ("compte_efface", "differe")):
            r = signal(compte, ws, cause, eff)
            case(r[0] == 400 and r[1].get("error") == "cause_effacement_inconnu", f"{cause} + {eff} : refusé", f"HTTP {r[0]} {r[1]}")
        case(restes("notifuse_system", ws) == avant_sys, "un signal refusé n'a rien écrit")

        autres = voisins(ws)[1] if partage else {}
        debut = time.time()
        r = signal(compte, ws, "compte_epreuve", "immediat")
        if partage:
            case(r[0] == 202 and r[1].get("deleted") is False, "base partagée : « en cours », pas encore « effacé »", f"HTTP {r[0]} {r[1]}")
            while r[0] == 202 and time.time() - debut < 900:
                time.sleep(20)
                r = signal(compte, ws, "compte_epreuve", "immediat")
            case(r[0] in (200, 404), "le rappel finit par dire que c'est fait", f"HTTP {r[0]} après {time.time() - debut:.0f} s {r[1]}")
            case(restes(base_espace.PARTAGEE, ws) == {}, "aucune ligne dans la base partagée", restes(base_espace.PARTAGEE, ws))
            vivants, apres = voisins(ws)
            suivis = {w: n for w, n in autres.items() if w in vivants}
            perdus = {w: (n, apres.get(w, 0)) for w, n in suivis.items() if apres.get(w, 0) < n}
            case(suivis.get(temoin.espace, 0) >= 40 and not perdus, "les voisins vivants n'ont perdu aucun contact",
                 f"{len(suivis)} voisins, témoin {suivis.get(temoin.espace)} puis {apres.get(temoin.espace)}, pertes {perdus}")
        else:
            case(r[0] == 200 and r[1].get("deleted") is True and r[1].get("efface_le") and "purge_eligible_at" not in r[1],
                 "base à lui : effacé, daté, sans échéance de purge", f"HTTP {r[0]} {r[1]}")
            case(lire("notifuse_system", f"SELECT count(*) FROM pg_database WHERE datname = 'notifuse_ws_{ws}'") == [["0"]], "sa base n'existe plus")
        r = signal(compte, ws, "compte_epreuve", "immediat")
        case(r[0] == 404, "rappelé, il rend 404", f"HTTP {r[0]} {r[1]}")
        reste = restes("notifuse_system", ws)
        case(reste == {}, "aucune ligne dans les tables système", reste)
        r = api(cle, "GET", "/api/contacts.list", workspace_id=ws, limit=5)
        case(r[0] in (401, 403, 404), "la clé d'API est morte", f"HTTP {r[0]}")
    finally:
        for c in (temoin, compte):
            if c:
                c.retirer_mail()
                c.supprimer()


def main():
    base_espace.autotest()
    for nom in ("CLIENT_ID", "CLIENT_SECRET"):
        v = os.environ.get(f"NOTIFUSE_E2E_{nom}") or jeton_admin_hub._lire(f"NOTIFUSE_E2E_STAGING_{nom}", jeton_admin_hub.CREDS)
        if v:
            os.environ[f"NOTIFUSE_E2E_{nom}"] = v
    jouer(True)
    jouer(False)
    print("VERDICT", "FAUX : " + " ; ".join(sr.faux) if sr.faux else "VRAI")
    return 1 if sr.faux else 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (NonAbouti, KeyError, ValueError, OSError) as e:
        print(f"NON ABOUTI : {e}")
        sys.exit(2)

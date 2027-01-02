#!/usr/bin/env python3
"""Supprimer un espace depuis Mail, puis le restaurer, en PRÉPRODUCTION (02/01/2027, fiche 135).

La demande passe par la CLI d'une personne (code de l'appareil, jeton d'app du Hub). Deux espaces : l'un dans la base partagée, l'autre avec sa base. Ce qui est jugé, pour chacun : une clé d'API ne peut pas
supprimer ; après la suppression, l'espace n'envoie plus et n'apparaît plus, mais rien n'est effacé ; restauré, il rend contacts, liste et
modèle, comparés par clé ; et rien ne s'efface avant l'échéance. Aucun mail ne part.
    python3 scripts/e2e/suppression-reversible.py
Sortie : 0 réversible, 1 une case est fausse, 2 non abouti. Comptes et espaces d'essai retirés à la fin."""
import json
import os
import secrets
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

ICI = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, ICI)
import base_espace  # noqa: E402
import jeton_admin_hub  # noqa: E402
from hub_session import HUB_STAGING, MAIL_STAGING, UA, CompteTest, _http, _json  # noqa: E402

faux = []


class NonAbouti(Exception):
    pass


def case(ok, quoi, detail=""):
    print(f"{'OK ' if ok else 'KO '} {quoi}{' : ' + str(detail)[:260] if detail != '' else ''}", flush=True)
    if not ok:
        faux.append(quoi)


def jeton_de_la_personne(compte):
    """Le jeton d'app de la personne : code de l'appareil, accord au Hub, échange RFC 8693 vers Mail."""
    nu = urllib.request.build_opener()
    d = _json("device", _http(nu, "device", "POST", HUB_STAGING + "/api/oauth/device_authorization",
                              form={"client_id": "veridian-cli", "scope": "apps:lecture:notifuse apps:ecriture:notifuse"})[1])
    _http(compte.opener, "accord de la personne", "POST", HUB_STAGING + "/api/oauth/device/decision",
          form={"user_code": d["user_code"], "decision": "autoriser"}, entetes={"Origin": HUB_STAGING})
    time.sleep(int(d.get("interval") or 5) + 1)
    acces = _json("jeton", _http(nu, "jeton de la personne", "POST", HUB_STAGING + "/api/oauth/token", form={
        "grant_type": "urn:ietf:params:oauth:grant-type:device_code", "device_code": d["device_code"], "client_id": "veridian-cli"})[1])["access_token"]
    return _json("échange", _http(nu, "échange vers Mail", "POST", HUB_STAGING + "/api/oauth/token", form={
        "grant_type": "urn:ietf:params:oauth:grant-type:token-exchange", "subject_token": acces,
        "subject_token_type": "urn:ietf:params:oauth:token-type:access_token", "audience": "notifuse", "client_id": "veridian-cli"})[1])["access_token"]


def api(jeton, methode, route, corps=None, **params):
    """(statut, corps JSON) ; un refus est un résultat, pas une panne."""
    req = urllib.request.Request(MAIL_STAGING + route + ("?" + urllib.parse.urlencode(params) if params else ""), method=methode,
                                 data=json.dumps(corps).encode() if corps is not None else None,
                                 headers={"Authorization": "Bearer " + jeton, "Content-Type": "application/json", "User-Agent": UA})
    try:
        with urllib.request.urlopen(req, timeout=90) as r:
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        return e.code, {"erreur": e.read().decode(errors="replace")[:200]}
    except (urllib.error.URLError, TimeoutError) as e:
        raise NonAbouti(f"{methode} {route} : {e}")


def reussi(r, quoi):
    if r[0] >= 300:
        raise NonAbouti(f"{quoi} : HTTP {r[0]} {r[1]}")
    return r[1]


def systeme(q):
    p = base_espace._lancer("notifuse_system", "SET default_transaction_read_only = on;\n" + q, 60)
    if p.returncode:
        raise NonAbouti("base système : " + p.stderr.strip()[-200:])
    return [x.split("|") for x in p.stdout.splitlines() if x]


def vue(jeton, ws):
    """Contacts (adresse, prénom), listes et modèles de l'espace, par clé."""
    contacts, curseur = {}, ""
    while True:
        r = reussi(api(jeton, "GET", "/api/contacts.list", workspace_id=ws, limit=100, **({"cursor": curseur} if curseur else {})), "contacts")
        contacts.update({c["email"]: c.get("first_name") for c in r.get("contacts") or []})
        curseur = r.get("next_cursor") or ""
        if not curseur:
            break
    return {"contacts": contacts, "listes": sorted(x["id"] for x in reussi(api(jeton, "GET", "/api/lists.list", workspace_id=ws), "listes").get("lists") or []),
            "modèles": sorted(x["id"] for x in reussi(api(jeton, "GET", "/api/templates.list", workspace_id=ws), "modèles").get("templates") or [])}


def jouer(prefixe, partage):
    compte = CompteTest.creer("suppression")
    try:
        compte.ouvrir_mail()  # toujours tst… : base partagée en préproduction. L'autre cas demande un nom ordinaire, ci-dessous.
        ws = compte.espace
        if not partage:
            ws = prefixe + secrets.token_hex(5)
            compte._signe("espace ordinaire", "POST", "/api/tenants/provision",
                          {"tenant_id": ws, "owner_email": compte.email, "owner_hub_user_id": compte.hub_user_id, "plan": "free"})
        print(f"== {ws}, {'base partagée' if partage else 'base à lui'}", flush=True)
        if base_espace.est_partage(ws) != partage:
            raise NonAbouti(f"{ws} n'est pas né où l'épreuve l'attend")
        # Le Hub n'échange un jeton vers Mail que si l'organisation de la personne y a son espace.
        p = subprocess.run(["hub", "--env", "staging", "link", compte.email, "--app", "notifuse", "--ext-id", ws, "--ext-slug", ws, "--name", ws, "--plan", "free"],
                           capture_output=True, text=True, timeout=120)
        if p.returncode:
            raise NonAbouti("rattachement au Hub : " + (p.stdout + p.stderr).strip()[-200:])
        jeton = jeton_de_la_personne(compte)
        reussi(api(jeton, "POST", "/api/lists.create", {"workspace_id": ws, "id": "essai", "name": "Essai"}), "liste")
        reussi(api(jeton, "POST", "/api/contacts.import", {"workspace_id": ws, "contacts": [{"email": f"p{j}@exemple.fr", "first_name": f"Prénom {j}"} for j in range(60)]}), "import")
        avant = vue(jeton, ws)
        if "p59@exemple.fr" not in avant["contacts"]:
            raise NonAbouti("contacts importés introuvables")

        cle = reussi(api(jeton, "POST", "/api/workspaces.createAPIKey", {"workspace_id": ws, "email_prefix": "essai" + secrets.token_hex(3)}), "clé d'API")["token"]
        r = api(cle, "POST", "/api/workspaces.delete", {"id": ws})
        case(r[0] == 403, "une clé d'API ne supprime pas l'espace", f"HTTP {r[0]}")

        r = api(jeton, "POST", "/api/workspaces.delete", {"id": ws})
        case(r[0] == 200, "le propriétaire demande la suppression", f"HTTP {r[0]} {r[1]}")
        plan = systeme(f"SELECT deleted_at IS NOT NULL, coalesce((purge_eligible_at - now() > interval '29 days')::text, 'sans échéance') FROM veridian_plan WHERE workspace_id = '{ws}'")
        case(plan == [["t", "true"]], "l'espace est marqué, sa purge est à 30 jours", plan or "plus aucune trace")
        r = reussi(api(jeton, "GET", "/api/workspaces.list"), "espaces")
        listes = [w["id"] for w in (r if isinstance(r, list) else r.get("workspaces") or [])]
        case(ws not in listes, "il n'apparaît plus dans la liste de la personne")
        # Chaque copie de Mail garde l'état d'un espace 60 s au plus. L'écriture visée ne crée rien : elle réécrit p0 à l'identique.
        debut, fermes = time.time(), 0
        while time.time() - debut < 80 and fermes < 6:
            r = api(jeton, "POST", "/api/contacts.upsert", {"workspace_id": ws, "contact": {"email": "p0@exemple.fr", "first_name": "Prénom 0"}})
            fermes = fermes + 1 if r[0] in (402, 403, 404, 410, 423) else 0
            time.sleep(1)
        case(fermes >= 6, "plus rien ne s'y écrit, six refus de suite, en moins de 80 s", f"HTTP {r[0]} après {time.time() - debut:.0f} s")
        time.sleep(100)  # plus long qu'un passage du balayage de la base partagée

        try:
            compte._signe("restauration", "POST", f"/api/tenants/{ws}/restore", {"reason": "épreuve de la suppression réversible"})
            rendu = True
        except SystemExit as e:
            rendu = False
            case(False, "l'espace se restaure", str(e)[:150] or "refusé")
        if rendu:
            time.sleep(5)
            apres = vue(jeton, ws)
            case(apres == avant, "restauré, il rend ses contacts, sa liste et son modèle, par clé", f"{len(avant['contacts'])} contacts avant, {len(apres['contacts'])} après")
        if not partage:
            compte._signe("rangement", "POST", "/api/veridian/admin/wipe-test-tenants", {"tenant_ids": [ws], "safety_client_prefixes": ["canary"], "include_orphans": False})
    finally:
        compte.retirer_mail()
        compte.supprimer()


def main():
    base_espace.autotest()
    for nom in ("CLIENT_ID", "CLIENT_SECRET"):
        v = os.environ.get(f"NOTIFUSE_E2E_{nom}") or jeton_admin_hub._lire(f"NOTIFUSE_E2E_STAGING_{nom}", jeton_admin_hub.CREDS)
        if v:
            os.environ[f"NOTIFUSE_E2E_{nom}"] = v
    jouer("tst", True)
    jouer("supp", False)
    print("VERDICT", "FAUX : " + " ; ".join(faux) if faux else "VRAI")
    return 1 if faux else 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (NonAbouti, KeyError, ValueError, OSError) as e:
        print(f"NON ABOUTI : {e}")
        sys.exit(2)

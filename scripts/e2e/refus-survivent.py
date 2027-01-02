#!/usr/bin/env python3
"""Un compte effacé, les refus de ses prospects lui survivent, en PRÉPRODUCTION (fiche 139).

Une société d'essai a trois prospects qui ont dit non (désinscrite, plaignante, opposée) et un qui n'a rien demandé. Son compte est effacé sur le signal
du Hub. Ce qui est jugé : trois refus restent, en empreintes ; la société revient avec une autre personne et un autre espace, et ne peut plus leur
écrire ; une société inconnue n'hérite de rien ; l'effacement d'essai refuse une adresse réelle ; la personne effacée l'est partout. Aucun mail ne part.
    python3 scripts/e2e/refus-survivent.py
Sortie : 0 gardés et rendus, 1 une case est fausse, 2 non abouti. Espaces, personnes et empreintes d'essai retirés à la fin."""
import hashlib
import importlib.util
import os
import secrets
import sys
import time
import uuid

ICI = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, ICI)
import base_espace  # noqa: E402
import jeton_admin_hub  # noqa: E402
from hub_session import CompteTest  # noqa: E402

_s = importlib.util.spec_from_file_location("effacement", os.path.join(ICI, "effacement.py"))
ef = importlib.util.module_from_spec(_s)
_s.loader.exec_module(ef)
case, lire, NonAbouti, faux = ef.case, ef.lire, ef.NonAbouti, ef.sr.faux


def sha(s):
    return hashlib.sha256(s.encode()).hexdigest()


class Personne:
    """Ce que ef.signal attend d'un compte, pour une personne qui n'existe que chez nous : la signature est celle du compte d'essai."""

    def __init__(self, compte, email):
        self.__dict__.update(compte.__dict__)
        self.email, self.hub_user_id, self.espace = email, str(uuid.uuid4()), "refus" + secrets.token_hex(5)

    def naitre(self, compte):
        compte._signe("espace", "POST", "/api/tenants/provision", {"tenant_id": self.espace, "owner_email": self.email, "owner_hub_user_id": self.hub_user_id, "plan": "free"})
        if base_espace.est_partage(self.espace):
            raise NonAbouti(f"{self.espace} devrait avoir sa base")


def espace(ws, q):
    p = base_espace.psql(ws, q)
    if p.returncode:
        raise NonAbouti(f"{ws} : " + p.stderr.strip()[-200:])
    return p.stdout.strip()


def jouer():
    if lire("notifuse_system", "SELECT to_regclass('veridian_refus_societe') IS NOT NULL") != [["t"]]:
        raise NonAbouti("la version servie ne garde pas encore les refus")
    compte = CompteTest.creer("refus")
    societe = f"soc{secrets.token_hex(5)}.example"
    cles = [sha("domaine:" + societe), sha("adresse:paul@" + societe), sha("adresse:anne@" + societe)]
    avant, apres, autre = Personne(compte, "paul@" + societe), Personne(compte, "anne@" + societe), Personne(compte, f"zoe@autre{secrets.token_hex(5)}.example")
    nes = []
    try:
        compte.ouvrir_mail()
        for p in (avant, apres, autre):
            p.__dict__.update({k: v for k, v in compte.__dict__.items() if k not in ("email", "hub_user_id", "espace")})
        avant.naitre(compte)
        nes.append(avant)
        print(f"== {avant.espace}, société d'essai", flush=True)
        espace(avant.espace, """INSERT INTO lists (id, name, is_double_optin, is_public) VALUES ('l', 'l', false, false);
            INSERT INTO contacts (email) VALUES ('desinscrite@p.example'), ('plaignante@p.example'), ('opposee@p.example'), ('contente@p.example');
            INSERT INTO contact_lists (email, list_id, status) VALUES ('desinscrite@p.example', 'l', 'unsubscribed'), ('plaignante@p.example', 'l', 'complained'), ('contente@p.example', 'l', 'active');
            INSERT INTO veridian_contact_opposition (contact_email, opposed_at, source_message_id, motif, phrase_chiffree) VALUES ('opposee@p.example', now(), 'm', 'ne_plus_ecrire', '')""")
        r = ef.signal(avant, avant.espace, "compte_epreuve", "immediat")
        case(r[0] == 409 and r[1].get("error") == "compte_reel", "un effacement d'essai refuse une adresse réelle", f"HTTP {r[0]} {r[1]}")
        r = ef.signal(avant, avant.espace, "compte_efface", "immediat")
        case(r[0] == 200 and r[1].get("deleted") is True, "le compte est effacé", f"HTTP {r[0]} {r[1]}")
        reste = ef.restes("notifuse_system", avant.espace)
        case(reste == {}, "il ne reste rien de l'espace", reste)
        g = {tuple(x) for x in lire("notifuse_system", f"SELECT empreinte, motif FROM veridian_refus_societe WHERE cle = '{cles[0]}'")}
        attendu = {(sha("desinscrite@p.example"), "opposition"), (sha("plaignante@p.example"), "plainte"), (sha("opposee@p.example"), "opposition")}
        case(g == attendu, "trois refus gardés, en empreintes, et pas le prospect satisfait", f"{len(g)} gardés")
        r = ef.api_signee(compte, "POST", "/api/hub/users/sync", {"hub_user_id": avant.hub_user_id, "email": avant.email, "deleted": True, "cause": "compte_efface"})
        n = lire("notifuse_system", f"SELECT count(*) FROM users WHERE email = '{avant.email}' OR hub_user_id::text = '{avant.hub_user_id}'")
        case(r[0] == 200 and n == [["0"]], "la personne est effacée", f"HTTP {r[0]} {r[1]}, fiches {n}")

        for p in (apres, autre):
            p.naitre(compte)
            nes.append(p)
        debut, rendus = time.time(), 0
        while rendus < 3 and time.time() - debut < 480:
            time.sleep(15)
            rendus = int(espace(apres.espace, "SELECT count(*) FROM veridian_refus"))
        case(rendus == 3, "la société revient avec une autre personne : ses trois refus l'attendent", f"{rendus} en {time.time() - debut:.0f} s")
        espace(apres.espace, """INSERT INTO lists (id, name, is_double_optin, is_public) VALUES ('n', 'n', false, false);
            INSERT INTO contacts (email) VALUES ('desinscrite@p.example'), ('plaignante@p.example'), ('contente@p.example');
            INSERT INTO contact_lists (email, list_id, status) SELECT email, 'n', 'active' FROM contacts""")
        s = espace(apres.espace, "SELECT split_part(email, '@', 1), status FROM contact_lists ORDER BY 1").replace("\n", " ")
        case("contente|active" in s and "plaignante|complained" in s, "réimportés : la plaignante reste fermée, le prospect satisfait joignable", s)
        case(espace(autre.espace, "SELECT count(*) FROM veridian_refus") == "0", "une société inconnue n'hérite de rien")
    finally:
        for p in nes:
            compte._signe("rangement", "POST", "/api/veridian/admin/wipe-test-tenants", {"tenant_ids": [p.espace], "safety_client_prefixes": ["canary"], "include_orphans": False})
            ef.api_signee(compte, "POST", "/api/hub/users/sync", {"hub_user_id": p.hub_user_id, "email": p.email, "deleted": True, "cause": "compte_efface"})
        lire("notifuse_system", "DELETE FROM veridian_refus_societe WHERE cle IN ('" + "','".join(cles) + "') RETURNING 1")
        compte.retirer_mail()
        compte.supprimer()


def main():
    base_espace.autotest()
    for nom in ("CLIENT_ID", "CLIENT_SECRET"):
        v = os.environ.get(f"NOTIFUSE_E2E_{nom}") or jeton_admin_hub._lire(f"NOTIFUSE_E2E_STAGING_{nom}", jeton_admin_hub.CREDS)
        if v:
            os.environ[f"NOTIFUSE_E2E_{nom}"] = v
    jouer()
    print("VERDICT", "FAUX : " + " ; ".join(faux) if faux else "VRAI")
    return 1 if faux else 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (NonAbouti, KeyError, ValueError, OSError) as e:
        print(f"NON ABOUTI : {e}")
        sys.exit(2)

#!/usr/bin/env python3
"""Un compte effacé, les refus de ses prospects lui survivent, en PRÉPRODUCTION (fiche 139).

Une société d'essai a trois prospects qui ont dit non (désinscrite, plaignante, opposée) et un qui n'a rien demandé. Son compte est effacé sur le signal
du Hub. Ce qui est jugé : trois refus restent, en empreintes ; la société revient avec une autre personne et un autre espace, réimporte les quatre et
lance une vraie séquence, seul le prospect qui n'a rien demandé reçoit le mail ; une société inconnue n'hérite de rien ; l'effacement d'essai refuse une
adresse réelle ; la personne effacée l'est partout. Les mails vont au puits local de la préproduction, aucun dehors.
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
import autopause as ap  # noqa: E402  (espace, puits et séquence : le même banc)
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
        compte._signe("espace", "POST", "/api/tenants/provision", {"tenant_id": self.espace, "owner_email": self.email, "owner_hub_user_id": self.hub_user_id, "plan": "free",
                                                                         "email_proven": True})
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
            INSERT INTO contacts (email) VALUES ('desinscrite@example.com'), ('plaignante@example.com'), ('opposee@example.com'), ('contente@example.com');
            INSERT INTO contact_lists (email, list_id, status) VALUES ('desinscrite@example.com', 'l', 'unsubscribed'), ('plaignante@example.com', 'l', 'complained'), ('contente@example.com', 'l', 'active');
            INSERT INTO veridian_contact_opposition (contact_email, opposed_at, source_message_id, motif, phrase_chiffree) VALUES ('opposee@example.com', now(), 'm', 'ne_plus_ecrire', '')""")
        fiches = f"SELECT count(*) FROM users WHERE email = '{avant.email}' OR hub_user_id::text = '{avant.hub_user_id}'"
        if lire("notifuse_system", fiches) != [["1"]]:
            raise NonAbouti("témoin : la personne devrait avoir sa fiche")
        r = ef.signal(avant, avant.espace, "compte_epreuve", "immediat")
        case(r[0] == 409 and r[1].get("error") == "compte_reel", "un effacement d'essai refuse une adresse réelle", f"HTTP {r[0]} {r[1]}")
        r = ef.signal(avant, avant.espace, "compte_efface", "immediat")
        case(r[0] == 200 and r[1].get("deleted") is True, "le compte est effacé", f"HTTP {r[0]} {r[1]}")
        reste = ef.restes("notifuse_system", avant.espace)
        case(reste == {}, "il ne reste rien de l'espace", reste)
        g = {tuple(x) for x in lire("notifuse_system", f"SELECT empreinte, motif FROM veridian_refus_societe WHERE cle = '{cles[0]}'")}
        attendu = {(sha("desinscrite@example.com"), "opposition"), (sha("plaignante@example.com"), "plainte"), (sha("opposee@example.com"), "opposition")}
        case(g == attendu, "trois refus gardés, en empreintes, et pas le prospect satisfait", f"{len(g)} gardés")
        r = ef.api_signee(compte, "POST", "/api/hub/users/sync", {"hub_user_id": avant.hub_user_id, "email": avant.email, "deleted": True, "cause": "compte_efface"})
        n = lire("notifuse_system", fiches)
        # Membre d'aucun autre espace, elle part déjà avec le sien : le Hub lit alors 404, « plus rien ici ».
        case(r[0] in (200, 404) and n == [["0"]], "la personne est effacée", f"HTTP {r[0]} {r[1]}, fiches {n}")

        autre.naitre(compte)
        nes.append(autre)
        apres.espace, apres.hub_user_id = "apessai" + secrets.token_hex(4), str(uuid.uuid5(uuid.NAMESPACE_URL, apres.email))
        nes.append(apres)
        ap.WS, ap.STAMP, ap.PROPRIETAIRE = apres.espace, apres.espace[-6:], apres.email
        ap.prepare()  # comme l'administration : l'espace naît sans que le Hub atteste l'adresse
        time.sleep(330)  # plus long qu'un passage du chef
        case(espace(apres.espace, "SELECT count(*) FROM veridian_refus") == "0", "adresse non attestée : la société n'est pas encore reconnue")
        apres.naitre(compte)  # le Hub l'atteste, comme à la première ouverture par la personne
        debut, rendus = time.time(), 0
        while rendus < 3 and time.time() - debut < 480:
            time.sleep(15)
            rendus = int(espace(apres.espace, "SELECT count(*) FROM veridian_refus"))
        case(rendus == 3, "la société revient avec une autre personne : ses trois refus l'attendent", f"{rendus} en {time.time() - debut:.0f} s")
        prospects = ("contente", "desinscrite", "plaignante", "opposee")
        ap.enroll("temoin", [f"{x}@example.com" for x in prospects])
        envoyes = lambda: set(espace(apres.espace, "SELECT split_part(contact_email, '@', 1) FROM message_history WHERE automation_id = 'temoin' AND sent_at IS NOT NULL").split())
        ap.wait(lambda: "contente" in envoyes(), 900, 10)
        time.sleep(150)  # quatre passes du planificateur : le temps qu'un refus mal gardé parte aussi
        file = espace(apres.espace, "SELECT split_part(contact_email, '@', 1), status FROM email_queue").replace("\n", " ")
        case(envoyes() == {"contente"}, "vraie séquence : seul le prospect satisfait reçoit le mail", f"partis : {sorted(envoyes())}, encore en file : {file or 'rien'}")
        case(espace(autre.espace, "SELECT count(*) FROM veridian_refus") == "0", "une société inconnue n'hérite de rien")
    finally:
        compte._jwt_service = None  # l'épreuve dure plus longtemps que le jeton : _signe en redemande un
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
    except (NonAbouti, ap.NonAbouti, KeyError, ValueError, OSError) as e:
        print(f"NON ABOUTI : {e}")
        sys.exit(2)

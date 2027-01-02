#!/usr/bin/env python3
"""Un refus survit à l'effacement du contact, en PRODUCTION, sur un espace d'essai (fiches 136 et 137). Aucun mail, aucune séquence.

Deux adresses neuves de notre domaine d'essai entrent dans une liste neuve, l'une se désinscrit. Toutes deux sont effacées : elles sont dans la corbeille.
Réimportées : la désinscrite le reste, le témoin redevient actif (sans lui, l'absence d'inscription ne prouverait rien). Puis tout est retiré, corbeille
comprise ; seule l'empreinte du refus reste, c'est son rôle. Mêmes gardes, mêmes options et même session que suppression-prod.py.
    python3 scripts/e2e/refus-prod.py --ws e2e… --email …@test.veridian.site --hub-user-id … --en-production
Sortie : 0 tient, 1 une case est fausse, 2 non abouti."""
import importlib.util
import os
import subprocess
import sys
import time

_s = importlib.util.spec_from_file_location("suppression_prod", os.path.join(os.path.dirname(os.path.abspath(__file__)), "suppression-prod.py"))
sp = importlib.util.module_from_spec(_s)
_s.loader.exec_module(sp)
WS, case, api, bon = sp.WS, sp.case, sp.api, sp.bon


def main():
    n = int(time.time()) % 10**7
    liste, refusee, temoin = f"refus{n}", f"refus-{n}@test.veridian.site", f"temoin-{n}@test.veridian.site"
    j = sp.session()
    avant = sp.vue(j)

    def poster(route, **corps):
        return bon(api(j, "POST", route, {"workspace_id": WS, **corps}), route)

    def importer():
        poster("/api/contacts.import", subscribe_to_lists=[liste], contacts=[{"email": e, "first_name": "Essai"} for e in (refusee, temoin)])

    def statut(e):
        r = bon(api(j, "GET", "/api/contactLists.getByIDs", workspace_id=WS, email=e, list_id=liste), "inscription")
        return (r.get("contact_list") or {}).get("status")

    def corbeille(e):
        return bon(api(j, "GET", "/api/veridian/corbeille.list", workspace_id=WS, genre="contact", recherche=e), "corbeille")["entrees"]

    poster("/api/lists.create", id=liste, name="Essai de refus")
    try:
        importer()
        poster("/api/contactLists.updateStatus", email=refusee, list_id=liste, status="unsubscribed")
        case((statut(refusee), statut(temoin)) == ("unsubscribed", "active"), "départ : l'une désinscrite, l'autre active")
        for e in (refusee, temoin):
            poster("/api/contacts.delete", email=e)
        v = sp.vue(j)["contacts"]
        case(refusee not in v and temoin not in v, "effacées, elles ne sont plus dans l'espace")
        case([len(corbeille(e)) for e in (refusee, temoin)] == [1, 1], "elles sont dans la corbeille, récupérables")
        importer()
        s = (statut(refusee), statut(temoin))
        case(s == ("unsubscribed", "active"), "réimportées, la désinscrite le reste et le témoin est actif", s)
    finally:
        for e in (refusee, temoin):
            api(j, "POST", "/api/contacts.delete", {"workspace_id": WS, "email": e})
            for x in corbeille(e):
                api(j, "POST", "/api/veridian/corbeille.vider", {"workspace_id": WS, "id": x["id"], "confirme": True})
        api(j, "POST", "/api/lists.delete", {"workspace_id": WS, "id": liste})
    case(sp.vue(j) == avant and not corbeille(refusee) and not corbeille(temoin), "ménage : contacts, listes et corbeille comme avant")
    print("VERDICT", "FAUX : " + " ; ".join(sp.faux) if sp.faux else "VRAI")
    return 1 if sp.faux else 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (sp.NonAbouti, KeyError, ValueError, OSError, subprocess.TimeoutExpired) as e:
        print(f"NON ABOUTI : {type(e).__name__} {e}")
        sys.exit(2)

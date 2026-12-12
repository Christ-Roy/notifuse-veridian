#!/usr/bin/env python3
"""Un membre ne s'ajoute qu'au Hub (fiche 86) : parcours réel sur STAGING. Sort 0 (prouvé), 1 (défaut), 2 (non abouti).

Routes natives refusées (403 members_managed_by_hub), invitation par Notifuse -> Hub, acceptation au Hub, membre rattaché et relié.
Prépare l'espace mgatea et deux comptes de test du Hub (propriétaire, invité), connectés par une vraie connexion (hub_session.py, aucun emprunt) ;
retire l'espace et les comptes à la fin (--keep pour garder l'espace)."""
import json, os, re, sys, urllib.error, urllib.request

sys.path.insert(0, os.path.expanduser("~/.claude/skills/notifuse-cli/bin"))
import notifuse_common as nc  # noqa: E402
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from hub_session import CompteTest  # noqa: E402

HUB, ENV, WS = "https://hub.staging.veridian.site", "staging", "mgatea"
bad = []


def check(name, ok, seen=""):
    print("ok " if ok else "KO ", name, seen)
    if not ok:
        bad.append(name)


owner = CompteTest.creer("proprio", hub=HUB)
guest = CompteTest.creer("invite", hub=HUB)
GUEST = guest.email
st, p = nc.call_hmac(ENV, "POST", "/api/tenants/provision", {"tenant_id": WS, "owner_email": owner.email, "owner_hub_user_id": owner.hub_user_id})
if st != 200:
    print("NON ABOUTI : espace", st); sys.exit(2)
jwt, _ = owner.session_mail(f"/console/workspace/{WS}", mail=nc.BASES[ENV])
for route, call in (("inviteMember", lambda: nc.call_jwt(ENV, "POST", "/api/workspaces.inviteMember", jwt, body={"workspace_id": WS, "email": GUEST})),
                    ("acceptInvitation", lambda: nc.call_anon(ENV, "POST", "/api/workspaces.acceptInvitation", body={"token": "faux"}))):
    st, p = call()
    check(f"natif {route} refusé", st == 403 and p.get("code") == "members_managed_by_hub", st)
st, p = nc.call_jwt(ENV, "GET", "/api/workspaces.listAPIKeys", jwt, params={"workspace_id": WS})
check("listAPIKeys reste servie", st == 200, st)
st, inv = nc.call_jwt(ENV, "POST", "/api/veridian/workspaces.inviteMember", jwt, body={"workspace_id": WS, "email": GUEST, "role": "member"})
check("invitation par le Hub", st == 200 and inv.get("hub_invitation_id"), f"{st} {inv.get('error', '')}")
if st == 200:
    token = re.search(r"/invite/([0-9a-f]+)", inv["magic_link_url"]).group(1)
    op = guest.opener  # la session Hub de l'invité, ouverte par sa vraie connexion
    try:
        r = op.open(urllib.request.Request(f"{HUB}/api/invitations/{token}/accept", data=b"{}", method="POST",
                                           headers={"content-type": "application/json", "origin": HUB}), timeout=60)
        st, body = r.status, json.loads(r.read())
    except urllib.error.HTTPError as e:
        st, body = e.code, json.loads(e.read() or b"{}")
    check("acceptation au Hub", st == 200 and body.get("downstream_call") == "completed", f"{st} {body.get('downstream_call')}")
    st, p = nc.call_hmac(ENV, "GET", f"/api/veridian/membres?workspace_id={WS}")
    m = [x for x in p.get("members", []) if x["email"] == GUEST]
    check("membre rattaché et relié", len(m) == 1 and m[0]["role"] == "member" and bool(m[0]["hub_user_id"]), st)
if "--keep" not in sys.argv:
    nc.call_hmac(ENV, "POST", "/api/veridian/admin/wipe-test-tenants", {"tenant_ids": [WS]})
for c in (owner, guest):
    c.supprimer()
sys.exit(1 if bad else 0)

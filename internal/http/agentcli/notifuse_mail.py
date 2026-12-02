"""mail:* — la boîte unifiée de Notifuse (L1, 29/10/2026), par API : lire chaque mail envoyé et reçu en entier, dans son
fil, et envoyer ou répondre comme avec un client mail (sans IMAP ni SMTP). Routes : /api/veridian/mail.*.

Module séparé de notifuse_common (qu'il importe, jamais l'inverse au chargement) ; enregistré par register(sub).
Fonctions de rendu pures, testées (tests/test_mail.py).
"""
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

import notifuse_common as nc

KINDS = ("sent", "reply_human", "reply_auto", "bounce_hard", "bounce_soft", "dsn", "other")
KIND_FR = {
    "sent": "envoyé", "reply_human": "réponse", "reply_auto": "réponse automatique", "bounce_hard": "rebond définitif",
    "bounce_soft": "rebond temporaire", "dsn": "rapport de livraison", "other": "autre",
}
DIR_FR = {"in": "reçu", "out": "envoyé"}


def _kind(k):
    return KIND_FR.get(k, k or "-")


def _addr(name, addr):
    return f"{name} <{addr}>" if name and addr else (addr or name or "-")


def _size(n):
    try:
        n = int(n)
    except (TypeError, ValueError):
        return "-"
    for unit in ("o", "Ko", "Mo", "Go"):
        if n < 1024 or unit == "Go":
            return f"{n} {unit}" if unit == "o" else f"{n:.1f} {unit}"
        n /= 1024.0


# --------------------------------------------------------------------------- rendu (fonctions pures)

def format_boxes(data):
    rows = []
    for b in data.get("mailboxes") or []:
        sync = b.get("sync") or {}
        etat = "-"
        if sync:
            etat = ("ERREUR : " + sync["last_error"][:60]) if sync.get("last_error") else f"lu jusqu'à l'UID {sync.get('last_uid')}"
            if sync.get("last_ok_at"):
                etat += f" ({nc._ts(sync['last_ok_at'])})"
        rows.append((b.get("profile_name") or b.get("id"), b.get("address") or "-", b.get("count_in", 0), b.get("count_out", 0),
                     b.get("count_unhandled", 0), nc._ts(b.get("last_message_at")), etat, b.get("id")))
    if not rows:
        return ["(aucune boîte)"]
    return nc._table(rows, ("profil", "adresse", "reçus", "envoyés", "à traiter", "dernier", "lecture IMAP", "id"))


def format_list(data):
    rows = []
    for m in data.get("messages") or []:
        rows.append((nc._ts(m.get("occurred_at")), "←" if m.get("direction") == "in" else "→", _kind(m.get("kind")),
                     (m.get("contact_email") or "-")[:34], (m.get("subject") or "(sans objet)")[:48],
                     "✓" if m.get("handled_at") else "", "pj%d" % m["attachment_count"] if m.get("attachment_count") else "",
                     _interest(m), m.get("id")))
    L = nc._table(rows, ("date (UTC)", "", "nature", "contact", "objet", "traité", "pj", "intérêt", "id")) if rows else ["(aucun message)"]
    L += _origines(data.get("messages") or [])
    if data.get("next_cursor"):
        L.append(f"… suite : --cursor {data['next_cursor']}")
    return L


def _origines(items):
    """Ligne « ↳ notre envoi » sous chaque réponse de prospect qui a un message d'origine (fiche 105)."""
    out = []
    for m in items:
        o = m.get("origine")
        if o and o.get("mode") == "identite":
            out.append(f"  ↳ réponse à une campagne envoyée depuis {o.get('from') or '-'} (envoi hors de cet espace)")
        elif o:
            lien = f" · lien {o.get('lien')}" if o.get("lien") else " · envoi hors de cet espace"
            out.append(f"  ↳ notre envoi ({o.get('mode', '')}) : {o.get('from') or '-'} · « {o.get('subject') or '(sans objet)'} » · "
                       f"{nc._ts(o.get('occurred_at'))} · id {o.get('id')}{lien}")
    return out


def format_message(m, with_headers=True, with_body=True):
    """Fiche complète d'un message : en-têtes lisibles, DSN expliqué, lien, pièces, corps."""
    L = [f"{_kind(m.get('kind')).upper()} · {DIR_FR.get(m.get('direction'), '-')} · {nc._ts(m.get('occurred_at'))} UTC · id {m.get('id')}",
         f"Objet   : {m.get('subject') or '(sans objet)'}",
         f"De      : {_addr(m.get('from_name'), m.get('from'))}",
         f"À       : {', '.join(m.get('to') or []) or '-'}"]
    if m.get("cc"):
        L.append(f"Cc      : {', '.join(m['cc'])}")
    L.append(f"Contact : {m.get('contact_email') or '-'} · fil {m.get('thread_id')}")
    if m.get("origine"):
        L += _origines([m])
    if m.get("profile_id"):
        L.append(f"Profil  : {m['profile_id']}")
    mb = m.get("mailbox_ref")
    if mb:
        L.append(f"Boîte   : {mb.get('integration_id')} · {mb.get('folder')} · UID {mb.get('uid')} (validité {mb.get('uid_validity')})")
    if m.get("message_id"):
        L.append(f"Message-ID : {m['message_id']}" + (f" · en réponse à {m['in_reply_to']}" if m.get("in_reply_to") else ""))
    lk = m.get("link")
    if lk:
        bits = [f"envoi {lk['sent_message_id']}"] if lk.get("sent_message_id") else []
        for k, label in (("automation_id", "automation"), ("node_id", "nœud"), ("broadcast_id", "campagne")):
            if lk.get(k):
                bits.append(f"{label} {lk[k]}")
        bits.append(f"rattaché par {lk.get('match_type') or '-'}")
        L.append("Lien    : " + " · ".join(bits))
    if m.get("body_source") and m.get("direction") == "out":
        src = {"captured": "rendu exact tel que parti", "rerendered": "reconstitué depuis le modèle d'époque",
               "unavailable": "corps non conservé"}.get(m["body_source"], m["body_source"])
        L.append(f"Corps   : {src}")
    if m.get("truncated"):
        L.append("! message lu tronqué (trop volumineux)")
    d = m.get("dsn")
    if d:
        L += ["", "RAPPORT DE NON-REMISE",
              f"  {d.get('reason_fr')}",
              f"  code {d.get('code') or '-'} ({d.get('severity') or '-'}) · action {d.get('action') or '-'} · fournisseur {d.get('provider') or '-'} · adresse {d.get('recipient') or '-'}"]
        if d.get("advice_fr"):
            L.append(f"  À faire : {d['advice_fr']}")
        if d.get("diagnostic"):
            L.append(f"  Diagnostic du serveur : {d['diagnostic']}")
    atts = m.get("attachments") or []
    if atts:
        L += ["", "PIÈCES JOINTES"]
        for a in atts:
            L.append(f"  [{a.get('index')}] {a.get('name')} · {a.get('content_type')} · {_size(a.get('size'))}"
                     + (" · incorporée" if a.get("inline") else "") + ("" if a.get("available") else " · contenu indisponible"))
    if m.get("handled_at"):
        L.append(f"Traité le {nc._ts(m['handled_at'])} par {m.get('handled_by') or '-'}")
    if m.get("labels"):
        L.append("Libellés : " + ", ".join(m["labels"]))
    if with_headers and m.get("headers"):
        L += ["", "EN-TÊTES"]
        for k in sorted(m["headers"]):
            for v in m["headers"][k]:
                L.append(f"  {k}: {v}")
    if with_body:
        L += ["", "─" * 60, (m.get("body_text") or "(corps vide)").rstrip(), "─" * 60]
    return L


def format_thread(t, with_body=True):
    """Fil en chronologie : jalon, date, sens, objet, puis le corps indenté."""
    L = [f"FIL {t.get('thread_id')} · {t.get('subject') or '(sans objet)'} · {t.get('contact_email') or '-'} · "
         f"{t.get('message_count')} message(s) du {nc._ts(t.get('first_at'))} au {nc._ts(t.get('last_at'))}"]
    labels = {ms.get("id"): ms.get("label") for ms in t.get("milestones") or []}
    for m in t.get("messages") or []:
        arrow = "←" if m.get("direction") == "in" else "→"
        L += ["", f"{arrow} {labels.get(m.get('id')) or _kind(m.get('kind'))} · {nc._ts(m.get('occurred_at'))} · {_kind(m.get('kind'))} · id {m.get('id')}",
              f"  Objet : {m.get('subject') or '(sans objet)'}"]
        d = m.get("dsn")
        if d:
            L.append(f"  {d.get('reason_fr')}")
        if with_body and (m.get("body_text") or "").strip():
            body = m["body_text"].strip().splitlines()
            L += ["    " + ln for ln in body[:40]]
            if len(body) > 40:
                L.append(f"    … ({len(body) - 40} ligne(s) de plus : mail:get --id {m.get('id')})")
        if m.get("attachments"):
            L.append("  pièces : " + ", ".join(a.get("name", "?") for a in m["attachments"] if not a.get("inline")))
    return L


def format_threads(data):
    rows = [(nc._ts(t.get("last_at")), t.get("message_count"), _kind(t.get("last_kind")), (t.get("subject") or "")[:50], t.get("thread_id"))
            for t in data.get("threads") or []]
    return nc._table(rows, ("dernier", "messages", "dernier mail", "objet", "fil")) if rows else ["(aucun fil)"]


# --------------------------------------------------------------------------- commandes

def _get(a, route, params):
    jwt = nc.apikey_for(a.env, a.workspace)
    params = dict(params)
    params["workspace_id"] = a.workspace
    return nc.call_jwt(a.env, "GET", route, jwt, params=params)


def _post(a, route, body):
    jwt = nc.apikey_for(a.env, a.workspace)
    body = dict(body)
    body["workspace_id"] = a.workspace
    return nc.call_jwt(a.env, "POST", route, jwt, body=body)


def _fail(st, data):
    if st in (200, 201, 202):
        return False
    msg = data.get("error") if isinstance(data, dict) else None
    print(f"✗ HTTP {st} : {msg or data}", file=sys.stderr)
    sys.exit(2)


def _show(a, data, fmt):
    print(json.dumps(data, indent=2, ensure_ascii=False) if getattr(a, "json", False) else "\n".join(fmt(data)))


def cmd_boxes(a):
    st, data = _get(a, "/api/veridian/mail.mailboxes.list", {})
    _fail(st, data)
    _show(a, data, format_boxes)


def format_access(data):
    """Accès de boîte (fiche 84) : jamais de mot de passe ici, il n'est rendu qu'à la création."""
    rows = []
    for x in data.get("accesses") or []:
        etat = "révoqué" if x.get("revoked_at") else "désactivé" if x.get("disabled_at") else "fermé" if x.get("closed") else ("lecture et envoi" if x.get("can_send") else "lecture seule")
        rows.append([x.get("address") or "-", x.get("label") or "-", etat, (x.get("holder_email") or "une personne") if x.get("holder_user_id") else "l'espace", str(x.get("daily_cap") or "-"),
                     (x.get("last_used_at") or "jamais")[:16].replace("T", " "), x.get("profile_id") or "-", x.get("id") or "-"])
    out = list(nc._table(rows, ("adresse", "libellé", "droits", "appartient à", "envois/j", "dernier usage", "profil", "id"))) if rows else ["aucun accès de boîte"]
    essais = data.get("attempts") or []
    out.append("derniers essais reçus (depuis %s) :" % (data.get("attempts_since") or "?")[:16].replace("T", " ") if essais else
               "aucun essai reçu depuis %s" % (data.get("attempts_since") or "?")[:16].replace("T", " "))
    out += [f"  {e.get('at', '')[:16].replace('T', ' ')} {e.get('via')} {e.get('address')} : " + ("ouvert" if e.get("ok") else f"refusé ({e.get('reason')})") for e in essais[:10]]
    return out + format_connection(data.get("connection") or {})


def format_connection(c):
    out = []
    for nom, cle in (("IMAP (lire)", "imap"), ("SMTP (envoyer)", "smtp")):
        e = c.get(cle)
        out.append(f"{nom} : {e.get('host')}:{e.get('port')}, sécurité {e.get('security')}" if e else f"{nom} : non servi sur cette instance")
    return out


def cmd_access(a):
    st, data = _get(a, "/api/veridian/mail.access.list", {})
    _fail(st, data)
    _show(a, data, format_access)


def cmd_access_create(a):
    body = {"profile_id": a.profile, "label": a.label or ""}
    if a.address:
        body["address"] = a.address
    if a.read_only:
        body["can_send"] = False
    if getattr(a, "shared", False):
        body["shared"] = True
    if a.daily_cap:
        body["daily_cap"] = a.daily_cap
    st, data = _post(a, "/api/veridian/mail.access.create", body)
    _fail(st, data)
    if a.secret_file:
        # Le mot de passe part dans un fichier 0600, jamais à l'écran (historique de terminal, transcription d'agent).
        fd = os.open(a.secret_file, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, "w") as f:
            f.write(f"{data.get('username')}\n{data.get('password')}\n")
        data["password"] = f"(écrit dans {a.secret_file})"
    _show(a, data, lambda d: [f"accès {d['access']['id']} créé pour {d.get('username')}",
                             f"mot de passe, montré une seule fois : {d.get('password')}"] + format_connection(d.get("connection") or {}))


def format_guide(access, connection):
    """Procédure de connexion d'un client à SA boîte, prête à envoyer. Jamais de mot de passe ici."""
    imap, smtp = connection.get("imap"), connection.get("smtp")
    if not imap:
        raise ValueError("l'IMAP n'est pas servi sur cette instance")
    L = [f"Votre boîte : {access['address']}", "",
         "Dans votre application de mail (Spark, Thunderbird, Outlook, Apple Mail), ajoutez un compte et choisissez la",
         "configuration manuelle (souvent « Autre » ou « IMAP »), puis recopiez :", "",
         "Recevoir (IMAP)", f"  Serveur       : {imap['host']}", f"  Port          : {imap['port']}", "  Sécurité      : SSL/TLS",
         f"  Identifiant   : {access['address']}", "  Mot de passe  : celui que je vous envoie à part", ""]
    if access.get("can_send") and smtp:
        L += ["Envoyer (SMTP)", f"  Serveur       : {smtp['host']}", f"  Port          : {smtp['port']}", "  Sécurité      : SSL/TLS",
              f"  Identifiant   : {access['address']}", "  Mot de passe  : le même", "",
              f"Vous écrivez toujours depuis {access['address']}, {access.get('daily_cap') or 200} envois par jour au plus.", ""]
    else:
        L += ["Cet accès permet de lire, pas d'envoyer.", ""]
    L += ["Vos dossiers", "  Boîte de réception : les réponses", "  Rejets             : les adresses mortes et les refus des serveurs",
          "  Sent               : tout ce qui est parti", "  Trash              : ce que vous retirez (rien n'est effacé pour de bon)", "",
          "Si l'application propose un port différent (993, 465 ou 587), remplacez-le par celui ci-dessus.",
          "Un problème ou un téléphone perdu : dites-le, l'accès se coupe en 30 secondes et un autre se crée."]
    return L


def cmd_access_guide(a):
    st, data = _get(a, "/api/veridian/mail.access.list", {})
    _fail(st, data)
    acc = next((x for x in data.get("accesses") or [] if x.get("id") == a.id and not x.get("revoked_at")), None)
    if not acc:
        nc.die(f"accès {a.id} introuvable ou révoqué (mail:access {a.workspace}).")
    try:
        print("\n".join(format_guide(acc, data.get("connection") or {})))
    except ValueError as e:
        nc.die(str(e))


def cmd_access_reset(a):
    """Nouveau mot de passe d'un accès : l'ancien cesse aussitôt. Geste humain (fiche 92) : le serveur refuse une clé d'API et l'IA.
    Le mot de passe ne s'affiche jamais : il part dans un fichier 0600 neuf (--secret-file)."""
    if not a.secret_file:
        nc.die("le mot de passe ne s'affiche pas : donner --secret-file F (fichier neuf, 0600). Une personne peut aussi le faire à l'écran : Réglages > Accès aux boîtes mail.")
    st, data = _post(a, "/api/veridian/mail.access.resetSecret", {"id": a.id})
    if st == 403 and isinstance(data, dict) and data.get("code") == "human_required":
        nc.die("refusé : le mot de passe se régénère par une personne, à l'écran Réglages > Accès aux boîtes mail (un agent ou une clé d'API ne le fait pas).")
    _fail(st, data)
    fd = os.open(a.secret_file, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as f:
        f.write(f"{data.get('username')}\n{data.get('password')}\n")
    data["password"] = f"(écrit dans {a.secret_file})"
    _show(a, data, lambda d: [f"accès {d['access']['id']} : nouveau mot de passe pour {d.get('username')}, ancien coupé",
                             f"écrit dans {a.secret_file} (0600)"] + format_connection(d.get("connection") or {}))


def cmd_access_revoke(a):
    st, data = _post(a, "/api/veridian/mail.access.revoke", {"id": a.id})
    _fail(st, data)
    _show(a, data, lambda d: [f"accès {d['access']['id']} révoqué"])


def cmd_access_switch(a):
    st, data = _post(a, "/api/veridian/mail.access.setDisabled", {"id": a.id, "disabled": a.cmd_disabled})
    _fail(st, data)
    _show(a, data, lambda d: [f"accès {d['access']['id']} " + ("désactivé" if d["access"].get("disabled_at") else "réactivé")])


def cmd_access_profile(a):
    """Profil Apple (.mobileconfig), sans mot de passe : le lien court, ou le fichier avec --out."""
    st, data = _post(a, "/api/veridian/mail.access.profileLink", {"id": a.id})
    _fail(st, data)
    if not a.out:
        _show(a, data, lambda d: [d["url"], f"valable jusqu'à {d['expires_at']}"])
        return
    token = data["url"].split("?t=", 1)[-1]
    import urllib.parse
    st, body, _h = _download(a, "/api/veridian/mail.access.profile", {"t": urllib.parse.unquote(token)})
    if st != 200:
        nc.die(f"profil non rendu (HTTP {st})")
    with open(a.out, "xb") as f:
        f.write(body)
    print(f"profil écrit dans {a.out}")


def cmd_access_test(a):
    """Dit ce qui ne va pas dans un réglage. Le mot de passe se lit dans un fichier, jamais en argument."""
    password = ""
    if a.password_file:
        with open(a.password_file) as f:
            lines = f.read().splitlines()
        password = lines[1] if len(lines) > 1 else (lines[0] if lines else "")
    st, data = _post(a, "/api/veridian/mail.access.test", {"address": a.address, "via": a.via, "host": a.host, "port": a.port, "security": a.security,
                                                           "username": a.username or a.address, "password": password})
    _fail(st, data)
    _show(a, data, lambda d: [("ok " if c["ok"] else "KO ") + c["code"] + (f" : mettre {c['expected']}" if c.get("expected") else "") for c in d["checks"]])


def cmd_export(a):
    st, body, _h = _download(a, "/api/veridian/mail.export", {"profile_id": a.profile, "folder": a.folder})
    if st != 200:
        nc.die(f"export refusé (HTTP {st})")
    with open(a.out, "xb") as f:
        f.write(body)
    print(f"{a.folder} écrit dans {a.out} ({len(body)} octets)")


def cmd_list(a):
    kinds = [k for k in (a.kind or "").split(",") if k]
    bad = [k for k in kinds if k not in KINDS]
    if bad:
        nc.die(f"--kind : nature inconnue {', '.join(bad)} (permis : {', '.join(KINDS)}).")
    handled = "true" if a.handled else ("false" if a.unhandled else None)
    params = {"mailbox": a.mailbox, "contact_email": a.contact, "thread_id": a.thread, "kind": ",".join(kinds) or None,
              "direction": a.direction, "handled": handled, "since": a.since, "until": a.until, "q": a.q,
              "body": "true" if a.body else None, "with_text": "true" if getattr(a, "with_text", False) else None, "include_duplicates": "true" if getattr(a, "include_duplicates", False) else None,
              "sort": a.sort, "interest_min": a.interest_min, "label": a.label, "scope": a.scope,
              "limit": a.limit, "cursor": a.cursor}
    st, data = _get(a, "/api/veridian/mail.messages.list", {k: v for k, v in params.items() if v is not None})
    _fail(st, data)
    _show(a, data, format_list)


def cmd_priorities(a):
    params = {"mailbox": a.mailbox, "since": a.since, "until": a.until, "limit": a.limit, "cursor": a.cursor}
    st, data = _get(a, "/api/veridian/mail.priorities", {k: v for k, v in params.items() if v is not None})
    _fail(st, data)
    _show(a, data, format_priorities)


def format_priorities(data):
    rows = []
    for p in data.get("priorities") or []:
        rows.append((nc._ts(p.get("occurred_at")), _interest(p), (p.get("contact_email") or "-")[:34],
                     (p.get("subject") or "(sans objet)")[:48], (p.get("extrait") or "")[:60], p.get("id")))
    L = nc._table(rows, ("date (UTC)", "intérêt", "contact", "objet", "extrait", "id")) if rows else ["(aucune réponse à traiter)"]
    L += _origines(data.get("priorities") or [])
    if data.get("next_cursor"):
        L.append(f"… suite : --cursor {data['next_cursor']}")
    return L


def cmd_get(a):
    st, data = _get(a, "/api/veridian/mail.messages.get", {"id": a.id})
    _fail(st, data)
    if a.json:
        print(json.dumps(data, indent=2, ensure_ascii=False))
    else:
        print("\n".join(format_message(data["message"], with_headers=a.headers)))


def _download(a, route, params):
    """GET binaire (message brut, pièce jointe) : rend (statut, octets ou erreur JSON, en-têtes)."""
    jwt = nc.apikey_for(a.env, a.workspace)
    params = dict(params)
    params["workspace_id"] = a.workspace
    url = nc.BASES[a.env] + route + "?" + urllib.parse.urlencode(params)
    req = urllib.request.Request(url, headers={"Authorization": f"Bearer {jwt}"})
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            return r.status, r.read(), dict(r.headers)
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw), {}
        except Exception:
            return e.code, {"error": raw[:300].decode("utf-8", "replace")}, {}
    except urllib.error.URLError as e:
        nc.die(f"Notifuse injoignable : {e.reason}")


def _save_or_print(data, out_path):
    if out_path and out_path != "-":
        with open(out_path, "wb") as f:
            f.write(data)
        print(f"✓ {len(data)} octets écrits dans {out_path}", file=sys.stderr)
    else:
        sys.stdout.buffer.write(data)


def cmd_raw(a):
    st, body, hdr = _download(a, "/api/veridian/mail.messages.raw", {"id": a.id})
    if st != 200:
        _fail(st, body)
    if hdr.get("X-Veridian-Reconstructed") == "true":
        print("! mail envoyé : message reconstitué depuis le rendu conservé (en-tête X-Veridian-Reconstructed)", file=sys.stderr)
    _save_or_print(body, a.out)


def cmd_attachment(a):
    st, body, hdr = _download(a, "/api/veridian/mail.messages.attachment", {"id": a.id, "index": a.index})
    if st != 200:
        _fail(st, body)
    out_path = a.out
    if not out_path:
        cd = hdr.get("Content-Disposition", "")
        name = "piece-%s" % a.index
        if "filename=" in cd:
            name = cd.split("filename=", 1)[1].strip('"; ')
        out_path = os.path.basename(name) or name
    _save_or_print(body, out_path)


def cmd_thread(a):
    if not (a.thread or a.contact):
        nc.die("mail:thread exige --thread T ou --contact EMAIL.")
    params = {"thread_id": a.thread} if a.thread else {"contact_email": a.contact}
    st, data = _get(a, "/api/veridian/mail.threads.get", params)
    _fail(st, data)
    if a.json:
        print(json.dumps(data, indent=2, ensure_ascii=False))
        return
    threads = [data["thread"]] if data.get("thread") else data.get("threads") or []
    if not threads:
        print("(aucun fil)")
    print("\n\n".join("\n".join(format_thread(t, with_body=not a.no_body)) for t in threads))


def cmd_threads(a):
    st, data = _get(a, "/api/veridian/mail.threads.list", {"contact_email": a.contact})
    _fail(st, data)
    _show(a, data, format_threads)


def cmd_update(a):
    body = {"id": a.id}
    if a.handled:
        body["handled"] = True
    if a.unhandled:
        body["handled"] = False
    if a.clear_labels:
        body["labels"] = []
    if a.label:
        body["labels"] = list(a.label)
    if "handled" not in body and "labels" not in body:
        nc.die("mail:update exige --handled, --unhandled, --label L ou --clear-labels.")
    st, data = _post(a, "/api/veridian/mail.messages.update", body)
    _fail(st, data)
    m = data["message"]
    if a.json:
        print(json.dumps(data, indent=2, ensure_ascii=False))
    else:
        print(f"✓ {m['id']} · {'traité par ' + m.get('handled_by', '?') if m.get('handled_at') else 'à traiter'}"
              + (f" · libellés {', '.join(m['labels'])}" if m.get("labels") else ""))


def _content(a):
    text, html = a.text, None
    if a.text_file:
        with open(a.text_file, encoding="utf-8") as f:
            text = f.read()
    if a.html_file:
        with open(a.html_file, encoding="utf-8") as f:
            html = f.read()
    return text, html


def read_attachments(paths):
    """Pièces jointes d'un envoi (30/11/2026) : nom, contenu en base64, type deviné. Le serveur revérifie (20 au plus,
    3 Mo chacune, 10 Mo en tout, exécutables refusés)."""
    import base64
    import mimetypes
    out = []
    for p in paths:
        if not os.path.isfile(p):
            nc.die(f"pièce jointe introuvable : {p}")
        with open(p, "rb") as f:
            content = f.read()
        att = {"filename": os.path.basename(p), "content": base64.b64encode(content).decode()}
        ctype = mimetypes.guess_type(p)[0]
        if ctype:
            att["content_type"] = ctype
        out.append(att)
    return out


def _send(a, route, body, what):
    text, html = _content(a)
    if text:
        body["text"] = text
    if html:
        body["html"] = html
    if not (text or html):
        nc.die("exige --text, --text-file ou --html-file.")
    if a.cc:
        body["cc"] = list(a.cc)
    if getattr(a, "attach", None):
        body["attachments"] = read_attachments(a.attach)
    if not a.yes:
        view = {k: (v if k not in ("text", "html", "attachments") else
                    (f"({len(v)} caractères)" if k != "attachments" else [x["filename"] for x in v])) for k, v in body.items()}
        print(f"SIMULATION (rien n'est envoyé) : POST {route}\n{json.dumps(view, indent=2, ensure_ascii=False)}\nAjoute --yes pour {what}.")
        return
    st, data = _post(a, route, body)
    if st == 409 and isinstance(data, dict) and data.get("refusal"):
        r = data["refusal"]
        print(f"✗ REFUSÉ ({r.get('gate') or '-'}) : {r.get('reason')}", file=sys.stderr)
        sys.exit(1)
    _fail(st, data)
    if a.json:
        print(json.dumps(data, indent=2, ensure_ascii=False))
    elif data.get("status") == "sent":
        print(f"✓ envoyé : {data.get('message_id')} · fil {data.get('thread_id')}")
    elif data.get("status") == "failed":
        print(f"✗ pas parti : {data.get('error') or 'sans raison donnée'} ({data.get('message_id')})", file=sys.stderr)
    else:
        print(f"… envoi en cours : {data.get('message_id')} · fil {data.get('thread_id')}\n  {data.get('note')}")
    # 27/11 : un mail écrit à la main part tout de suite (comme une messagerie) ; un refus du relais est un échec.
    if data.get("status") == "failed":
        sys.exit(1)


def cmd_send(a):
    body = {"profile_id": a.profile, "to": a.to, "subject": a.subject}
    _send(a, "/api/veridian/mail.messages.send", body, "envoyer ce mail tout de suite")


def cmd_reply(a):
    body = {"in_reply_to_message": a.id}
    if a.profile:
        body["profile_id"] = a.profile
    if a.to:
        body["to"] = a.to
    if a.subject:
        body["subject"] = a.subject
    _send(a, "/api/veridian/mail.messages.reply", body, "envoyer cette réponse tout de suite (même profil, dans le fil)")


def parse_sse(lines):
    """Découpe un flux SSE (itérable de lignes) en événements {event, id, data}. Fonction pure, testée."""
    cur = {}
    for raw in lines:
        line = raw.rstrip("\r\n")
        if line == "":
            if cur.get("event"):
                yield cur
            cur = {}
        elif line.startswith(":"):
            continue
        elif ": " in line:
            k, v = line.split(": ", 1)
            cur[k] = v
    if cur.get("event"):
        yield cur


def cmd_events(a):
    jwt = nc.apikey_for(a.env, a.workspace)
    params = {"workspace_id": a.workspace, "direction": a.direction}
    if a.since_seq is not None:
        params["since_seq"] = a.since_seq
    if a.kind:
        params["kind"] = a.kind
    url = nc.BASES[a.env] + "/api/veridian/mail.events?" + urllib.parse.urlencode(params)
    req = urllib.request.Request(url, headers={"Authorization": f"Bearer {jwt}", "Accept": "text/event-stream"})
    deadline = time.time() + a.timeout
    n = 0
    try:
        with urllib.request.urlopen(req, timeout=max(5, a.timeout)) as r:
            for ev in parse_sse(line.decode("utf-8", "replace") for line in r):
                if ev["event"] == "reconnect":
                    break
                n += 1
                data = json.loads(ev.get("data") or "{}")
                if a.json:
                    print(json.dumps({"seq": ev.get("id"), "event": ev["event"], **data}, ensure_ascii=False), flush=True)
                else:
                    print(f"#{ev.get('id')} {ev['event']} · {_kind(data.get('kind'))} · {data.get('contact_email')} · {data.get('subject')} · id {data.get('id')}", flush=True)
                if n >= a.max or time.time() > deadline:
                    break
    except urllib.error.HTTPError as e:
        try:
            _fail(e.code, json.loads(e.read()))
        except ValueError:
            _fail(e.code, {"error": f"HTTP {e.code}"})
    except (TimeoutError, OSError):
        pass  # délai écoulé : normal pour un flux sans nouveau message
    if n == 0 and not a.json:
        print("(aucun nouveau message pendant l'attente)", file=sys.stderr)


# --------------------------------------------------------------------------- domaines d'envoi (VER-166, fiche 97)

VERDICT_FR = {"pass": "conforme", "inherited": "hérité du domaine parent", "missing": "absent", "mismatch": "différent de l'attendu",
              "multiple": "plusieurs SPF (invalide)", "temperror": "DNS injoignable, réessayer"}
STATUS_FR = {"verified": "vérifié, les mails partent signés", "pending": "en attente du DNS"}


def format_domains(data, records=True):
    """Domaines d'envoi : statut, verdict par enregistrement, enregistrements exacts à publier. Jamais de clé privée (le serveur n'en rend pas)."""
    doms = data.get("domains")
    if doms is None and data.get("domain"):
        doms = [data["domain"]]
    if not doms:
        return ["(aucun domaine d'envoi)"]
    L = []
    for d in doms:
        L.append(f"{d.get('domain')} · {STATUS_FR.get(d.get('status'), d.get('status'))}" + (" · complet" if d.get("complete") else "") + f" · id {d.get('id')}")
        if d.get("lost_at") and d.get("status") != "verified":
            motif = "clé DKIM différente de la nôtre" if d.get("lost_reason") == "mismatch" else "clé DKIM retirée du DNS"
            L.append(f"  SIGNATURE COUPÉE le {nc._ts(d['lost_at'])} UTC : {motif}. Republier le DKIM, puis domains:verify --id {d.get('id')}")
        if d.get("last_checked_at"):
            L.append(f"  dernier contrôle : {nc._ts(d['last_checked_at'])} UTC")
        verdicts = {c.get("kind"): c for c in d.get("checks") or []}
        for r in d.get("records") or []:
            c = verdicts.get(r.get("kind"))
            etat = (VERDICT_FR.get(c.get("verdict"), c.get("verdict")) + (" ✓" if c.get("ok") else "")) if c else "pas encore vérifié"
            L.append(f"  {r.get('kind', '').upper():5} {'obligatoire' if r.get('required') else 'recommandé'} · {etat}")
            if c and not c.get("ok") and c.get("detail"):
                L.append(f"        {c['detail']}")
            if records:
                L.append(f"        {r.get('type')} {r.get('name')}")
                L.append(f"        {r.get('value')}")
        L.append("")
    return L[:-1]


def cmd_domains(a):
    st, data = _get(a, "/api/veridian/sendingDomains.list", {})
    _fail(st, data)
    _show(a, data, format_domains)


def cmd_domains_add(a):
    st, data = _post(a, "/api/veridian/sendingDomains.create", {"domain": a.domain})
    _fail(st, data)
    _show(a, data, lambda d: ["Domaine déclaré. Publiez ces enregistrements chez votre hébergeur DNS, puis : domains:verify --id " + d["domain"]["id"], ""] + format_domains(d))


def cmd_domains_verify(a):
    st, data = _post(a, "/api/veridian/sendingDomains.verify", {"id": a.id})
    _fail(st, data)
    _show(a, data, lambda d: format_domains(d, records=not d["domain"].get("complete")))


def cmd_domains_delete(a):
    if not a.yes:
        nc.die("suppression de la clé DKIM : les mails ne seront plus signés pour ce domaine. Relancer avec --yes.")
    st, data = _post(a, "/api/veridian/sendingDomains.delete", {"id": a.id})
    _fail(st, data)
    _show(a, data, lambda d: [f"domaine {d.get('domain')} retiré, ses mails ne sont plus signés par nous"])


# --------------------------------------------------------------------------- brouillons (fiche 84, Brique 1 et 2)

def cmd_draft_reply(a):
    text, html = _content(a)
    if not (text or html):
        nc.die("mail:draft-reply exige --text, --text-file ou --html-file.")
    body = {"in_reply_to_message": a.id}
    if a.profile:
        body["profile_id"] = a.profile
    if a.subject:
        body["subject"] = a.subject
    if text:
        body["text"] = text
    if html:
        body["html"] = html
    st, data = _post(a, "/api/veridian/mail.drafts.create", body)
    _fail(st, data)
    _show(a, data, lambda d: [f"✓ brouillon {d['draft']['id']} · à {', '.join(d['draft'].get('to') or [])} · « {d['draft'].get('subject')} »",
                              "  rien n'est parti : relire et envoyer depuis la console, dossier Brouillons"])


def cmd_drafts(a):
    params = {"profile_id": a.profile} if a.profile else {}
    st, data = _get(a, "/api/veridian/mail.drafts.list", params)
    _fail(st, data)

    def fmt(d):
        rows = [[x.get("id") or "-", "IA" if x.get("prepared_by_ai") else "humain", (", ".join(x.get("to") or []) or "-")[:34],
                 (x.get("subject") or "(sans objet)")[:48]] for x in d.get("drafts") or []]
        return nc._table(rows, ("id", "origine", "à", "objet")) if rows else ["(aucun brouillon)"]
    _show(a, data, fmt)


def cmd_draft_delete(a):
    if not a.yes:
        nc.die(f"suppression du brouillon {a.id} : la relancer avec --yes (définitif).")
    st, data = _post(a, "/api/veridian/mail.drafts.delete", {"id": a.id})
    _fail(st, data)
    _show(a, data, lambda d: [f"brouillon {d.get('id')} supprimé"])


def cmd_draft_candidates(a):
    params = {"profile_id": a.profile} if a.profile else {}
    if a.limit:
        params["limit"] = a.limit
    st, data = _get(a, "/api/veridian/mail.drafts.candidates", params)
    _fail(st, data)

    def fmt(d):
        L = [f"{d.get('count', 0)} réponse(s) à traiter sans brouillon · cas : {', '.join(d.get('cases') or [])}", d.get("classement", "")]
        for c in d.get("candidates") or []:
            L.append(f"{c.get('id')} · {c.get('contact_email') or '-'} · {(c.get('subject') or '(sans objet)')[:60]}")
        return L
    _show(a, data, fmt)


def cmd_draft_settings(a):
    params = {"profile_id": a.profile} if a.profile else {}
    st, data = _get(a, "/api/veridian/mail.drafts.settings.get", params)
    _fail(st, data)
    changing = any(v is not None and v != [] for v in (a.ton, a.longueur, a.offre, a.signature, a.phrase, a.cas, a.consignes, a.consignes_file, a.clear_phrases, a.tiret_autorise or None))
    if a.reset:
        if not a.profile:
            nc.die("--reset : indiquer la boîte (--profile).")
        st, data = _post(a, "/api/veridian/mail.drafts.settings.set", {"profile_id": a.profile, "reset": True})
        _fail(st, data)
    elif changing:
        s = dict(data.get("settings") or {})
        if a.ton is not None:
            s["ton"] = a.ton
        if a.longueur is not None:
            s["longueur"] = a.longueur
        if a.offre is not None:
            s["offre"] = a.offre
        if a.signature is not None:
            s["signature"] = a.signature
        if a.tiret_autorise:
            s["tiret_cadratin_interdit"] = False
        if a.clear_phrases:
            s["phrases_interdites"] = []
        if a.phrase:
            s["phrases_interdites"] = list(a.phrase)
        if a.cas:
            s["cas"] = list(a.cas)
        if a.consignes_file:
            with open(a.consignes_file, encoding="utf-8") as f:
                s["consignes"] = f.read()
        elif a.consignes is not None:
            s["consignes"] = a.consignes
        body = {"settings": s}
        if a.profile:
            body["profile_id"] = a.profile
        st, data = _post(a, "/api/veridian/mail.drafts.settings.set", body)
        _fail(st, data)
    _show(a, data, lambda d: [f"consignes ({d.get('source')}) :", d.get("instructions", "")])


DOMAIN_COMMANDS = ("domains", "domains:add", "domains:verify", "domains:delete")


# --------------------------------------------------------------------------- enregistrement

COMMANDS = ("mail:boxes", "mail:list", "mail:get", "mail:raw", "mail:attachment", "mail:thread", "mail:threads",
            "mail:update", "mail:send", "mail:reply", "mail:events", "mail:access", "mail:access-create", "mail:access-revoke", "mail:access-guide", "mail:access-disable", "mail:access-enable",
            "mail:access-profile", "mail:access-test", "mail:access-reset", "mail:export",
            "mail:draft-reply", "mail:drafts", "mail:draft-delete", "mail:draft-candidates", "mail:draft-settings", "mail:priorities")

# Intérêt des réponses (fiche 104, taxonomie v3 du classifieur). Lu seulement : le classement est fait par le service.
INTEREST_LABELS = ("achat", "rdv", "devis", "info", "redirection", "plus_tard", "neutre", "pas_interesse", "auto_reponse")


def _interest(m):
    """Pastille d'intérêt d'une ligne : « devis 85 », « auto », ou « - » tant que le message n'est pas classé."""
    lab = m.get("interest_label") or m.get("label")
    if not lab:
        return "-"
    if lab == "auto_reponse" or m.get("interest_auto") or m.get("auto"):
        return "auto"
    score = m.get("interest_score") if m.get("interest_score") is not None else m.get("score")
    return f"{lab} {round(score)}" if score is not None else lab


def register(sub):
    def add(name, help, func, routes):
        sp = sub.add_parser(name, help=help)
        sp.add_argument("workspace", nargs="?", default=None)
        sp.set_defaults(func=func, _routes=routes)
        return sp

    def jsonflag(sp):
        sp.add_argument("--json", action="store_true", help="sortie JSON brute")

    sp = add("mail:boxes", "boîtes (une par profil d'envoi et par adresse) : compteurs et état de la lecture IMAP", cmd_boxes, ["/api/veridian/mail.mailboxes.list"])
    jsonflag(sp)

    sp = add("mail:list", "messages envoyés et reçus (filtres : boîte, contact, fil, nature, traité, dates, recherche)", cmd_list, ["/api/veridian/mail.messages.list"])
    sp.add_argument("--mailbox", help="id de boîte (mail:boxes)")
    sp.add_argument("--contact", help="adresse du contact")
    sp.add_argument("--thread", help="id de fil")
    sp.add_argument("--kind", help="natures séparées par des virgules : " + ",".join(KINDS))
    sp.add_argument("--direction", choices=["in", "out"])
    g = sp.add_mutually_exclusive_group()
    g.add_argument("--handled", action="store_true", help="seulement les messages traités")
    g.add_argument("--unhandled", action="store_true", help="seulement les messages à traiter")
    sp.add_argument("--since", help="AAAA-MM-JJ ou RFC 3339")
    sp.add_argument("--until", help="AAAA-MM-JJ ou RFC 3339")
    sp.add_argument("-q", help="recherche dans l'objet, les adresses (et les corps avec --body)")
    sp.add_argument("--body", action="store_true", help="cherche aussi dans les corps (les 1500 derniers messages du filtre)")
    sp.add_argument("--with-text", action="store_true", dest="with_text", help="texte de chaque message, sans citations, 4000 caractères au plus (avec --json)")
    sp.add_argument("--include-duplicates", action="store_true", dest="include_duplicates",
                    help="rend aussi les copies d'un message déjà présent (copie Sieve, alias), liées à l'original par duplicate_of")
    sp.add_argument("--sort", choices=["interest"], help="interest : les plus intéressées d'abord (score décroissant, puis date)")
    sp.add_argument("--scope", choices=["prospect", "hors_prospection", "all"],
                    help="prospect (défaut : entrants de prospect et tous les envois), hors_prospection (newsletters, notifications, "
                         "le reste, lisible à part), all (tout)")
    sp.add_argument("--interest-min", dest="interest_min", type=float, help="score d'intérêt minimum, 0 à 100")
    sp.add_argument("--label", help="classes d'intérêt séparées par des virgules : " + ",".join(INTEREST_LABELS))
    sp.add_argument("--limit", type=int, help="1 à 200 (défaut 50)")
    sp.add_argument("--cursor", help="suite d'une liste (affichée en bas)")
    jsonflag(sp)

    sp = add("mail:priorities", "réponses humaines non traitées, hors auto-réponses, triées par intérêt (achat, rdv, devis en tête)", cmd_priorities, ["/api/veridian/mail.priorities"])
    sp.add_argument("--mailbox", help="id de boîte (mail:boxes)")
    sp.add_argument("--since", help="AAAA-MM-JJ ou RFC 3339")
    sp.add_argument("--until", help="AAAA-MM-JJ ou RFC 3339")
    sp.add_argument("--limit", type=int, help="1 à 200 (défaut 50)")
    sp.add_argument("--cursor", help="suite d'une liste (affichée en bas)")
    jsonflag(sp)

    sp = add("mail:get", "un message en entier : en-têtes, DSN expliqué, lien, pièces jointes, corps", cmd_get, ["/api/veridian/mail.messages.get"])
    sp.add_argument("--id", required=True)
    sp.add_argument("--headers", action="store_true", help="affiche aussi tous les en-têtes")
    jsonflag(sp)

    sp = add("mail:raw", "message brut RFC 822 (stdout ou --out FICHIER) ; un mail envoyé est reconstitué", cmd_raw, ["/api/veridian/mail.messages.raw"])
    sp.add_argument("--id", required=True)
    sp.add_argument("--out", help="fichier .eml (défaut : stdout)")

    sp = add("mail:attachment", "contenu d'une pièce jointe (fichier --out, défaut : son nom)", cmd_attachment, ["/api/veridian/mail.messages.attachment"])
    sp.add_argument("--id", required=True)
    sp.add_argument("--index", type=int, required=True, help="numéro de la pièce (mail:get)")
    sp.add_argument("--out")

    sp = add("mail:thread", "le fil complet d'un contact ou d'un fil, en chronologie (J0, relances, réponse, rebond)", cmd_thread, ["/api/veridian/mail.threads.get"])
    sp.add_argument("--thread")
    sp.add_argument("--contact")
    sp.add_argument("--no-body", action="store_true", help="sans le texte des mails")
    jsonflag(sp)

    sp = add("mail:threads", "les fils d'un contact (résumés)", cmd_threads, ["/api/veridian/mail.threads.list"])
    sp.add_argument("--contact", required=True)
    jsonflag(sp)

    sp = add("mail:update", "marque traité / à traiter, pose des libellés", cmd_update, ["/api/veridian/mail.messages.update"])
    sp.add_argument("--id", required=True)
    g = sp.add_mutually_exclusive_group()
    g.add_argument("--handled", action="store_true")
    g.add_argument("--unhandled", action="store_true")
    sp.add_argument("--label", action="append", help="remplace les libellés (répétable)")
    sp.add_argument("--clear-labels", action="store_true")
    jsonflag(sp)

    sp = add("mail:send", "envoie un mail par un profil, tout de suite, comme une messagerie (sans --yes : simulation)", cmd_send, ["/api/veridian/mail.messages.send"])
    sp.add_argument("--profile", required=True, help="id du profil d'envoi (mail:boxes)")
    sp.add_argument("--to", required=True)
    sp.add_argument("--subject", required=True)
    sp.add_argument("--cc", action="append")
    sp.add_argument("--text")
    sp.add_argument("--text-file")
    sp.add_argument("--html-file")
    sp.add_argument("--attach", action="append", metavar="FICHIER", help="pièce jointe (répétable ; 20 au plus, 3 Mo chacune, 10 Mo en tout)")
    sp.add_argument("--yes", action="store_true", help="envoie pour de vrai")
    jsonflag(sp)

    sp = add("mail:reply", "répond à un mail reçu, dans son fil (In-Reply-To, References), par le profil qui l'a reçu (sans --yes : simulation)", cmd_reply, ["/api/veridian/mail.messages.reply"])
    sp.add_argument("--id", required=True, help="id du message reçu auquel on répond")
    sp.add_argument("--profile")
    sp.add_argument("--to")
    sp.add_argument("--subject")
    sp.add_argument("--cc", action="append")
    sp.add_argument("--text")
    sp.add_argument("--text-file")
    sp.add_argument("--html-file")
    sp.add_argument("--attach", action="append", metavar="FICHIER", help="pièce jointe (répétable ; 20 au plus, 3 Mo chacune, 10 Mo en tout)")
    sp.add_argument("--yes", action="store_true")
    jsonflag(sp)

    sp = add("mail:events", "flux des nouveaux messages (reprise exacte avec --since-seq) ; sort après --max événements ou --timeout secondes", cmd_events, ["/api/veridian/mail.events"])
    sp.add_argument("--since-seq", type=int, dest="since_seq", help="reprend après ce numéro d'ordre (défaut : seulement le neuf)")
    sp.add_argument("--direction", default="in", choices=["in", "out", "any"])
    sp.add_argument("--kind")
    sp.add_argument("--max", type=int, default=1000)
    sp.add_argument("--timeout", type=int, default=300)
    jsonflag(sp)

    sp = add("mail:access", "accès des boîtes louées (IMAP et SMTP) : liste et réglages de connexion", cmd_access, ["/api/veridian/mail.access.list"])
    jsonflag(sp)

    sp = add("mail:access-create", "crée un accès de boîte ; le mot de passe n'est rendu qu'une fois", cmd_access_create, ["/api/veridian/mail.access.create"])
    sp.add_argument("--profile", required=True, help="id du profil d'envoi (mail:boxes)")
    sp.add_argument("--address", help="adresse du profil (défaut : son expéditeur par défaut)")
    sp.add_argument("--label", help="à quoi sert cet accès (téléphone, CRM...)")
    sp.add_argument("--read-only", action="store_true", dest="read_only", help="lire sans envoyer")
    sp.add_argument("--shared", action="store_true", help="accès d'espace (boîte partagée, outil du client) : reste ouvert quand les gens partent. "
                    "Sans lui, l'accès créé par une personne se ferme avec sa place dans l'espace et se rouvre si elle revient")
    sp.add_argument("--daily-cap", type=int, dest="daily_cap", help="envois par jour (défaut 200, maximum 1000)")
    sp.add_argument("--secret-file", dest="secret_file", help="écrit l'adresse et le mot de passe dans ce fichier neuf (0600) au lieu de l'écran")
    jsonflag(sp)

    sp = add("mail:access-reset", "nouveau mot de passe d'un accès (l'ancien cesse) ; geste humain, écrit dans --secret-file", cmd_access_reset, ["/api/veridian/mail.access.resetSecret"])
    sp.add_argument("--id", required=True, help="id de l'accès (mail:access)")
    sp.add_argument("--secret-file", dest="secret_file", help="écrit l'adresse et le nouveau mot de passe dans ce fichier neuf (0600)")
    jsonflag(sp)

    sp = add("mail:access-revoke", "révoque un accès de boîte (les connexions ouvertes sont coupées aussitôt)", cmd_access_revoke, ["/api/veridian/mail.access.revoke"])
    sp.add_argument("--id", required=True, help="id de l'accès (mail:access)")
    jsonflag(sp)

    for nom, off in (("mail:access-disable", True), ("mail:access-enable", False)):
        sp = add(nom, ("désactive un accès de boîte (se réactive, même mot de passe)" if off else "réactive un accès de boîte désactivé"), cmd_access_switch, ["/api/veridian/mail.access.setDisabled"])
        sp.add_argument("--id", required=True, help="id de l'accès (mail:access)")
        sp.set_defaults(cmd_disabled=off)
        jsonflag(sp)

    sp = add("mail:access-profile", "profil de configuration Apple d'un accès, sans mot de passe (lien de 15 min, ou fichier)", cmd_access_profile,
             ["/api/veridian/mail.access.profileLink", "/api/veridian/mail.access.profile"])
    sp.add_argument("--id", required=True, help="id de l'accès (mail:access)")
    sp.add_argument("--out", help="écrit le .mobileconfig dans ce fichier neuf")
    jsonflag(sp)

    sp = add("mail:access-test", "dit ce qu'il faut changer dans un réglage de client mail", cmd_access_test, ["/api/veridian/mail.access.test"])
    sp.add_argument("--address", required=True)
    sp.add_argument("--via", choices=["imap", "smtp"], required=True)
    sp.add_argument("--host", required=True)
    sp.add_argument("--port", type=int, required=True)
    sp.add_argument("--security", choices=["ssl", "starttls", "none"], required=True)
    sp.add_argument("--username", help="défaut : l'adresse")
    sp.add_argument("--password-file", dest="password_file", help="fichier de mail:access-create --secret-file, ou une ligne")
    jsonflag(sp)

    sp = add("mail:export", "exporte un dossier d'une boîte en .mbox", cmd_export, ["/api/veridian/mail.export"])
    sp.add_argument("--profile", required=True, help="id du profil d'envoi (mail:boxes)")
    sp.add_argument("--folder", choices=["inbox", "sent", "rejects", "trash"], required=True)
    sp.add_argument("--out", required=True, help="fichier neuf")

    sp = add("mail:draft-reply", "prépare un brouillon de réponse dans le fil d'un mail reçu (Brouillons de la boîte) ; n'envoie RIEN", cmd_draft_reply, ["/api/veridian/mail.drafts.create"])
    sp.add_argument("--id", required=True, help="id du message reçu (mail:list)")
    sp.add_argument("--profile", help="boîte (défaut : celle qui a reçu le message)")
    sp.add_argument("--subject")
    sp.add_argument("--text")
    sp.add_argument("--text-file", dest="text_file")
    sp.add_argument("--html-file", dest="html_file")
    jsonflag(sp)

    sp = add("mail:drafts", "brouillons préparés et en attente de relecture (origine IA ou humain)", cmd_drafts, ["/api/veridian/mail.drafts.list"])
    sp.add_argument("--profile", help="boîte (mail:boxes)")
    jsonflag(sp)

    sp = add("mail:draft-delete", "supprime un brouillon (définitif ; n'efface ni le message reçu ni l'envoi)", cmd_draft_delete, ["/api/veridian/mail.drafts.delete"])
    sp.add_argument("--id", required=True, help="id du brouillon (mail:drafts)")
    sp.add_argument("--yes", action="store_true", help="confirme la suppression")
    jsonflag(sp)

    sp = add("mail:draft-candidates", "réponses reçues à traiter sans brouillon, selon les cas cochés de la boîte", cmd_draft_candidates, ["/api/veridian/mail.drafts.candidates"])
    sp.add_argument("--profile", help="boîte (mail:boxes)")
    sp.add_argument("--limit", type=int)
    jsonflag(sp)

    sp = add("mail:draft-settings", "consignes de rédaction des brouillons, par boîte ou pour l'espace (sans option : affichage)", cmd_draft_settings,
             ["/api/veridian/mail.drafts.settings.get", "/api/veridian/mail.drafts.settings.set"])
    sp.add_argument("--profile", help="boîte (mail:boxes) ; sans lui, les réglages de l'espace")
    sp.add_argument("--ton", choices=["vous", "tu"])
    sp.add_argument("--longueur", choices=["court", "moyen", "long"])
    sp.add_argument("--offre", help="offre à mettre en avant (texte court, '' pour l'effacer)")
    sp.add_argument("--signature", help="signature (texte, '' pour l'effacer)")
    sp.add_argument("--tiret-autorise", dest="tiret_autorise", action="store_true", help="autorise le tiret cadratin (défaut : interdit)")
    sp.add_argument("--phrase", action="append", help="phrase interdite (répétable ; remplace la liste)")
    sp.add_argument("--clear-phrases", dest="clear_phrases", action="store_true", help="vide la liste des phrases interdites")
    sp.add_argument("--cas", action="append", help="rendez-vous, devis, info, plus_tard ou toutes (répétable ; remplace)")
    sp.add_argument("--consignes", help="consignes libres (texte)")
    sp.add_argument("--consignes-file", dest="consignes_file", help="consignes libres (fichier)")
    sp.add_argument("--reset", action="store_true", help="la boîte reprend les réglages de l'espace")
    jsonflag(sp)

    sp = add("domains", "domaines d'envoi : statut, verdict DKIM/SPF/DMARC et enregistrements DNS à publier", cmd_domains, ["/api/veridian/sendingDomains.list"])
    jsonflag(sp)
    sp = add("domains:add", "déclare un domaine d'envoi : génère sa clé DKIM et rend les enregistrements à publier", cmd_domains_add, ["/api/veridian/sendingDomains.create"])
    sp.add_argument("--domain", required=True, help="ex. client.fr ; les mails From: …@client.fr partiront signés d=client.fr une fois vérifié")
    jsonflag(sp)
    sp = add("domains:verify", "relit le DNS du domaine (DKIM, SPF, DMARC) ; DKIM conforme = vérifié, signature active", cmd_domains_verify, ["/api/veridian/sendingDomains.verify"])
    sp.add_argument("--id", required=True, help="id du domaine (domains)")
    jsonflag(sp)
    sp = add("domains:delete", "retire un domaine d'envoi et sa clé (plus de signature)", cmd_domains_delete, ["/api/veridian/sendingDomains.delete"])
    sp.add_argument("--id", required=True)
    sp.add_argument("--yes", action="store_true", help="confirme la suppression")
    jsonflag(sp)

    sp = add("mail:access-guide", "procédure de connexion à envoyer au client (sans mot de passe)", cmd_access_guide, ["/api/veridian/mail.access.list"])
    sp.add_argument("--id", required=True, help="id de l'accès (mail:access)")

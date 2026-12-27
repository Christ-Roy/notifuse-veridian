#!/usr/bin/env python3
"""domaines : achat des domaines d'envoi de Notifuse, sous trois règles de Robert (26/12/2026).

1. Jamais deux achats à la même date ni à la même heure : un achat par jour au plus, 4 jours d'écart au moins,
   heure tirée entre 9 h et 19 h (Paris), jamais l'heure d'un des 8 derniers achats, jour de semaine différent du précédent.
2. Les domaines n'ont rien en commun : nom inventé de 6 à 12 lettres, sans chiffre ni tiret, sans mot du courrier,
   sans suite de 4 lettres partagée avec un domaine existant, ni les mêmes 3 premières ou 3 dernières lettres.
3. Jamais plus cher que le prix coûtant : tier « standard » (Cloudflare vend au coût, sans marge), prix d'achat égal
   au renouvellement, plafond PLAFOND_USD.

L'achat passe par le coffre (`ops exec cloudflare`) : deux empreintes de Robert, la lecture du prix puis l'achat, qui
sonne toujours (liste blanche des suites du coffre, 27/12). Aucune clé ici. Loi 1 : l'empreinte d'achat est le go.

Commandes :
  domaines verifier-nom <nom.com>…    règle 2 (code 0 bon, 1 refusé)
  domaines creneau [--a ISO]          règle 1 pour maintenant (ou l'instant donné)
  domaines proposer                    prochain créneau autorisé, tiré au hasard
  domaines acheter <nom.com> [relais] [--manuel]   (--manuel : règle de Robert seule, jamais même date ni même heure)
                                       règles 1 et 2, lecture du prix (règle 3), achat, vérification, journal
  domaines mettre-en-service <nom.com> [relais]   Notifuse, DNS, compte relais, profil en pause, MX (service.py)
  domaines tour                        tâche planifiée : achète sous la cible de parc.tsv, au créneau tiré
  domaines dns-poser <nom.com> <json>  pose idempotente de la zone (sous ops lease)
Codes : 0 vrai, 1 faux ou refusé, 2 non abouti.
"""
from __future__ import annotations

import json
import os
import random
import re
import subprocess
import sys
import tempfile
import urllib.error
import urllib.request
from datetime import datetime, timedelta, timezone
from pathlib import Path
from zoneinfo import ZoneInfo

ICI = Path(__file__).resolve().parent
JOURNAL = ICI / "achats.tsv"
EXISTANTS = ICI / "existants.tsv"
PARIS = ZoneInfo("Europe/Paris")
PLAFOND_USD = float(os.environ.get("DOMAINES_PLAFOND_USD", "11.50"))
HEURES = range(9, 20)  # 9 h à 19 h inclus, heure de Paris
ECART_MIN_JOURS = 4
MEMOIRE_HEURES = 8
# Mots du métier : un nom qui les porte se range de lui-même avec les autres domaines d'envoi.
INTERDITS = (
    "mail", "post", "send", "envoi", "smtp", "news", "promo", "courr", "lettr", "letter", "missi", "relay",
    "relai", "notif", "campagn", "market", "info", "contact", "cloud", "veridian", "nord", "agence", "messag",
    "spam", "bulk", "inbox", "boite", "offre", "deal", "pub", "mx",
)


def etiquette(domaine: str) -> str:
    """Partie significative d'un nom : « smtp.contact.x-y.fr » -> « xy »."""
    morceaux = domaine.lower().strip().split(".")
    return re.sub(r"[^a-z]", "", morceaux[-2] if len(morceaux) >= 2 else morceaux[0])


def lire_tsv(chemin: Path) -> list[list[str]]:
    if not chemin.exists():
        return []
    return [l.rstrip("\n").split("\t") for l in chemin.read_text().splitlines() if l.strip() and not l.startswith("#")]


def achats() -> list[dict]:
    lignes = lire_tsv(JOURNAL)
    if not lignes:
        return []
    entete, corps = lignes[0], lignes[1:]
    return [dict(zip(entete, l)) for l in corps]


def domaines_connus() -> list[str]:
    return [l[0] for l in lire_tsv(EXISTANTS)] + [a["domaine"] for a in achats()]


def partage(a: str, b: str, n: int = 4) -> str | None:
    """Première suite de n lettres commune à a et b, ou None."""
    for i in range(len(a) - n + 1):
        if a[i : i + n] in b:
            return a[i : i + n]
    return None


def verifier_nom(nom: str, connus: list[str]) -> list[str]:
    """Règle 2. Rend la liste des motifs de refus (vide = accepté)."""
    nom = nom.lower().strip()
    motifs = []
    if not nom.endswith(".com") or nom.count(".") != 1:
        return [f"{nom} : un .com sans sous-domaine, rien d'autre"]
    e = nom[:-4]
    if not re.fullmatch(r"[a-z]{6,12}", e):
        motifs.append(f"{nom} : 6 à 12 lettres, sans chiffre ni tiret")
    for mot in INTERDITS:
        if mot in e:
            motifs.append(f"{nom} : contient « {mot} », un mot du courrier")
    for autre in connus:
        if autre.lower() == nom:
            motifs.append(f"{nom} : déjà à nous")
            continue
        o = etiquette(autre)
        commun = partage(e, o)
        if commun:
            motifs.append(f"{nom} : partage « {commun} » avec {autre}")
        if len(o) >= 3 and e[:3] == o[:3]:
            motifs.append(f"{nom} : commence comme {autre}")
        if len(o) >= 3 and e[-3:] == o[-3:]:
            motifs.append(f"{nom} : finit comme {autre}")
    return motifs


def instants(liste: list[dict]) -> list[datetime]:
    return sorted(datetime.fromisoformat(a["achete_le"].replace("Z", "+00:00")).astimezone(PARIS) for a in liste)


def verifier_creneau(t: datetime, liste: list[dict]) -> list[str]:
    """Règle 1. t : instant de l'achat (avec fuseau)."""
    t = t.astimezone(PARIS)
    motifs = []
    passe = instants(liste)
    if t.hour not in HEURES:
        motifs.append(f"{t:%H h} : hors de 9 h à 19 h")
    if any(p.date() == t.date() for p in passe):
        motifs.append(f"{t:%d/%m} : déjà un achat ce jour-là")
    if passe:
        dernier = passe[-1]
        if t - dernier < timedelta(days=ECART_MIN_JOURS):
            motifs.append(f"moins de {ECART_MIN_JOURS} jours depuis le dernier achat ({dernier:%d/%m %H:%M})")
        if t.weekday() == dernier.weekday():
            motifs.append("même jour de la semaine que le dernier achat")
        recentes = {p.hour for p in passe[-MEMOIRE_HEURES:]}
        if t.hour in recentes:
            motifs.append(f"{t:%H} h : heure déjà prise par un des {MEMOIRE_HEURES} derniers achats")
    return motifs


def proposer(liste: list[dict], depuis: datetime, hasard: random.Random | None = None) -> datetime:
    """Tire un créneau autorisé, entre 4 et 10 jours après le dernier achat (ou demain)."""
    h = hasard or random.SystemRandom()
    passe = instants(liste)
    base = max(depuis.astimezone(PARIS), passe[-1] if passe else depuis.astimezone(PARIS))
    for _ in range(500):
        jour = (base + timedelta(days=h.randint(ECART_MIN_JOURS if passe else 1, 10))).date()
        t = datetime(jour.year, jour.month, jour.day, h.choice(list(HEURES)), h.randint(0, 59), tzinfo=PARIS)
        if t > depuis and not verifier_creneau(t, liste):
            return t
    raise RuntimeError("aucun créneau trouvé")


def verifier_prix(resultat: dict, nom: str) -> list[str]:
    """Règle 3, sur la réponse de POST registrar/domain-check."""
    for d in (resultat.get("result") or {}).get("domains", []):
        if d.get("name") != nom:
            continue
        p = d.get("pricing") or {}
        motifs = []
        if not d.get("registrable"):
            motifs.append(f"{nom} : non disponible ({d.get('reason', 'sans motif')})")
        if d.get("tier") != "standard":
            motifs.append(f"{nom} : tier « {d.get('tier')} », pas le prix coûtant")
        if p.get("currency") != "USD":
            motifs.append(f"{nom} : devise {p.get('currency')} inattendue")
        try:
            achat, renouv = float(p["registration_cost"]), float(p["renewal_cost"])
        except (KeyError, TypeError, ValueError):
            return motifs + [f"{nom} : prix illisible"]
        if achat != renouv:
            motifs.append(f"{nom} : achat {achat} ≠ renouvellement {renouv} (promotion ou surcoût)")
        if achat > PLAFOND_USD or renouv > PLAFOND_USD:
            motifs.append(f"{nom} : {max(achat, renouv)} $ au-dessus du plafond de {PLAFOND_USD} $")
        return motifs
    return [f"{nom} : absent de la réponse de domain-check"]


def rdap_libre(nom: str) -> bool | None:
    """Registre .com (Verisign) : True libre, False pris, None non abouti."""
    try:
        urllib.request.urlopen(f"https://rdap.verisign.com/com/v1/domain/{nom}", timeout=15)
        return False
    except urllib.error.HTTPError as e:
        return True if e.code == 404 else None
    except OSError:
        return None


def compte() -> str:
    v = os.environ.get("CF_ACCOUNT_ID", "").strip().strip("'\"")
    if not v:
        f = Path.home() / "credentials/.all-creds.env"
        for l in f.read_text().splitlines() if f.exists() else []:
            if l.startswith("CF_ACCOUNT_ID="):
                v = l.split("=", 1)[1].strip().strip("'\"")
    return v


def coffre(raison: str, etapes: list[dict]) -> list[dict] | None:
    with tempfile.NamedTemporaryFile("w", suffix=".json", delete=False) as f:
        json.dump(etapes, f)
    try:
        r = subprocess.run(["ops", "exec", "cloudflare", "-r", raison, "--chaine", f.name, "--json"],
                           capture_output=True, text=True, env={**os.environ, "OPS_AGENT": "domaines-envoi"})
    finally:
        os.unlink(f.name)
    sys.stderr.write(r.stderr[-600:])
    if r.returncode != 0:
        return None
    return json.loads(r.stdout)


def corps(etape: dict) -> dict:
    c = etape.get("corps")
    return json.loads(c) if isinstance(c, str) else (c or {})


def creneau_manuel(t: datetime, liste: list[dict]) -> list[str]:
    """Achat lancé à la main sur demande de Robert : sa règle à la lettre (jamais même date ni même heure qu'un achat passé),
    sans les écarts que le tour planifié ajoute (4 jours, 9 h à 19 h, jour de semaine)."""
    t = t.astimezone(PARIS)
    passe = instants(liste)
    motifs = [f"{t:%d/%m} : déjà un achat ce jour-là" for p in passe if p.date() == t.date()][:1]
    motifs += [f"{t:%H} h : heure déjà prise par l'achat du {p:%d/%m}" for p in passe if p.hour == t.hour][:1]
    return motifs


def acheter(nom: str, relais: str = "ovh-dev", manuel: bool = False) -> int:
    nom = nom.lower().strip()
    liste = achats()
    maintenant = datetime.now(PARIS)
    calendrier = creneau_manuel(maintenant, liste) if manuel else verifier_creneau(maintenant, liste)
    refus = verifier_nom(nom, domaines_connus()) + calendrier
    if refus:
        print("REFUSÉ\n  " + "\n  ".join(refus))
        return 1
    libre = rdap_libre(nom)
    if libre is not True:
        print("REFUSÉ : déjà enregistré" if libre is False else "NON ABOUTI : registre .com injoignable")
        return 1 if libre is False else 2
    a = compte()
    if not a:
        print("NON ABOUTI : identifiant de compte Cloudflare introuvable")
        return 2
    lu = coffre(f"Domaines d'envoi : LECTURE du prix de {nom} (aucun achat ici).",
                [{"methode": "POST", "chemin": f"/accounts/{a}/registrar/domain-check", "corps": {"domains": [nom]}}])
    if not lu:
        print("NON ABOUTI : lecture du prix refusée ou échouée")
        return 2
    refus = verifier_prix(corps(lu[0]), nom)
    if refus:
        print("REFUSÉ\n  " + "\n  ".join(refus))
        return 1
    prix = corps(lu[0])["result"]["domains"][0]["pricing"]["registration_cost"]
    r = coffre(f"ACHAT d'UN domaine : {nom}, 1 an, {prix} USD (prix coûtant, tier standard, renouvellement {prix}).",
               [{"methode": "POST", "chemin": f"/accounts/{a}/registrar/registrations",
                 "corps": {"domain_name": nom, "years": 1, "auto_renew": True, "privacy_mode": "redaction"}},
                {"methode": "GET", "chemin": f"/accounts/{a}/registrar/registrations/{nom}"}])
    if not r or len(r) < 2:
        print("NON ABOUTI : achat refusé par Robert ou échoué")
        return 2
    etat = corps(r[1]).get("result") or {}
    if etat.get("status") != "active":
        print(f"NON ABOUTI : état {etat.get('status')} (relire GET registrations/{nom})")
        return 2
    with JOURNAL.open("a") as j:
        j.write("\t".join([nom, etat["created_at"], prix, prix, etat.get("expires_at", ""), "prospection-veridian", relais,
                           "acheté par domaines.py"]) + "\n")
    commit = subprocess.run(["git", "-C", str(ICI), "commit", "-q", "-m", f"[risk:low] domaines d'envoi : achat de {nom} ({prix} $)",
                             "--", str(JOURNAL)], capture_output=True, text=True)
    if commit.returncode == 0:
        subprocess.run(["git", "-C", str(ICI), "push", "-q", "origin", "veridian"], capture_output=True)
    print(f"ACHETÉ {nom} {prix} $, expire le {etat.get('expires_at')} ; journal à commiter : {JOURNAL}")
    return 0


MX_NOTIFUSE = "mx.veridian.site"


def ajouter_valeurs(texte: str, domaine: str, espace: str, selecteur: str) -> str:
    """valeurs-prod.yaml : le domaine reçu par le MX (VERIDIAN_MX_DOMAINS) et surveillé par la tâche (DOMAINES_SURVEILLES).
    Pure, idempotente ; lève une erreur si une des deux lignes manque (jamais d'édition à l'aveugle)."""
    def ajoute(cle: str, element: str, t: str) -> str:
        m = re.search(rf"^(\s*{cle}: )(\S*)(.*)$", t, re.M)
        if not m:
            raise ValueError(f"{cle} absent de valeurs-prod.yaml")
        valeurs = [v for v in m.group(2).strip('"').split(",") if v]
        if element in valeurs:
            return t
        return t[: m.start()] + m.group(1) + ",".join(valeurs + [element]) + m.group(3) + t[m.end():]
    texte = ajoute("VERIDIAN_MX_DOMAINS", f"{domaine}={espace}", texte)
    return ajoute("DOMAINES_SURVEILLES", f"{domaine}:{selecteur}", texte)


def enregistrements(domaine: str, notifuse: dict) -> list[dict]:
    """Ce que la zone d'un domaine d'envoi doit porter, à partir de la réponse de `domains:add` / `domains` (Notifuse).
    SPF en -all (le domaine n'envoie que par nos relais), DMARC p=none le temps de la chauffe, rapports sur le domaine lui-même
    (aucune adresse commune entre domaines), MX vers Notifuse (réponses, rebonds, attrape-tout)."""
    dkim = next(r for r in notifuse["records"] if r["kind"] == "dkim")
    return [
        {"type": "TXT", "name": dkim["name"], "content": dkim["value"], "prefixe": "v=DKIM1"},
        {"type": "TXT", "name": domaine, "content": "v=spf1 include:_spf-envoi.veridian.site -all", "prefixe": "v=spf1"},
        {"type": "TXT", "name": f"_dmarc.{domaine}", "content": f"v=DMARC1; p=none; adkim=r; aspf=r; rua=mailto:dmarc@{domaine}",
         "prefixe": "v=DMARC1"},
        {"type": "MX", "name": domaine, "content": MX_NOTIFUSE, "priority": 10, "prefixe": ""},
    ]


def dns_poser(domaine: str, voulus: list[dict]) -> int:
    """Pose ou met à jour les enregistrements (idempotent). Jeton dans CLOUDFLARE_API_TOKEN : `ops lease cloudflare -p "DNS Write" -z <domaine>`."""
    jeton = os.environ.get("CLOUDFLARE_API_TOKEN", "")
    if not jeton:
        print("NON ABOUTI : CLOUDFLARE_API_TOKEN absent (lancer sous ops lease)")
        return 2
    base = os.environ.get("CLOUDFLARE_API_BASE_URL", "https://api.cloudflare.com/client/v4")

    def api(methode: str, chemin: str, corps: dict | None = None) -> dict:
        req = urllib.request.Request(base + chemin, method=methode, data=json.dumps(corps).encode() if corps else None,
                                     headers={"Authorization": f"Bearer {jeton}", "Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=30) as r:
                return json.load(r)
        except urllib.error.HTTPError as e:
            return json.loads(e.read() or b"{}") | {"success": False, "http": e.code}

    zones = api("GET", f"/zones?name={domaine}").get("result") or []
    if not zones:
        print(f"NON ABOUTI : zone {domaine} introuvable")
        return 2
    z = zones[0]["id"]
    code = 0
    for v in voulus:
        presents = api("GET", f"/zones/{z}/dns_records?type={v['type']}&name={v['name']}").get("result") or []
        cible = [p for p in presents if p["content"].strip('"').startswith(v["prefixe"])] if v["prefixe"] else presents
        corps = {k: v[k] for k in ("type", "name", "content", "priority") if k in v} | {"ttl": 3600, "proxied": False}
        if cible and cible[0]["content"].strip('"') == v["content"] and cible[0].get("priority") == v.get("priority"):
            print(f"= {v['type']} {v['name']}")
            continue
        r = api("PUT", f"/zones/{z}/dns_records/{cible[0]['id']}", corps) if cible else api("POST", f"/zones/{z}/dns_records", corps)
        ok = r.get("success")
        print(f"{'~' if cible else '+'} {v['type']} {v['name']} {'ok' if ok else 'ÉCHEC ' + json.dumps(r.get('errors'))}")
        code |= 0 if ok else 1
    return code


def main(argv: list[str]) -> int:
    if not argv or argv[0] in ("-h", "--help"):
        print(__doc__)
        return 0 if argv else 2
    cmd, args = argv[0], argv[1:]
    if cmd == "verifier-nom" and args:
        connus, code = domaines_connus(), 0
        for n in args:
            m = verifier_nom(n, connus)
            print(f"{'OK ' if not m else 'NON'} {n}" + "".join(f"\n    {x}" for x in m))
            code |= bool(m)
        return code
    if cmd == "creneau":
        t = datetime.fromisoformat(args[1]) if args[:1] == ["--a"] and len(args) > 1 else datetime.now(PARIS)
        t = t if t.tzinfo else t.replace(tzinfo=PARIS)
        m = verifier_creneau(t, achats())
        print(f"{'AUTORISÉ' if not m else 'INTERDIT'} {t.astimezone(PARIS):%d/%m/%Y %H:%M}" + "".join(f"\n    {x}" for x in m))
        return 1 if m else 0
    if cmd == "proposer":
        print(f"{proposer(achats(), datetime.now(PARIS)):%A %d/%m/%Y à %H:%M} (Paris)")
        return 0
    if cmd == "dns-poser" and len(args) == 2:
        # args : <domaine> <fichier JSON de domains:add ou de l'entrée du domaine dans `domains --json`>
        notifuse = json.loads(Path(args[1]).read_text())
        notifuse = notifuse["domain"] if isinstance(notifuse.get("domain"), dict) else notifuse
        return dns_poser(args[0], enregistrements(args[0], notifuse))
    if cmd == "acheter" and args:
        manuel = "--manuel" in args
        pos = [x for x in args if x != "--manuel"]
        return acheter(pos[0], pos[1] if len(pos) > 1 else "ovh-dev", manuel)
    if cmd == "mettre-en-service" and len(args) in (1, 2):
        import service
        return service.mettre_en_service(*args)
    if cmd == "tour" and not args:
        import service
        return service.tour()
    print(__doc__)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))

"""Page d'accueil d'un domaine d'envoi (fiche 121) : identité Veridian (obligatoire, LCEN), opposition et droits RGPD,
mentions relevées sur veridian.site. Rien en commun entre deux domaines en dehors de cette identité : palette, police,
accroche, disposition et icône sont tirées du nom. Servie par un Worker à fichiers statiques, workers.dev fermé."""
from __future__ import annotations

import hashlib
import json
from pathlib import Path

SITES = Path(__file__).resolve().parent / "sites"

PALETTES = [  # fond de bandeau, fond de page, accent, texte, liens
    ("#1d2b3a", "#f6f1e7", "#e9c46a", "#26323f", "#2a5d8a"),
    ("#2f3e2c", "#f3f5ef", "#9cbf6b", "#263022", "#3f6b2a"),
    ("#4a2333", "#fbf4f1", "#e7a07e", "#3a2229", "#8a3b52"),
    ("#123c4a", "#eef6f7", "#5fc2c9", "#16323b", "#1f6f80"),
    ("#3b3355", "#f5f3fa", "#c0a8f0", "#2d2840", "#5b4b99"),
    ("#5a3b17", "#fbf6ee", "#f0b35a", "#3d2b14", "#8a5a1f"),
]
POLICES = [
    'Georgia, "Times New Roman", serif',
    '"Helvetica Neue", Arial, sans-serif',
    '"Palatino Linotype", Palatino, serif',
    'Verdana, Geneva, sans-serif',
    '"Trebuchet MS", Tahoma, sans-serif',
]
ACCROCHES = [
    "Des sites et des outils web qui font venir des clients aux entreprises.",
    "Être trouvé sur Google et transformer les visites en demandes de devis.",
    "Le web au service des artisans, commerces et PME.",
    "Sites rapides, référencement local, suivi des contacts : l'essentiel, bien fait.",
]
ICONES = [  # SVG en données, 32 x 32, couleurs remplacées
    "%3Ccircle cx='16' cy='16' r='14' fill='{a}'/%3E%3Ccircle cx='21' cy='12' r='11' fill='{b}'/%3E",
    "%3Crect x='4' y='4' width='24' height='24' rx='6' fill='{a}'/%3E",
    "%3Cpath d='M16 3 L29 27 H3 Z' fill='{a}'/%3E",
    "%3Ccircle cx='11' cy='16' r='8' fill='{a}'/%3E%3Ccircle cx='21' cy='16' r='8' fill='{a}' opacity='.6'/%3E",
]

MENTIONS = """  <h2>Éditeur du site</h2>
  <p>Le site https://{dom} est édité par Robert Brunon, entrepreneur individuel exerçant sous l'enseigne Veridian.<br>
    SIREN : 980 837 660 · SIRET (siège) : 980 837 660 00029 · Code APE : 62.01Z<br>
    TVA intracommunautaire : FR47980837660<br>
    Siège : 20 route de Brindas, 69630 Chaponost, France<br>
    Contact : <a href="mailto:contact@veridian.site">contact@veridian.site</a> · 04 82 53 07 45<br>
    Directeur de la publication : Robert Brunon</p>
  <h2>Hébergement</h2>
  <p>Cloudflare Inc., 101 Townsend St, San Francisco, CA 94107, États-Unis.</p>
  <h2>Données personnelles</h2>
  <p>Ce site ne dépose aucun cookie et ne mesure pas l'audience. Les messages envoyés depuis le domaine {dom} sont
    adressés à des professionnels, à partir de coordonnées professionnelles publiques, sur le fondement de l'intérêt
    légitime. Vous pouvez à tout moment vous y opposer, et demander l'accès, la rectification ou l'effacement de vos
    données, en écrivant à <a href="mailto:contact@veridian.site">contact@veridian.site</a>. Vous pouvez saisir la CNIL
    (<a href="https://www.cnil.fr">cnil.fr</a>).</p>
  <h2>Propriété intellectuelle</h2>
  <p>Les textes et éléments graphiques de ce site appartiennent à Robert Brunon. Toute reproduction sans autorisation
    écrite préalable est interdite.</p>"""

HEADERS = """/*
  Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'
  Strict-Transport-Security: max-age=31536000; includeSubDomains
  X-Content-Type-Options: nosniff
  Referrer-Policy: no-referrer
  Permissions-Policy: camera=(), microphone=(), geolocation=()
"""


def choix(dom: str, n: int, sel: str) -> int:
    return int(hashlib.sha256(f"{sel}:{dom}".encode()).hexdigest(), 16) % n


def styles_pris(sauf: str) -> list[dict]:
    """Styles des autres sites (sites/<nom>/style.json) : un domaine neuf ne reprend ni leur palette ni leur police."""
    return [json.loads(f.read_text()) for f in SITES.glob("*/style.json") if f.parent.name != sauf]


def tirer(dom: str, n: int, sel: str, pris: set[int]) -> int:
    """Premier indice libre dans un ordre propre au nom ; si tout est pris (parc plus grand que la liste), le moins utilisé."""
    depart = choix(dom, n, sel)
    ordre = [(depart + i) % n for i in range(n)]
    libres = [i for i in ordre if i not in pris]
    return libres[0] if libres else depart


def generer(dom: str, date: str) -> Path:
    """Écrit sites/<nom>/ (public/, wrangler.toml, style.json). Rend le dossier."""
    nom = dom.split(".")[0]
    marque = nom.capitalize()
    autres = styles_pris(nom)
    ip = tirer(dom, len(PALETTES), "palette", {a["palette"] for a in autres})
    ipo = tirer(dom, len(POLICES), "police", {a["police"] for a in autres})
    iac = tirer(dom, len(ACCROCHES), "accroche", {a["accroche"] for a in autres[-3:]})
    iic = tirer(dom, len(ICONES), "icone", {a["icone"] for a in autres[-3:]})
    bandeau, fond, accent, texte, lien = PALETTES[ip]
    police = POLICES[ipo]
    accroche = ACCROCHES[iac]
    icone = ICONES[iic].format(a=accent.replace("#", "%23"), b=bandeau.replace("#", "%23"))
    clair = (choix(dom, 2, "disposition") == 1) if not autres else not autres[-1].get("clair", False)
    hb, ht = (fond, texte) if clair else (bandeau, fond)
    style = f"""  body {{ margin:0; font-family:{police}; color:{texte}; background:{fond}; line-height:1.6; }}
  header {{ background:{hb}; color:{ht}; padding:4rem 1.5rem 3rem; {'border-bottom:6px solid ' + accent + ';' if clair else ''} }}
  .cadre {{ max-width:46rem; margin:0 auto; }}
  .marque {{ display:flex; align-items:center; gap:.7rem; font-weight:bold; letter-spacing:.06em; }}
  .marque img {{ width:2rem; height:2rem; }}
  h1 {{ font-weight:normal; font-size:clamp(1.7rem,4.5vw,2.5rem); line-height:1.25; margin:1.8rem 0 1rem; }}
  main {{ padding:2.5rem 1.5rem; }} h2 {{ font-weight:normal; font-size:1.3rem; margin-top:2.4rem; }}
  .encadre {{ background:#fff; border-left:4px solid {accent}; padding:1rem 1.3rem; margin:1.4rem 0; }}
  a {{ color:{lien}; }} footer {{ font-size:.9rem; padding:2rem 1.5rem 3rem; opacity:.8; }}"""
    tete = f"""<!doctype html>
<html lang="fr">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="icon" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E{icone}%3C/svg%3E">"""
    marque_html = f"""<div class="marque"><img alt="" src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E{icone}%3C/svg%3E">{marque}</div>"""
    index = f"""{tete}
<title>{marque} · {accroche.rstrip('.')}</title>
<meta name="description" content="{marque} est un service de Veridian : sites internet, référencement et outils commerciaux pour les entreprises.">
<style>
{style}
</style>
</head>
<body>
<header><div class="cadre">
  {marque_html}
  <h1>{accroche}</h1>
  <p>{marque} est un service de Veridian, entreprise de développement web installée à Chaponost, près de Lyon.</p>
</div></header>
<main><div class="cadre">
  <h2>Ce que nous faisons</h2>
  <ul>
    <li>Création et refonte de sites internet rapides, pensés pour être trouvés sur Google.</li>
    <li>Référencement local et suivi des demandes de contact.</li>
    <li>Outils commerciaux : CRM, envoi de mails, suivi des appels.</li>
    <li>Formations à l'usage de l'intelligence artificielle en entreprise.</li>
  </ul>
  <h2>Vous avez reçu un message de notre part</h2>
  <p>Nous écrivons à des professionnels dont l'activité peut avoir besoin de nos services, à partir de coordonnées
    professionnelles publiques. Chaque message indique qui nous sommes et comment ne plus être contacté.</p>
  <div class="encadre"><strong>Ne plus recevoir nos messages :</strong> répondez simplement « stop » au message reçu, ou
    écrivez à <a href="mailto:contact@veridian.site?subject=Opposition%20{marque}">contact@veridian.site</a> avec l'objet
    « Opposition ». Votre adresse est retirée de toutes nos listes, sans délai.</div>
  <p>Vous pouvez aussi demander l'accès, la rectification ou l'effacement des données qui vous concernent, à la même
    adresse. En cas de désaccord, vous pouvez saisir la CNIL (<a href="https://www.cnil.fr">cnil.fr</a>).</p>
  <h2>Nous contacter</h2>
  <p>Veridian, 20 route de Brindas, 69630 Chaponost, France<br>
    <a href="mailto:contact@veridian.site">contact@veridian.site</a> · <a href="tel:+33482530745">04 82 53 07 45</a><br>
    Site principal : <a href="https://veridian.site">veridian.site</a></p>
</div></main>
<footer><div class="cadre">{marque}, un service de Veridian · <a href="/mentions-legales">Mentions légales</a></div></footer>
</body>
</html>
"""
    mentions = f"""{tete}
<title>Mentions légales · {marque}</title>
<meta name="robots" content="noindex">
<style>
{style}
</style>
</head>
<body><main><div class="cadre">
  <p><a href="/">← {marque}</a></p>
  <h1>Mentions légales</h1>
  <p>Dernière mise à jour : {date}.</p>
{MENTIONS.format(dom=dom)}
</div></main></body>
</html>
"""
    dossier = SITES / nom
    (dossier / "public").mkdir(parents=True, exist_ok=True)
    (dossier / "style.json").write_text(json.dumps({"palette": ip, "police": ipo, "accroche": iac, "icone": iic, "clair": clair}) + "\n")
    (dossier / "public/index.html").write_text(index)
    (dossier / "public/mentions-legales.html").write_text(mentions)
    (dossier / "public/_headers").write_text(HEADERS)
    (dossier / "public/robots.txt").write_text("User-agent: *\nAllow: /\n")
    (dossier / "wrangler.toml").write_text(f"""# Site d'accueil du domaine d'envoi {dom} (fiche 121 de notifuse-veridian), généré par sites.py. Fichiers statiques seuls.
name = "{nom}"
compatibility_date = "2026-12-01"
workers_dev = false
preview_urls = false
routes = [{{ pattern = "{dom}", custom_domain = true }}]

[assets]
directory = "./public"
html_handling = "drop-trailing-slash"
not_found_handling = "404-page"
""")
    return dossier

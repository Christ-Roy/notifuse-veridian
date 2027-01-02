#!/usr/bin/env python3
"""
notifuse — CLI unifié pour piloter 100% de l'app Notifuse Veridian par API.

Modèle EXACT du CLI `analytics` (~/.claude/skills/analytics-provision/bin/analytics) :
argparse + subparsers, load_env()/get_key() lisant ~/credentials/.all-creds.env,
call() central, out() uniforme, --env (DÉFAUT PROD), doctor en self-test.

Notifuse a TROIS mécaniques d'auth (le CLI les choisit tout seul selon la route) :

  1. HMAC Hub  — routes /api/tenants/* et /api/veridian/admin/* (provision, wipe,
     cold-simulate, grant-unlimited, gc, stats…). Canonical `${ts}.${rawBody}`,
     headers x-veridian-app/x-veridian-timestamp(ms)/X-Veridian-Hub-Signature.
     Secret : NOTIFUSE_HUB_API_SECRET.
  2. JWT owner — routes OWNER-ONLY (workspaces.createIntegration/updateIntegration,
     workspaces.update settings cold). Obtenu programmatiquement :
     propriétaire lu par /api/veridian/membres (HMAC) → issue-magic-link (hub_user_id) → auth_token embarqué dans le HTML.
  3. JWT api_key — toutes les autres routes applicatives (broadcasts, templates,
     contacts, automations, transactional, webhooks…). NOTIFUSE_API_KEY si fournie,
     sinon le JWT owner (jamais de provision).

ZÉRO mail réel : `verify`/`dry-run` tapent les PRÉDICATS EXACTS des gates cold via
`/api/veridian/admin/cold-simulate` (staging-only) — aucun SMTP ouvert. L'envoi réel
(transactional.send / broadcasts.sendToIndividual) exige le flag --real-send.

CREDENTIALS — jamais hardcodés, lus depuis ~/credentials/.all-creds.env :
  NOTIFUSE_HUB_API_SECRET   (HMAC Hub → provision/wipe/admin/cold-simulate + owner login)
  NOTIFUSE_API_KEY          (JWT api_key machine, optionnel)
Défaut = PROD. `--env staging` bascule sur staging.

USAGE — survol (détail : notifuse <cmd> --help, ou SKILL.md)
============================================================
  notifuse doctor [--env]                self-test : health 200 + HMAC round-trip + (staging) cold-simulate
  notifuse provision <tid> --email <e> [--owner-hub-user-id <uuid>]   provisionne un tenant (HMAC). Renvoie ws+api_key+auto_login_url
  notifuse wipe --prefix P | --ids a,b    wipe tenant(s) de test (HMAC, staging)
  notifuse verify <ws> [--cap N ...]      DRY-RUN cold : les gates bloqueraient-ils ? ZÉRO mail (cold-simulate)
  notifuse dry-run <ws>                   alias de verify (batterie complète de prédicats)
  notifuse status <ws>                    état consolidé : plan, contacts, intégrations, config cold, breakdown
  notifuse breakdown <ws> [--list L]      contacts par classe de provider destinataire

  notifuse keys:list <ws>                 liste les api_keys (jamais le secret)
  notifuse keys:provision <ws>            émet une nouvelle api_key (workspaces.createAPIKey)

  notifuse integrations:list|get <ws>     intégrations (5 types) + config cold par infra
  notifuse integrations:plan|apply [--env]  IAC cold (délègue notifuse-iac.sh)
  notifuse integrations:cold <ws> --id I  pose rates/caps/exclusion/window/pixel/tracking/--bounce-freeze-threshold sur une infra (owner)
  notifuse integrations:create-smtp|create-imap <ws> --name N --host H --port P --user U --password-env VAR ...
  notifuse integrations:create-supabase <ws> --name N [--email-hook-key K] [--user-hook-key K] (owner)
  notifuse integrations:create-firecrawl <ws> --name N --api-key K (owner)
  notifuse integrations:create-llm <ws> --name N --provider anthropic|openai --api-key K [--model M] (owner)
  notifuse integrations:update|delete <ws> --id I [...]   (owner ; update préserve les secrets)

  notifuse settings:get <ws> [--key K]    dump des settings du workspace (owner)
  notifuse settings:set <ws> <key> <val>  patche UNE clé (merge+update intégral, owner)
  notifuse settings:update <ws> --file s.json   merge multi-clés sur l'existant (owner)

  notifuse templates:push <ws> --file X.mjml --name N [--id ID] [--subject S]   create/update idempotent, code-mode, IA-first
  notifuse broadcasts:list|get|create|update|delete|schedule|cancel|pause|resume <ws> ...
  notifuse broadcasts:send-test <ws> --id B --email a@b.c [--real-send]
  notifuse templates:list|get|create|update|delete|compile <ws> ...
  notifuse contacts:list|count|get|upsert|import|delete <ws> ...
  notifuse lists:list|get|create|update|delete|stats|subscribe <ws> ...
  notifuse segments:list|get|create|delete|contacts|rebuild <ws> ...
  notifuse events:list|get|upsert <ws> ...   (customEvents : champs top-level, external_id requis)
  notifuse members:list|invite|remove|permissions <ws> ...   (Team Settings, owner)
  notifuse-admin workspace-admins:grant|revoke <ws> --hub-user-id UUID --reason R --actor-hub-user-id UUID [--reinstate (grant)] [--yes]
                                          rôle d'espace « admin » (tous les droits d'un propriétaire, sauf supprimer l'espace, transférer la
                                          propriété, retirer un propriétaire). HMAC Hub, UUID du Hub jamais une adresse ; sans --yes : simulation
  notifuse-admin workspace-admins:list <ws>   rôles owner|admin|member + admin_granted / admin_withdrawn
  notifuse-admin admin:attach-owner --data '{"tenant_id":..,"owner_email":..,"hub_user_id":..}' [--transfer --yes]
                                          sans --transfer : refus si un autre propriétaire humain existe. ⚠ --transfer RÉTROGRADE l'ancien propriétaire
  notifuse magic-link <ws> [--email e]    génère un lien de connexion (route SSO HMAC, aucune clé créée)
  notifuse profiles:overview [ws] [--json]  VÉRITÉ des profils d'envoi : plafond du jour + porte limitante, reste,
                                          fusible par couple, fenêtre, classes exclues, pause, IMAP lié (lecture, clé scopée OK)
  notifuse profiles:gaps [ws] [--json]    EFFECTIF vs théorique : par profil et par classe de messagerie, capacité configurée, utile (stock), envoyé,
                                          habituel (7 j), classes qui MANQUENT par rapport à avant, avec le nombre de contacts à inscrire
  notifuse profiles:link-imap <ws> --id P (--imap I | --none | --scope all|replies)   lie un profil à sa boîte IMAP de retour (owner)
  notifuse profiles:set-usage <ws> --id P --usage commercial|transactional|unassigned [--remplacer-transactionnel] [--remplacer-defaut] [--reprendre] [--jour-et-nuit]
                                                              usage EXCLUSIF d'un profil : rotation commerciale, profil transactionnel réservé, ou hors service (serveur : exclusivité, rotation jamais vidée, profil vérifié)
  notifuse profiles:create <ws> --type smtp|gmail-app-password --name N --from-email E (--secret-stdin | --secret-file F) ...
  notifuse profiles:gmail-accounts <ws>   Gmail reliés au Hub (« Connecter Gmail »), limite du plan, profil lié
  notifuse profiles:use-sending-password <ws> --imap I   lit une boîte de retour refusée avec le mot de passe d'envoi du même compte (essayé une fois, enregistré s'il est accepté)
  notifuse profiles:read-gmail <ws> --id P [--secret-stdin | --secret-file F]   lit AUSSI les réponses dans un Gmail relié au Hub (mot de passe d'application essayé une fois, même profil)
  notifuse profiles:disconnect-gmail <ws> --id P   révoque au Hub le jeton Google du profil (puis le supprimer)
                                                              crée un profil d'envoi (+ boîte IMAP liée), atomique, owner. Le secret se lit sur stdin ou dans un
                                                              fichier, JAMAIS en argument, jamais affiché ni loggé. Gmail : https://myaccount.google.com/apppasswords
  notifuse policy:show [ws] [--class C] [--explain] [--json]   règles d'envoi PAR DÉFAUT de chaque classe de fournisseur destinataire (plafond/jour, cadence, part de chauffe,
                                                              seuil de ralentissement, réponses observées) avec leur origine ; chaque règle expliquée en français
  notifuse policy:set <ws> --class C [--cap N] [--rate R] [--warmup-share S] [--threshold T] [--reason T]   surcharge pour ce workspace ; policy:reset <ws> --class C [--rule R]
  notifuse mx:pause-set <ws> --suffix serviciodecorreo.es [--reason T]   reporte les envois commerciaux vers cet hébergeur (MX) ; mx:pause-list, mx:pause-delete --suffix S
  notifuse stock:overview [ws] [--days N] [--enrolled-list L] [--reserve-list L] [--json]   STOCK par classe : inscrits, réserve, plafond du jour, jours de couverture (le tableau de
                                                              stock-par-classe.py), jamais contactés, couverture à planifier, statut et contacts à aller chercher. stock:config [ws] [options] : définition du stock
  notifuse contacts:intake [ws] --file f.csv|f.json [--lists l] [--dedupe email,siren,domain] [--existing attach|update|skip] [--dry-run]   import en masse dédoublonné, sans désinscrits, rebonds ni plaintes (lots de 1000)
  notifuse reservoir:status [ws] [--lists l] [--automation ID]   par liste : activables, et pourquoi pas les autres
  notifuse reservoir:activate [ws] --automation ID --list L|--segment S|--emails a,b [--limit N] [--dry-run]   fait entrer un lot dans une séquence active (les plafonds d'envoi ne bougent pas)
  notifuse policy:suggest-enrollment [ws] [--days N] [--emails] [--limit N]   combien de contacts de la réserve inscrire par classe pour tenir N jours sans dépasser les plafonds, combien aller
                                                              chercher ; N'INSCRIT PERSONNE (--emails : les adresses et les commandes à lancer toi-même)
  notifuse policy:priority [ws] [--broadcast ID | --automation ID] [--set 2..9 | --clear]   priorité d'envoi d'une campagne ou automation (défaut 5, 1 réservé au transactionnel)
  notifuse prospection:stats <ws> [--start AAAA-MM-JJ] [--end AAAA-MM-JJ]   agrégats du tableau de bord de prospection (réponses par séquence et liste,
                                                              avancement J0/J+4/J+10, sorties par raison, stock par liste ; lecture, clé scopée OK)
  notifuse reconcile:run <ws> [--check C]... [--json]   recoupe ce que le logiciel croit (statuts, compteurs, classes, stock) avec la réalité ; code de sortie 0 = tout concorde,
                                                              1 = des écarts (cause en français, réparation proposée), 2 = un contrôle n'a pas abouti (jamais « ok »)
  notifuse reconcile:report <ws> [--check C] [--all] [--json]   écarts ouverts (--all : aussi les résolus), sans rien exécuter ; mêmes codes de sortie
  notifuse reconcile:resolve <ws> --id F [--dry-run | --dismiss [--note T]] [--yes]   applique la réparation proposée d'un écart (--yes requis), la simule (--dry-run)
                                                              ou l'écarte 7 jours (--dismiss) ; rejoue le contrôle après coup et dit si l'écart a disparu
  notifuse mail:boxes <ws>                         boîtes (une par profil d'envoi et par adresse) : compteurs, état de la lecture IMAP (L1, V63)
  notifuse mail:list <ws> [--mailbox B] [--contact E] [--thread T] [--kind K,K] [--direction in|out] [--handled|--unhandled] [--since D] [--until D] [-q TXT [--body]] [--include-duplicates] [--limit N] [--cursor C]
  notifuse mail:get <ws> --id M [--headers] [--json]   un mail en entier : en-têtes, rapport de non-remise expliqué en français, lien vers l'envoi, pièces jointes, texte
  notifuse mail:raw <ws> --id M [--out F.eml]      message brut RFC 822 (un mail envoyé est reconstitué depuis son rendu conservé, et le dit)
  notifuse mail:attachment <ws> --id M --index N [--out F]   contenu d'une pièce jointe
  notifuse mail:thread <ws> (--thread T | --contact E) [--no-body]   le fil en chronologie : premier mail, relances, réponse, rebond
  notifuse mail:threads <ws> --contact E           les fils d'un contact (résumés)
  notifuse mail:update <ws> --id M [--handled|--unhandled] [--label L]... [--clear-labels]   traité / à traiter, libellés
  notifuse mail:send <ws> --profile P --to E --subject S (--text T|--text-file F|--html-file F) [--cc E]... [--attach FICHIER]... [--yes]   envoie tout de suite, pièces jointes comprises (sans --yes : simulation)
  notifuse mail:reply <ws> --id M (--text ...) [--profile P] [--subject S] [--attach FICHIER]... [--yes]   répond dans le fil (In-Reply-To, References), par le profil qui a reçu
  notifuse mail:events <ws> [--since-seq N] [--direction in|out|any] [--kind K] [--max N] [--timeout S]   flux des nouveaux messages, reprise exacte par numéro d'ordre
  notifuse folders:list <ws> --kind segments|lists|templates [--json]            arbre des dossiers (L2, V65) : dossiers, compteurs, objets
  notifuse folders:create <ws> --kind K (--name N [--parent ID] | --path "A / B") [--position N | --before ID]
  notifuse folders:rename <ws> --id ID --name N      renomme (les noms « A / B / C » des objets suivent)
  notifuse folders:move <ws> --id ID [--parent ID|root] [--position N | --before ID]
  notifuse folders:delete <ws> --id ID [--to-parent]     refuse un dossier non vide sauf --to-parent ; ne supprime jamais un objet
  notifuse folders:reorder <ws> --kind K [--parent ID] [--folders id,id] [--items id,id]
  notifuse segments:move|lists:move|templates:move <ws> --id ID [--id ID2 ...] (--folder ID | --path "A / B" | --root) [--position N | --before ID] [--name NOUVEAU_LIBELLE]
  notifuse queue:explain <ws> [--group-by node,reason,profile,class,automation] [--automation X] [--node N] [--reason R] [--profile P] [--class C] [--status S] [--entry ID] [--json]
                                                              pourquoi les mails sont en file : tableau groupé (count, jamais examinés, plus ancienne, prochaine tentative) + orphelins ;
                                                              --entry ID = détail de l'entrée et sa dernière décision gate par gate (lecture, clé scopée OK)
  notifuse logs:alternance <ws> --since T [--until T] [--json]   plus longue série d'un même éditeur de passerelle (envois partis)
  notifuse logs:decisions <ws> [--email E] [--automation X] [--node N] [--entry ID] [--reason R] [--outcome sent|deferred|failed|discarded|exited|recomputed]
                               [--since 2h|7d|RFC3339] [--limit N] [--trace] [--all] [--json]    journal des décisions du worker (--all : jusqu'à 5 pages ; lecture)
  notifuse queue:recompute <ws> --automation X [--node N] [--reason R] [--profile P] [--entry ID ...] --limit N [--yes]
                                                              remet des entrées au recalcul (next_retry_at et raison effacés, rien supprimé) ; SANS --yes : affiche le corps et ne fait rien
  notifuse profiles:pause|resume <ws> --id P                    met en pause / relance un profil commercial (workspace:write, effet immédiat au worker ; refusé sur un transactionnel)
  notifuse analytics:query <ws> --query @q.json    (analytics:schemas pour les schémas)
  notifuse messages:list <ws> [--param limit=50]   historique des envois
  notifuse automations:list|get|create|update|delete|activate|pause|enroll <ws> ...
  notifuse transactional:list|get|create|update|delete <ws> ...
  notifuse transactional:send <ws> --id N --email e [--data '<json>'] --real-send
  notifuse webhooks:list|get|create|update|delete|test|deliveries|toggle <ws> ...

  notifuse admin:tenants [--prefix P] [--orphans]     listing admin (HMAC)
  notifuse admin:grant-unlimited <tid>                tenant → enterprise illimité (HMAC)
  notifuse admin:gc-orphans [--dry-run] [--cap N]     GC bases workspace orphelines (HMAC, staging)
  notifuse admin:stats                                stats cron cleanup (HMAC, staging)
  notifuse admin:cold-simulate <ws> --mode M [...]    frappe un prédicat de gate cold (HMAC, staging)

  notifuse api <GET|POST> <resource.verb> --workspace <ws> [--param k=v ...] [--data '<json>'|@file] [--auth A]
        Échappatoire : tape N'IMPORTE quelle des 84 routes. --auth = auto|hmac|owner|apikey|none.
        ex: notifuse api GET contacts.count --workspace ws_x
        ex: notifuse api POST templates.create --data @tpl.json

Toute commande sort un JSON lisible (jq-friendly) + exit code != 0 si l'API
renvoie une erreur (401/403/404/400/409/5xx) — donc scriptable/testable.
"""
import argparse
import csv
import getpass
import html
import hashlib
import hmac as hmaclib
import json
import uuid
import os
import re
import shutil
import subprocess
import sys
import time
import urllib.parse
import urllib.request
import urllib.error

# 13/12/2026 : Cloudflare refuse l'agent par défaut « Python-urllib » (403, error code 1010) devant le Hub.
# Toute requête de ce module porte donc un agent nommé, sauf si elle en fixe un elle-même.
_opener = urllib.request.build_opener()
USER_AGENT = "veridian-notifuse-cli/1.0"
_opener.addheaders = [("User-Agent", USER_AGENT)]
urllib.request.install_opener(_opener)
from datetime import datetime, timedelta, timezone
from pathlib import Path
try:
    from zoneinfo import ZoneInfo
except Exception:  # pragma: no cover — très vieux Python sans stdlib zoneinfo
    ZoneInfo = None

ENV_PATH = Path.home() / "credentials" / ".all-creds.env"
REPO_ROOT = Path.home() / "Bureau" / "veridian-platform" / "notifuse-veridian"
IAC_SCRIPT = REPO_ROOT / "scripts" / "iac" / "notifuse-iac.sh"

BASES = {
    "prod": "https://notifuse.app.veridian.site",
    "staging": "https://notifuse.staging.veridian.site",
}
HMAC_SECRET_VAR = "NOTIFUSE_HUB_API_SECRET"
APIKEY_VAR = "NOTIFUSE_API_KEY"

# Routes qui exigent l'auth HMAC Hub (préfixes). Tout le reste = JWT.
HMAC_PREFIXES = ("/api/tenants/", "/api/veridian/admin/", "/api/sso/", "/api/users/by-email")
# Routes /api/<resource>.<verb> OWNER-ONLY (cf docs/AGENT-API.md §1).
OWNER_ONLY = {"workspaces.createIntegration", "workspaces.updateIntegration",
              "workspaces.deleteIntegration", "workspaces.update",
              "workspaces.createAPIKey", "workspaces.create", "workspaces.delete"}
# Routes app servies en GET (query params, pas de body).
GET_VERBS = {
    "automations.get", "automations.list", "automations.nodeExecutions", "automations.enrollments",
    "broadcasts.get", "broadcasts.getTestResults", "broadcasts.list",
    "contacts.count", "contacts.getByEmail", "contacts.getByExternalID", "contacts.list",
    "templates.get", "templates.list",
    "webhookSubscriptions.deliveries", "webhookSubscriptions.eventTypes",
    "webhookSubscriptions.get", "webhookSubscriptions.list",
    "veridian/contacts.providerBreakdown",
    "veridian/messages.engagementByClass", "veridian/messages.replyStats",
    "veridian/templates.deliverabilityScore",
    "workspaces.get", "workspaces.list", "workspaces.members",
    "lists.get", "lists.list", "lists.stats",
    "segments.get", "segments.list", "segments.contacts", "transactional.get", "transactional.list",
    "customEvents.get", "customEvents.list", "messages.list", "messages.broadcastStats",
    "settings.get", "user.me", "timeline.list", "inboundWebhookEvents.list",
    "blogPosts.list", "blogPosts.get", "blogCategories.list", "blogThemes.list",
    # Ajouts couverture totale 2026-10-03 (mission "pilotage pixel") :
    "automations.nodeExecutions", "contactLists.getByIDs",
    "contactLists.getContactsByList", "contactLists.getListsByContact",
    "contacts.getByExternalID", "blogThemes.getPublished", "blogThemes.get",
    "templateBlocks.list", "templateBlocks.get", "tasks.list", "tasks.get",
    "workspaces.list", "workspaces.verifyInvitationToken",
    "user.updateLanguage", "setup.status", "webhooks.status",
    "veridian/emailProfiles.usage", "veridian/emailProfiles.overview",
    "veridian/hub-discovery/me", "veridian/mode",
}

# ---------------------------------------------------------------------------
# COUVERTURE TOTALE (mission 2026-10-03 "pilotage pixel") — chaque route
# /api/* du fork a une commande CLI dédiée. Le principe anti-dérive : TOUT
# nom de commande ci-dessous DOIT exister réellement dans argparse (vérifié
# au parsing, voir build_parser) et la liste des routes couvertes DOIT être
# égale à l'ensemble extrait du routeur Go (voir scripts/coverage_test.sh du
# skill — "notifuse __routes" dumpe cet ensemble, diffé contre le routeur).
# Retirer une commande SANS retirer sa ligne ici fait échouer le check
# d'existence ; retirer sa ligne ici sans retirer la commande fait échouer
# le diff de couverture. Les deux sens sont gardés RED par construction.
# ---------------------------------------------------------------------------
_REGISTERED_COMMANDS = set()          # rempli par le shim de sub.add_parser
COMMAND_ROUTES = {}                    # nom de commande -> [routes /api/... couvertes]

# Commandes PRÉ-EXISTANTES (avant la mission) -> route(s) qu'elles couvrent
# réellement (audit du code, 2026-10-03 : grep des call_hmac/call_jwt/app_call
# littéraux — cf rapport). Une route peut être couverte par plusieurs commandes
# (ex workspaces.get par status/integrations:list/settings:get...) : on ne
# liste ici qu'UNE commande suffisante par route, les autres sont des bonus.
EXISTING_COMMAND_ROUTES = {
    "analytics:query": ["/api/analytics.query"],
    "analytics:schemas": ["/api/analytics.schemas"],
    "automations:list": ["/api/automations.list"],
    "automations:get": ["/api/automations.get"],
    "automations:create": ["/api/automations.create"],
    "automations:activate": ["/api/automations.activate"],
    "automations:pause": ["/api/automations.pause"],
    "automations:delete": ["/api/automations.delete"],
    "automations:update": ["/api/automations.update"],
    "automations:enroll": ["/api/automations.enroll"],
    "automations:enrollments": ["/api/automations.enrollments"],
    "queue:entries": ["/api/veridian/queue.entries"],
    "queue:cancel": ["/api/veridian/queue.cancel"],
    "broadcasts:list": ["/api/broadcasts.list"],
    "broadcasts:get": ["/api/broadcasts.get"],
    "broadcasts:create": ["/api/broadcasts.create"],
    "broadcasts:cancel": ["/api/broadcasts.cancel"],
    "broadcasts:pause": ["/api/broadcasts.pause"],
    "broadcasts:resume": ["/api/broadcasts.resume"],
    "broadcasts:delete": ["/api/broadcasts.delete"],
    "broadcasts:schedule": ["/api/broadcasts.schedule"],
    "broadcasts:send-test": ["/api/broadcasts.sendToIndividual"],
    "templates:list": ["/api/templates.list"],
    "templates:get": ["/api/templates.get"],
    "templates:create": ["/api/templates.create"],
    "templates:delete": ["/api/templates.delete"],
    "templates:compile": ["/api/templates.compile"],
    "contacts:list": ["/api/contacts.list"],
    "contacts:count": ["/api/contacts.count"],
    "contacts:get": ["/api/contacts.getByEmail"],
    "contacts:upsert": ["/api/contacts.upsert"],
    "contacts:import": ["/api/contacts.import"],
    "contacts:delete": ["/api/contacts.delete"],
    "corbeille:list": ["/api/veridian/corbeille.list"],
    "corbeille:restaurer": ["/api/veridian/corbeille.restaurer"],
    "corbeille:vider": ["/api/veridian/corbeille.vider"],
    "lists:subscribe": ["/api/lists.subscribe"],
    "lists:list": ["/api/lists.list"],
    "lists:get": ["/api/lists.get"],
    "lists:create": ["/api/lists.create"],
    "lists:update": ["/api/lists.update"],
    "lists:delete": ["/api/lists.delete"],
    "lists:stats": ["/api/lists.stats"],
    "segments:list": ["/api/segments.list"],
    "segments:get": ["/api/segments.get"],
    "segments:create": ["/api/segments.create"],
    "segments:delete": ["/api/segments.delete"],
    "segments:contacts": ["/api/segments.contacts"],
    "segments:rebuild": ["/api/segments.rebuild"],
    "members:list": ["/api/workspaces.members"],
    "members:invite": ["/api/veridian/workspaces.inviteMember"],
    "members:remove": ["/api/workspaces.removeMember"],
    "members:permissions": ["/api/workspaces.setUserPermissions"],
    "magic-link": ["/api/sso/issue-magic-link"],
    "events:list": ["/api/customEvents.list"],
    "events:get": ["/api/customEvents.get"],
    "events:upsert": ["/api/customEvents.upsert"],
    "messages:list": ["/api/messages.list"],
    "transactional:list": ["/api/transactional.list"],
    "transactional:get": ["/api/transactional.get"],
    "transactional:create": ["/api/transactional.create"],
    "transactional:delete": ["/api/transactional.delete"],
    "transactional:send": ["/api/transactional.send"],
    "webhooks:list": ["/api/webhookSubscriptions.list"],
    "webhooks:get": ["/api/webhookSubscriptions.get"],
    "webhooks:create": ["/api/webhookSubscriptions.create"],
    "webhooks:delete": ["/api/webhookSubscriptions.delete"],
    "webhooks:test": ["/api/webhookSubscriptions.test"],
    "webhooks:toggle": ["/api/webhookSubscriptions.toggle"],
    "webhooks:regenerateSecret": ["/api/webhookSubscriptions.regenerateSecret"],
    "webhooks:deliveries": ["/api/webhookSubscriptions.deliveries"],
    "keys:provision": ["/api/workspaces.createAPIKey"],
    # Mission 2026-10-04 (audit CLI, coverage Go=199 vs CLI=195) : keys:list/
    # keys:revoke appelaient workspaces.members/removeMember (generique,
    # couverts par ailleurs via members:list/members:remove) -- bascules sur
    # les routes DEDIEES posees par la mission "API & agents" (page console
    # "API & agents"), plus sures (revokeAPIKey refuse un user qui n'est pas
    # une api_key, removeMember etait generique a tout type de membre).
    "keys:list": ["/api/workspaces.listAPIKeys"],
    # relay:info (fiche 71) : paramètres du relais SMTP de soumission, lecture seule, jamais le secret.
    "relay:info": ["/api/workspaces.listAPIKeys"],
    "keys:revoke": ["/api/workspaces.revokeAPIKey"],
    "integrations:create-smtp": ["/api/workspaces.createIntegration"],
    "integrations:delete": ["/api/workspaces.deleteIntegration"],
    "integrations:verify": ["/api/veridian/admin/email-integration.verify", "/api/veridian/emailProfiles.verify"],
    "integrations:export": ["/api/veridian/admin/email-integration.export"],
    "integrations:update": ["/api/workspaces.updateIntegration"],
    "integrations:list": ["/api/workspaces.get"],
    "settings:set": ["/api/workspaces.update"],
    "provision": ["/api/tenants/provision"],
    "wipe": ["/api/veridian/admin/wipe-test-tenants"],
    "status": ["/api/tenants/{id}/status"],
    "breakdown": ["/api/veridian/contacts.providerBreakdown"],
    "admin:tenants": ["/api/veridian/admin/tenants"],
    "admin:grant-unlimited": ["/api/veridian/admin/grant-unlimited"],
    "admin:gc-orphans": ["/api/veridian/admin/gc-orphan-workspace-dbs"],
    "admin:stats": ["/api/veridian/admin/test-tenants-stats"],
    "admin:cold-simulate": ["/api/veridian/admin/cold-simulate"],
}

# ---------------------------------------------------------------------------
# SPLIT ADMIN / USER (mission Robert 03/10). Liste EXHAUSTIVE, tenue à la
# main, des commandes exposées par le point d'entrée `notifuse` (CLI user,
# scopé à UN workspace via sa propre api_key). Tout ce qui n'est PAS ici
# (HMAC Hub, admin veridian, owner cross-workspace, mint/révocation de clés,
# intégrations, settings, membres, magic-link, long tail générique) reste
# réservé à `notifuse-admin`, qui lui couvre tout (superset, super clé).
# coverage_test.sh vérifie que rien d'admin/HMAC/owner n'a fuité ici.
WORKSPACE_COMMANDS = frozenset({
    # lists
    "lists:list", "lists:get", "lists:create", "lists:update", "lists:delete",
    "lists:stats", "lists:subscribe",
    # desabonnement (obligation legale) : statut d un contact sur une liste, cle du workspace.
    # Scope workspace verifie cote serveur (AuthenticateUserForWorkspace : une cle d un autre workspace = 403).
    "contactLists:updateStatus",
    # contacts
    "contacts:list", "contacts:count", "contacts:get", "contacts:upsert",
    "contacts:import", "contacts:delete", "contacts:get-by-external-id",
    "corbeille:list", "corbeille:restaurer", "corbeille:vider",
    # segments
    "segments:list", "segments:get", "segments:create", "segments:delete",
    "segments:contacts", "segments:rebuild", "segments:update", "segments:preview",
    # templates
    "templates:list", "templates:get", "templates:create", "templates:delete",
    "templates:push", "templates:compile", "templates:update",
    # automations (dont exit/reset d'un contact)
    "automations:list", "automations:get", "automations:create",
    "automations:activate", "automations:pause", "automations:delete",
    "automations:update", "automations:enroll", "automations:exit-contact",
    "automations:reset-contact", "automations:nodeExecutions", "automations:enrollments",
    # broadcasts
    "broadcasts:list", "broadcasts:get", "broadcasts:create", "broadcasts:update",
    "broadcasts:delete", "broadcasts:schedule", "broadcasts:cancel",
    "broadcasts:pause", "broadcasts:resume", "broadcasts:send-test",
    "broadcasts:getTestResults", "broadcasts:selectWinner",
    "broadcasts:refreshGlobalFeed", "broadcasts:testRecipientFeed",
    # transactional
    "transactional:list", "transactional:get", "transactional:create",
    "transactional:delete", "transactional:send", "transactional:update",
    "transactional:testTemplate",
    # webhooks
    "webhooks:list", "webhooks:get", "webhooks:create", "webhooks:delete",
    "webhooks:test", "webhooks:toggle", "webhooks:deliveries",
    "webhooks:update", "webhooks:eventTypes", "webhooks:regenerateSecret",
    # messages / analytics
    "messages:list", "messages:broadcastStats",
    "analytics:query", "analytics:schemas",
    # KPI reponses (GET /api/veridian/messages.replyStats, auth JWT/api_key du
    # workspace + permission contacts:read cote service : aucune route admin/HMAC).
    # Ajoute le 06/10/2026 : la commande etait refusee par le CLI scope.
    "veridian:reply-stats",
    # Fusible de reputation PAR COUPLE (domaine emetteur x classe destinataire),
    # GET /api/veridian/messages.reputationStatus (JWT workspace + message_history:read).
    "veridian:reputation-status",
    # Lot 2 (08/10/2026) : vérité d'un profil, GET /api/veridian/emailProfiles.overview
    # (JWT / clé API du workspace + message_history:read côté service). Lecture seule.
    "profiles:overview", "profiles:gaps",
    # Lot 4 (08/10/2026) : usage et pause d'un profil par l'API dédiée
    # POST /api/veridian/emailProfiles.setUsage|pause|resume (JWT / clé API du
    # workspace + workspace:write côté service). Exclusivité validée par le serveur.
    "profiles:set-usage", "profiles:pause", "profiles:resume",
    # Lot 5 (08/10/2026) : création d'un profil par l'API dédiée (propriétaire ; secret
    # sur stdin ou fichier) et agrégats du tableau de bord de prospection (lecture).
    "profiles:create", "prospection:stats",
    # 19/12/2026 (VER-289, VER-297, fiche 112 de Mail) : Gmail reliés au Hub, limite du plan, déconnexion.
    "profiles:gmail-accounts", "profiles:disconnect-gmail", "profiles:use-sending-password", "profiles:read-gmail",
    # L3 (29/10/2026) : politique d'envoi par classe et priorité des campagnes (clé scopée, permissions vérifiées côté serveur).
    "policy:show", "policy:set", "policy:reset", "policy:priority",
    "mx:pause-list", "mx:pause-set", "mx:pause-delete",
    "automation:daily-cap", "automation:set-daily-cap",
    "stock:overview", "stock:config",
    "policy:suggest-enrollment",
    # Fiche 85 (24/11/2026) : import en masse dédoublonné, réservoirs, activation par lots.
    "contacts:intake", "contacts:state", "reservoir:status", "reservoir:lists", "reservoir:activate",
    # Reprise amont 35.0 (27/11/2026) : clics par lien d'un envoi, en lecture (messages:read).
    "liens:rapport",
    # Lot 1 (10/10/2026) : pourquoi un mail n'est pas parti. queue:explain et logs:decisions en
    # lecture (automations:read) ; queue:recompute en écriture (automations:write, --yes requis).
    "queue:explain", "logs:decisions", "queue:recompute", "queue:entries", "queue:cancel",
    # L2 (29/10/2026) : dossiers natifs (V65). Lecture folders:list ; le reste en ecriture (droit « contacts » pour
    # les segments, « lists », « templates » : verifie cote serveur). Jamais de suppression d'objet.
    "folders:list", "folders:create", "folders:rename", "folders:move", "folders:delete", "folders:reorder",
    "segments:move", "lists:move", "templates:move",
    # L1b (29/10/2026) : réconciliateur. run/report en lecture (contacts, message_history et
    # automations :read), resolve exige en plus l'écriture de la ressource réparée.
    "reconcile:run", "reconcile:report", "reconcile:resolve",
    # L1 (29/10/2026) : boîte unifiée. Lecture message_history:read ; mail:update message_history:write ;
    # mail:send / mail:reply en plus transactional:write (verifie cote serveur). Module : notifuse_mail.py.
    "mail:boxes", "mail:list", "mail:get", "mail:raw", "mail:attachment", "mail:thread", "mail:threads",
    "mail:update", "mail:send", "mail:reply", "mail:events",
    # Réponses classées par intérêt (fiche 104) et brouillons de réponse (le serveur filtre par droits ; mail:access-reset reste opérateur).
    "mail:priorities", "mail:drafts", "mail:draft-reply", "mail:draft-delete", "mail:draft-candidates", "mail:draft-settings",
    # VER-166 (26/11/2026, fiche 97) : domaines d'envoi authentifiés (DKIM, SPF, DMARC). Lecture workspace:read, le reste
    # workspace:write (vérifié côté serveur). Jamais la clé privée. Module : notifuse_mail.py.
    "domains", "domains:add", "domains:verify", "domains:delete",
    # Fiche 79 (04/11/2026) : l'utilisateur d'un workspace pilote SES profils d'envoi et SES reglages avec
    # SA cle, comme l'admin. Serveur : proprietaire OU cle avec l'ecriture sur "workspace" (cle en lecture
    # seule refusee), isolation par AuthenticateUserForWorkspace (cle du workspace A sur B = 403), types
    # email SMTP et imap seulement ; supabase/llm/firecrawl, suppression, export des secrets, plan et
    # facturation, cles et equipe restent a l'admin ou au proprietaire. docs/claude/79-*.md.
    "integrations:list", "integrations:get", "integrations:cold", "integrations:update",
    "integrations:create-smtp", "integrations:create-imap", "integrations:verify", "profiles:link-imap",
    "breakdown", "status", "campaign:audit", "settings:get", "relay:info",
    "keys:list", "members:list", "members:get-permissions",
    "veridian:email-profile-usage", "veridian:engagement-by-class", "veridian:deliverability-score",
    "timeline:list", "inbound-events:list", "tasks:list", "tasks:get",
    "events:list", "events:get", "events:upsert", "events:import",
    "contactLists:getByIDs", "contactLists:getContactsByList", "contactLists:getListsByContact",
    "contactLists:removeContact",
    "template-blocks:list", "template-blocks:get", "template-blocks:create", "template-blocks:update",
    "template-blocks:delete",
    "blog:categories-list", "blog:categories-get", "blog:categories-create", "blog:categories-update",
    "blog:categories-delete", "blog:posts-list", "blog:posts-get", "blog:posts-create", "blog:posts-update",
    "blog:posts-delete", "blog:posts-publish", "blog:posts-unpublish", "blog:themes-list", "blog:themes-get",
    "blog:themes-get-published", "blog:themes-create", "blog:themes-update", "blog:themes-publish",
    # pixel / scripting (versions sans HMAC/admin, cf cmd_config/_SCOPED_MODE)
    "config", "env",
})

# Routes dont la nature est OWNER/CROSS-WORKSPACE/ADMIN même quand on y
# arrive via le chemin générique (cmd_generic_rv/cmd_raw_generic). Utilisé
# par coverage_test.sh pour prouver qu'aucune route de cette nature n'est
# jamais atteignable par une commande de WORKSPACE_COMMANDS.
ADMIN_ONLY_ROUTE_MARKERS = (
    "/api/tenants/", "/api/veridian/admin/", "/api/sso/", "/api/users/by-email",
    "/api/workspaces.deleteIntegration",  # createIntegration/updateIntegration : ouverts (fiche 79)
    "/api/workspaces.update",
    "/api/workspaces.createAPIKey", "/api/workspaces.create", "/api/workspaces.delete",
    "/api/workspaces.inviteMember", "/api/workspaces.removeMember",
    "/api/workspaces.setUserPermissions", "/api/workspaces.generateMagicLink",
    "/api/settings.", "/api/setup.",
)

# Routes qu'une commande de WORKSPACE_COMMANDS n'emploie QU'en mode admin ou opérateur (HMAC), jamais avec
# une clé de workspace : le CLI utilisateur passe par la route JWT (integrations:verify) ou ne les demande
# pas (status : plan et facturation). Dump `__admin-mode-only-routes` : coverage_test.sh les exclut du
# contrôle de fuite, sans les retirer de la couverture totale (`__routes`). Fiche 79.
ADMIN_MODE_ONLY_ROUTES = {
    "integrations:verify": ("/api/veridian/admin/email-integration.verify",),
    "status": ("/api/tenants/{id}/status",),
}

# Méthodes connues des routes que le routeur ouvre sous PLUSIEURS méthodes (15/12/2026, brief CLI/API/doc).
# Une route à méthode unique est couverte par son chemin ; dès qu'une route porte plusieurs méthodes, le garde
# du dépôt (scripts/veridian/cli_coverage_check.py) exige que chacune soit déclarée ici. Une méthode neuve sur
# n'importe quelle route (unique ou multiple) le rend donc ROUGE tant que la CLI ne l'a pas prise en compte.
# GET+POST : même lecture, paramètres en query ou en corps (enregistrement `both`), la CLI emploie l'une ou l'autre.
_LECTURE_GET_POST = ("GET", "POST")
ROUTE_METHODS = {
    "/api/automations.enroll": ("GET", "POST"),             # GET : inscriptions ; POST : inscrire (automations:enroll)
    "/api/hub/ia/fils/{session}": ("GET", "PUT"),           # lire ou remplacer un fil « Mon IA » (hub:ia-fil)
    "/api/hub/organisations/sync": ("GET", "POST"),         # lire l'état ou pousser l'organisation (Hub)
    "/api/hub/workspace-admins": ("GET", "POST"),           # lire ou poser les admins d'espace (Hub)
    "/api/sso/issue-magic-link": _LECTURE_GET_POST,
    "/api/users/by-email": _LECTURE_GET_POST,
    "/api/veridian/admin/gc-orphan-workspace-dbs": ("GET", "POST"),  # GET : état ; POST : ramasser
    "/api/veridian/contacts.providerBreakdown": _LECTURE_GET_POST,
    "/api/veridian/decisions.list": _LECTURE_GET_POST,
    "/api/veridian/mxPause.list": _LECTURE_GET_POST,
    "/api/veridian/emailProfiles.overview": _LECTURE_GET_POST,
    "/api/veridian/emailProfiles.usage": _LECTURE_GET_POST,
    "/api/veridian/folders.list": _LECTURE_GET_POST,
    "/api/veridian/messages.engagementByClass": _LECTURE_GET_POST,
    "/api/veridian/messages.replyStats": _LECTURE_GET_POST,
    "/api/veridian/messages.reputationStatus": _LECTURE_GET_POST,
    "/api/veridian/prospection.stats": _LECTURE_GET_POST,
    "/api/veridian/queue.explain": _LECTURE_GET_POST,
    "/api/veridian/reconcile.report": _LECTURE_GET_POST,
    "/api/veridian/templates.deliverabilityScore": _LECTURE_GET_POST,
}


def die(msg, code=1):
    print(f"✗ {msg}", file=sys.stderr)
    sys.exit(code)


# ---------------------------------------------------------------- env parsing
def load_env():
    if not ENV_PATH.exists():
        die(f"Fichier credentials introuvable : {ENV_PATH}")
    creds = {}
    for line in ENV_PATH.read_text().splitlines():
        s = line.strip()
        if not s or s.startswith("#") or "=" not in line:
            continue
        k, _, v = line.partition("=")
        v = v.strip()
        if len(v) >= 2 and v[0] == v[-1] and v[0] in ("'", '"'):
            v = v[1:-1]
        creds[k.strip()] = v
    return creds


def get_key(var, required=True):
    creds = load_env()
    key = creds.get(var)
    if not key and required:
        die(f"Clé absente : {var} introuvable dans {ENV_PATH}.")
    return key


def secret_from_args(args):
    """Resolve a CLI secret without forcing it through argv/process listings."""
    env_var = getattr(args, "password_env", None)
    if env_var:
        return get_key(env_var)
    password = getattr(args, "password", None)
    if password:
        return password
    die("--password-env (recommandé) ou --password est requis.")


# ---------------------------------------------------------------- HTTP core
def _request(url, method, headers, body):
    data = body.encode() if isinstance(body, str) else body
    req = urllib.request.Request(url, data=data, method=method)
    for h, v in headers.items():
        req.add_header(h, v)
    try:
        with urllib.request.urlopen(req, timeout=40) as r:
            raw = r.read().decode()
            return r.status, (json.loads(raw) if raw.strip() else {})
    except urllib.error.HTTPError as e:
        raw = e.read().decode()
        try:
            payload = json.loads(raw)
        except Exception:
            payload = {"error": raw[:500] if raw else f"HTTP {e.code}"}
        return e.code, payload
    except urllib.error.URLError as e:
        die(f"Notifuse injoignable ({url}) : {e.reason}. "
            f"{'Staging est derrière Tailscale/DNS — vérifier la connexion.' if 'staging' in url else ''}")
    except Exception as e:
        die(f"Erreur réseau ({url}) : {e}")


def hmac_headers(secret, raw_body, method="POST", route="/"):
    """Signature Hub v2 (26/11/2026, fiche 46 du dépôt notifuse-veridian) : liée à la méthode, au chemin, à la query et au
    corps, à usage unique côté serveur. La v1 (« ts.corps ») se rejouait sur une autre route ou un autre tenant."""
    ts = str(int(time.time() * 1000))
    path, _, query = route.partition("?")
    digest = hashlib.sha256(raw_body.encode()).hexdigest()
    msg = "\n".join([ts, method.upper(), path, query, digest])
    mac = hmaclib.new(secret.encode(), msg.encode(), hashlib.sha256).hexdigest()
    return {
        "x-veridian-app": "notifuse",
        "x-veridian-timestamp": ts,
        "X-Veridian-Sig-Version": "2",
        "X-Veridian-Hub-Signature": mac,
    }


# ---------------------------------------------------------------------------
# SECRET HMAC PAR ENVIRONNEMENT (correction de la classe « staging signé avec le
# secret prod », 02/11/2026 : NOTIFUSE_HUB_API_SECRET de ~/credentials = prod, le
# staging répondait 401 muet). prod -> ~/credentials. staging -> variable Nomad
# de l'environnement, lue à l'appel (token lecture, rien copié sur disque). Si le
# secret demandé est introuvable : « non abouti » (code 2), JAMAIS de repli prod.
# 25/12/2026 : Nomad est arrêté ; le secret HMAC du staging vit dans le Secret k8s `notifuse-staging-app` (scellé depuis le
# coffre, veridian-cluster/secrets/notifuse-staging), clé HUB_API_SECRET, celle que lit le pod. Lu en mémoire, jamais affiché.
STAGING_HUB_K8S_NAMESPACE = "notifuse-staging"
STAGING_HUB_K8S_SECRET = "notifuse-staging-app"
STAGING_HUB_K8S_KEY = "HUB_API_SECRET"


def _staging_hub_secret():
    import base64
    kubectl = os.environ.get("NOTIFUSE_KUBECTL") or os.path.expanduser("~/.local/opt/k8s/kubectl")
    env = dict(os.environ)
    env.setdefault("KUBECONFIG", os.path.expanduser("~/.kube/veridian.yaml"))
    try:
        r = subprocess.run([kubectl, "-n", STAGING_HUB_K8S_NAMESPACE, "get", "secret", STAGING_HUB_K8S_SECRET,
                            "-o", "jsonpath={.data." + STAGING_HUB_K8S_KEY + "}"],
                           capture_output=True, text=True, timeout=60, env=env)
    except (OSError, subprocess.SubprocessError) as e:
        die(f"secret HMAC staging : lecture k8s impossible ({type(e).__name__}). NON ABOUTI, pas de repli sur le secret prod.", code=2)
    try:
        value = base64.b64decode(r.stdout.strip()).decode().rstrip("\n") if r.returncode == 0 and r.stdout.strip() else ""
    except (ValueError, UnicodeDecodeError):
        value = ""
    if not value:
        die(f"secret HMAC staging introuvable (Secret {STAGING_HUB_K8S_NAMESPACE}/{STAGING_HUB_K8S_SECRET}, clé "
            f"{STAGING_HUB_K8S_KEY}). NON ABOUTI, pas de repli sur le secret prod.", code=2)
    return value


def hub_secret_for_env(env):
    """Secret HMAC Hub de l'environnement demandé. Jamais le secret prod pour staging."""
    if env == "staging":
        return _staging_hub_secret()
    return get_key(HMAC_SECRET_VAR)


def call_hmac(env, method, route, body=None):
    """Tape une route du Hub. CLI utilisateur (mode scopé) : JWT du Hub de la personne, jamais la super-clé.
    Mode admin : signature HMAC (provisionnement, GC, ménage), inchangée tant que la phase 2 n'est pas faite."""
    raw = json.dumps(body) if body is not None else ""
    url = BASES[env] + route
    headers = {"Content-Type": "application/json"}
    if _SCOPED_MODE:
        headers["Authorization"] = f"Bearer {hub_app_jwt(env)}"
    elif env == "prod" and os.environ.get("VERIDIAN_JETON"):
        # Compte de service « opérateur bastion » (VER-283, contrat CLI §6.5) : jeton posé par
        # `hub compte-service run --variable OPERATEUR_BASTION --audience notifuse -- notifuse-admin ...`.
        headers["Authorization"] = f"Bearer {os.environ['VERIDIAN_JETON']}"
    elif env == "prod":
        # 12/12/2026 : le secret HMAC prod a tourné (ancien refusé depuis 11:22, fiche 108 de notifuse-veridian). En prod,
        # plus AUCUN repli sur NOTIFUSE_HUB_API_SECRET : sans jeton du compte de service, arrêt net, jamais l'ancien secret.
        die("prod : compte de service obligatoire. Lancer sous `hub compte-service run --variable OPERATEUR_BASTION "
            "--audience notifuse -- <commande>` (notifuse-admin le fait seul quand `hub` est présent).")
    else:
        headers.update(hmac_headers(hub_secret_for_env(env), raw, method, route))
    return _request(url, method, headers, raw if body is not None else None)


def call_jwt(env, method, route, jwt, body=None, params=None):
    """Tape une route applicative avec un Bearer JWT (api_key ou owner)."""
    url = BASES[env] + route
    if params:
        qs = urllib.parse.urlencode({k: v for k, v in params.items() if v is not None})
        url = f"{url}?{qs}"
    headers = {"Authorization": f"Bearer {jwt}", "Content-Type": "application/json"}
    raw = json.dumps(body) if body is not None else None
    status, payload = _request(url, method, headers, raw)
    if status == 401 and _hub_jwt_forget(jwt):
        # JWT d'app du Hub servi par le cache disque et refusé (révoqué, droits changés) : on en échange UN neuf, une fois.
        headers["Authorization"] = f"Bearer {hub_app_jwt(env)}"
        return _request(url, method, headers, raw)
    origin = _JWT_FROM_DISK.get(jwt)
    if status == 401 and origin:
        # Jeton servi par le cache disque et refuse : expire ou revoque. On l'oublie, on en derive UN neuf, une fois.
        env_, tenant_, email_ = origin
        _jwt_cache_drop(env_, tenant_, email_)
        _OWNER_CACHE.pop((env_, tenant_), None)
        _JWT_FROM_DISK.pop(jwt, None)
        fresh = _owner_jwt_impl(env_, tenant_, email_)
        headers["Authorization"] = f"Bearer {fresh}"
        return _request(url, method, headers, raw)
    return status, payload


def call_anon(env, method, route, body=None, params=None):
    """Tape une route SANS auth (ex workspaces.verifyInvitationToken, détection favicon)."""
    url = BASES[env] + route
    if params:
        qs = urllib.parse.urlencode({k: v for k, v in params.items() if v is not None})
        url = f"{url}?{qs}"
    headers = {"Content-Type": "application/json"}
    raw = json.dumps(body) if body is not None else None
    return _request(url, method, headers, raw)


def health(env):
    try:
        with urllib.request.urlopen(BASES[env] + "/api/health", timeout=15) as r:
            return r.status
    except urllib.error.HTTPError as e:
        return e.code
    except Exception:
        return None


def out(status, payload, ok_codes=(200, 201)):
    print(json.dumps(payload, indent=2, ensure_ascii=False))
    if status not in ok_codes:
        sys.exit(2)


# ---------------------------------------------------------------- owner session
_OWNER_CACHE = {}
DEFAULT_OWNER_EMAIL = os.environ.get("NOTIFUSE_OWNER_EMAIL", "robert.brunon@veridian.site")

# ---------------------------------------------------------------------------
# MODE SCOPÉ (mission Robert 03/10 "CLI admin root + CLI user scopé") : quand
# le point d'entrée `notifuse` (user) tourne, il n'a PAS NOTIFUSE_HUB_API_SECRET
# et ne doit JAMAIS en dépendre. On bascule owner_jwt()/apikey_for() pour
# renvoyer DIRECTEMENT la clé API scopée fournie par le client comme Bearer —
# le serveur fait le reste : si la route est VRAIMENT owner-only ou cross-
# workspace, il répond 401/403 (c'est la preuve attendue, pas un bug du CLI).
# `notifuse-admin` (mode="admin") ne touche jamais à ce chemin : il garde le
# comportement HISTORIQUE (HMAC → owner JWT auto-dérivé via auto-login).
_SCOPED_MODE = False
_SCOPED_JWT = None
_SCOPED_OPERATOR_WARNED = False


def _scoped_jwt_or_fallback(env, tenant_id, want_owner):
    """CLI utilisateur : clé scopée explicite si fournie, sinon le JWT du Hub de la personne (fiche 110).
    Jamais la super-clé, jamais d'emprunt, jamais de repli opérateur. Sans jeton : arrêt net (hub_subject)."""
    if _SCOPED_JWT:
        return _SCOPED_JWT
    return hub_app_jwt(env)


# ---------------------------------------------------------------- cache disque du JWT propriétaire
# 10/11/2026 : chaque process CLI refaisait provision_idempotent -> auto_login -> JWT (cache en MÉMOIRE seulement) :
# un rapport enchainant ~26 commandes sur un espace = ~26 provisions HMAC, autant de codes de connexion generes
# pour le proprietaire (quota magic-code epuise, connexion du client bloquee). Un fichier 0600 par (env, espace,
# proprietaire) sous un dossier 0700 HORS depot garde le JWT jusqu'a son expiration moins une marge (et 30 min au
# plus : le jeton d'un client ne reste pas des heures sur disque). Invalide sur 401, avec UNE relance.
_JWT_CACHE_MARGIN_S = 300
_JWT_CACHE_MAX_S = 1800
_JWT_FROM_DISK = {}  # token -> (env, tenant_id, email) : jetons servis par le cache, pour l'invalider sur 401


def _jwt_cache_dir():
    base = os.environ.get("NOTIFUSE_CLI_CACHE_DIR") or os.path.join(os.path.expanduser("~"), ".cache", "notifuse-cli")
    os.makedirs(base, mode=0o700, exist_ok=True)
    try:
        os.chmod(base, 0o700)
    except OSError:
        pass
    return base


def _jwt_cache_path(env, tenant_id, email):
    import hashlib
    h = hashlib.sha256(f"{env}|{tenant_id}|{(email or '').lower()}".encode()).hexdigest()[:24]
    return os.path.join(_jwt_cache_dir(), f"owner-{env}-{h}.json")


def _jwt_exp(jwt):
    """Claim exp (secondes epoch) d'un JWT, sans verification de signature ; None si illisible."""
    try:
        import base64
        payload = jwt.split(".")[1]
        payload += "=" * (-len(payload) % 4)
        return int(json.loads(base64.urlsafe_b64decode(payload)).get("exp"))
    except Exception:
        return None


def _jwt_cache_get(env, tenant_id, email):
    if os.environ.get("NOTIFUSE_NO_JWT_CACHE") == "1":
        return None
    try:
        with open(_jwt_cache_path(env, tenant_id, email)) as f:
            d = json.load(f)
        tok, valid_until = d.get("jwt"), float(d.get("valid_until", 0))
    except Exception:
        return None
    if not tok or time.time() >= valid_until:
        return None
    _JWT_FROM_DISK[tok] = (env, tenant_id, email)
    return tok


def _jwt_cache_put(env, tenant_id, email, jwt):
    if os.environ.get("NOTIFUSE_NO_JWT_CACHE") == "1":
        return
    exp = _jwt_exp(jwt)
    if exp is None:
        return  # sans date d'expiration lisible : on ne cache pas
    valid_until = min(exp - _JWT_CACHE_MARGIN_S, time.time() + _JWT_CACHE_MAX_S)
    if valid_until <= time.time():
        return
    path = _jwt_cache_path(env, tenant_id, email)
    tmp = path + ".tmp"
    try:
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w") as f:
            json.dump({"jwt": jwt, "valid_until": valid_until}, f)
        os.replace(tmp, path)
    except OSError:
        pass  # le cache est un confort : jamais une cause d'echec


def _jwt_cache_drop(env, tenant_id, email):
    try:
        os.unlink(_jwt_cache_path(env, tenant_id, email))
    except OSError:
        pass


def require_existing_workspace(env, tenant_id):
    """Refuse un espace inconnu AVANT la provision qui sert à obtenir un jeton : cette provision le CRÉERAIT (24/11/2026 : une
    simple lecture sur un nom mal tapé ouvrait un espace). Créer reste un geste explicite : `provision`."""
    st, p = call_hmac(env, "GET", f"/api/tenants/{urllib.parse.quote(tenant_id, safe='')}/status")
    if st == 404:
        die(f"espace '{tenant_id}' inconnu sur {env} : rien n'a été créé. Pour le créer : notifuse-admin provision.", code=2)
    if st != 200:
        die(f"existence de l'espace '{tenant_id}' non vérifiée (HTTP {st}) : {p}. Rien n'a été tenté.", code=2)


# ---------------------------------------------------------------- jeton d'accès du Hub (fiche 110, contrat CLI 11/12)
# Ordre de Robert (11/12) : tout accès passe par l'OAuth du Hub. La personne se connecte par `veridian login`
# (cache ~/.config/veridian/credentials.json, mode 600, contrat §7.1). Le JWT d'app (audience notifuse, RFC 8693, §7.2)
# est celui de CETTE personne : le serveur applique ses droits réels. Prioritaire dès qu'un jeton existe.
HUB_CREDENTIALS_FILE_DEFAULT = os.path.join(os.path.expanduser("~"), ".config", "veridian", "credentials.json")
HUB_APP_AUDIENCE = "notifuse"
HUB_CLIENT_ID_DEFAULT = "veridian-cli"
HUB_BASE_DEFAULT = "https://app.veridian.site"
_HUB_APP_JWT = {}  # jeton d'app du process : audience -> (jwt, expiration epoch)


def _hub_credentials():
    """Cache de `veridian login` (contrat §7.1). None si absent. Refus si le fichier n'est pas en mode 600."""
    path = os.environ.get("VERIDIAN_CREDENTIALS_FILE") or HUB_CREDENTIALS_FILE_DEFAULT
    try:
        st = os.stat(path)
    except FileNotFoundError:
        return None
    if st.st_mode & 0o077:
        die(f"{path} est lisible par d'autres que son propriétaire (mode {oct(st.st_mode & 0o777)}) : chmod 600, ou `veridian login`.", code=2)
    try:
        with open(path, encoding="utf-8") as f:
            return json.load(f)
    except (OSError, ValueError):
        die(f"cache de `veridian login` illisible : {path} (relancer `veridian login`).", code=2)


def hub_token_present():
    """Un jeton de la personne existe-t-il (VERIDIAN_HUB_TOKEN ou cache de `veridian login`) ?"""
    if os.environ.get("VERIDIAN_HUB_TOKEN", "").strip():
        return True
    cred = _hub_credentials()
    return bool(cred and cred.get("access_token"))


def _iso_passed(stamp, marge=0):
    try:
        when = datetime.fromisoformat(str(stamp).replace("Z", "+00:00"))
    except ValueError:
        return False
    if when.tzinfo is None:
        when = when.replace(tzinfo=timezone.utc)
    return when.timestamp() - marge < time.time()


def hub_subject():
    """Jeton SUJET de la personne (mcpt_ opaque), client_id et base du Hub. VERIDIAN_HUB_TOKEN d'abord, sinon le cache
    de `veridian login`. Absent : arrêt net, jamais de repli sur la super-clé."""
    cred = _hub_credentials() or {}
    base = os.environ.get("VERIDIAN_HUB_URL") or cred.get("hub") or HUB_BASE_DEFAULT
    tok = os.environ.get("VERIDIAN_HUB_TOKEN", "").strip()
    if tok:
        return tok, os.environ.get("VERIDIAN_HUB_CLIENT_ID", HUB_CLIENT_ID_DEFAULT), base
    if not cred.get("access_token"):
        die("aucune connexion au Hub : lancer `veridian login` (ou VERIDIAN_HUB_TOKEN). La super-clé n'est jamais utilisée ici.", code=2)
    if cred.get("access_expires_at") and _iso_passed(cred["access_expires_at"], marge=60):
        # 14/12 : le jeton d'accès vit 12 h ; s'arrêter là obligeait Robert à recliquer `veridian login` chaque jour alors
        # que le cache porte un refresh_token. On le renouvelle comme `veridian` (rotation : le neuf remplace l'ancien).
        cred = _hub_refresh(cred, base)
    return cred["access_token"], cred.get("client_id") or HUB_CLIENT_ID_DEFAULT, base


def _hub_refresh(cred, base):
    """Renouvelle le jeton de la personne par son refresh_token, sous verrou (un seul process fait tourner le jeton, les
    autres relisent le cache). Refus : arrêt net avec la raison, `veridian login` n'est demandé que si la session est finie."""
    path = os.environ.get("VERIDIAN_CREDENTIALS_FILE") or HUB_CREDENTIALS_FILE_DEFAULT
    if not cred.get("refresh_token"):
        die("jeton du Hub expiré et aucun refresh_token : relancer `veridian login`.", code=2)
    import fcntl
    with open(path + ".lock", "a") as verrou:
        try:
            os.chmod(path + ".lock", 0o600)
        except OSError:
            pass
        fcntl.flock(verrou, fcntl.LOCK_EX)
        frais = _hub_credentials() or {}
        if frais.get("access_token") and not _iso_passed(frais.get("access_expires_at") or "2999-01-01", marge=60):
            return frais  # un autre process vient de le renouveler
        cred = frais or cred
        form = urllib.parse.urlencode({"grant_type": "refresh_token", "refresh_token": cred["refresh_token"],
                                       "client_id": cred.get("client_id") or HUB_CLIENT_ID_DEFAULT}).encode()
        req = urllib.request.Request(base.rstrip("/") + "/api/oauth/token", data=form, method="POST",
                                     headers={"Content-Type": "application/x-www-form-urlencoded"})
        try:
            with urllib.request.urlopen(req, timeout=20) as r:
                data = json.loads(r.read().decode())
        except urllib.error.HTTPError as e:
            corps = (e.read() or b"").decode(errors="replace")[:300]
            if e.code in (400, 401) and ("invalid_grant" in corps or e.code == 401):
                die(f"session du Hub terminée (refresh refusé, HTTP {e.code}) : relancer `veridian login`.", code=2)
            die(f"renouvellement du jeton refusé par le Hub (HTTP {e.code}) : {corps.strip()}.", code=2)
        except Exception as e:
            die(f"Hub injoignable pour renouveler le jeton : {e}", code=2)
        if not isinstance(data, dict) or not data.get("access_token"):
            die("réponse du Hub sans access_token (refresh).", code=2)
        neuf = dict(cred)
        neuf.update({
            "access_token": data["access_token"],
            "refresh_token": data.get("refresh_token") or cred["refresh_token"],
            "access_expires_at": datetime.fromtimestamp(time.time() + float(data.get("expires_in") or 3600),
                                                        timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.000Z"),
        })
        if data.get("scope"):
            neuf["scope"] = data["scope"]
        tmp = path + ".tmp"
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w") as f:
            json.dump(neuf, f, indent=2)
            f.write("\n")
        os.replace(tmp, path)
        return neuf


def hub_app_jwt(env=None):
    """JWT d'app du Hub pour cette personne (RFC 8693, audience notifuse, contrat CLI §7.2), gardé en mémoire du process
    jusqu'à peu avant son expiration. Un refus du Hub est dit tel quel : aucun repli."""
    cached = _HUB_APP_JWT.get(HUB_APP_AUDIENCE)
    if cached and cached[1] - time.time() > 60:
        return cached[0]
    subject, client_id, base = hub_subject()
    # 13/12 : chaque process refaisait l'échange ; un lot de commandes enchaînées a pris 5 refus 429 (rate_limited) du Hub.
    # Le JWT d'app part sur disque (0600, clé = empreinte du jeton sujet : une autre personne ou un nouveau login en dérive
    # un autre), les process concurrents s'attendent sur un verrou et relisent le cache avant d'échanger.
    # 25/12 : le Hub limite /api/oauth/token à 60 appels par minute et par IP, pour TOUT le bastion (sessions, autres CLI).
    # Le jeton se renouvelle en avance (_HUB_JWT_RENEW_MARGIN_S avant sa fin) ; si le Hub répond 429 à ce moment, le jeton
    # encore valide sert, sans attente. Une passe d'`acquisition status` n'échoue plus sur une rafale qui n'est pas la sienne.
    key = _hub_jwt_cache_key(subject, client_id, base)
    tok = _hub_jwt_disk_get(key)
    if tok:
        return tok
    lock = _hub_jwt_lock(key)
    try:
        tok = _hub_jwt_disk_get(key)
        if tok:
            return tok
        encore = _hub_jwt_disk_get(key, encore_valide=True)
        try:
            tok, ttl = _hub_exchange(subject, client_id, base, sans_attente=bool(encore))
        except _HubLimite as e:
            if encore:
                _hub_jwt_disk_snooze(key, 60)  # les autres process ne réessaient pas pendant la fenêtre du Hub
                return encore
            _hub_exchange_refus(e.erreur)
        _HUB_APP_JWT[HUB_APP_AUDIENCE] = (tok, time.time() + ttl)
        _hub_jwt_disk_put(key, tok, ttl)
        return tok
    finally:
        if lock is not None:
            lock.close()


class _HubLimite(Exception):
    """Le Hub a répondu 429 à l'échange, essais épuisés (ou aucun essai : un jeton encore valide attend)."""

    def __init__(self, erreur):
        super().__init__("rate_limited")
        self.erreur = erreur


def _hub_jwt_cache_key(subject, client_id, base):
    import hashlib
    return hashlib.sha256(f"{base}|{client_id}|{HUB_APP_AUDIENCE}|{subject}".encode()).hexdigest()[:24]


def _hub_jwt_path(key):
    return os.path.join(_jwt_cache_dir(), f"hub-app-{key}.json")


def _hub_jwt_lock(key):
    """Verrou exclusif entre process (fcntl) ; None si impossible : le cache reste un confort, jamais une cause d'échec."""
    if os.environ.get("NOTIFUSE_NO_JWT_CACHE") == "1":
        return None
    try:
        import fcntl
        f = open(_hub_jwt_path(key) + ".lock", "a")
        os.chmod(_hub_jwt_path(key) + ".lock", 0o600)
        fcntl.flock(f, fcntl.LOCK_EX)
        return f
    except OSError:
        return None


def _hub_jwt_disk_get(key, encore_valide=False):
    """Jeton du cache disque. Par défaut seulement avant sa date de renouvellement ; encore_valide=True : jusqu'à sa fin
    (repli quand le Hub limite l'échange)."""
    if os.environ.get("NOTIFUSE_NO_JWT_CACHE") == "1":
        return None
    try:
        with open(_hub_jwt_path(key)) as f:
            d = json.load(f)
        tok, valid_until = d.get("jwt"), float(d.get("valid_until", 0))
        renew_after = float(d.get("renew_after") or valid_until - _HUB_JWT_RENEW_MARGIN_S)
    except Exception:
        return None
    if not tok or time.time() >= (valid_until if encore_valide else renew_after):
        return None
    _HUB_APP_JWT[HUB_APP_AUDIENCE] = (tok, valid_until + 60)
    _HUB_JWT_FROM_DISK[tok] = key
    return tok


def _hub_jwt_disk_put(key, tok, ttl):
    if os.environ.get("NOTIFUSE_NO_JWT_CACHE") == "1":
        return
    exp = _jwt_exp(tok)
    valid_until = min(time.time() + ttl, exp if exp else time.time() + ttl) - 60
    valid_until = min(valid_until, time.time() + _JWT_CACHE_MAX_S)
    if valid_until <= time.time():
        return
    path = _hub_jwt_path(key)
    tmp = path + ".tmp"
    try:
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w") as f:
            json.dump({"jwt": tok, "valid_until": valid_until,
                       "renew_after": max(time.time(), valid_until - _HUB_JWT_RENEW_MARGIN_S)}, f)
        os.replace(tmp, path)
    except OSError:
        pass


def _hub_jwt_disk_snooze(key, secondes):
    """Repousse le renouvellement (sans dépasser la fin du jeton) : le Hub vient de limiter l'échange."""
    path = _hub_jwt_path(key)
    try:
        with open(path) as f:
            d = json.load(f)
        d["renew_after"] = min(float(d.get("valid_until", 0)), time.time() + secondes)
        tmp = path + ".tmp"
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w") as f:
            json.dump(d, f)
        os.replace(tmp, path)
    except (OSError, ValueError):
        pass


def _hub_jwt_forget(tok):
    """Le serveur a refusé un JWT d'app servi par le cache : on l'oublie (mémoire et disque). True s'il venait du disque."""
    key = _HUB_JWT_FROM_DISK.pop(tok, None)
    cached = _HUB_APP_JWT.get(HUB_APP_AUDIENCE)
    if cached and cached[0] == tok:
        _HUB_APP_JWT.pop(HUB_APP_AUDIENCE, None)
    if key is None:
        return False
    try:
        os.unlink(_hub_jwt_path(key))
    except OSError:
        pass
    return True


_HUB_JWT_FROM_DISK = {}  # jwt -> clé du cache : jetons d'app servis par le disque, à oublier sur 401
# Secondes d'attente entre deux essais quand le Hub répond 429. Sa fenêtre est d'une minute (60 appels par IP) : les
# essais la couvrent (25/12 ; 2, 5, 12 s ne la couvraient pas).
_HUB_429_WAITS = (2, 5, 12, 20, 30)
_HUB_JWT_RENEW_MARGIN_S = 300  # le jeton d'app (15 min) se renouvelle 5 min avant sa fin


def _hub_exchange(subject, client_id, base, sans_attente=False):
    """Échange RFC 8693 : (jwt, durée de vie en secondes). Un 429 du Hub est réessayé (Retry-After respecté, borné) ;
    sans_attente=True (un jeton encore valide existe) : aucun essai de plus, _HubLimite tout de suite."""
    form = urllib.parse.urlencode({
        "grant_type": "urn:ietf:params:oauth:grant-type:token-exchange",
        "subject_token": subject,
        "subject_token_type": "urn:ietf:params:oauth:token-type:access_token",
        "audience": HUB_APP_AUDIENCE,
        "client_id": client_id,
    }).encode()
    attente = [] if sans_attente else list(_HUB_429_WAITS)
    while True:
        req = urllib.request.Request(base.rstrip("/") + "/api/oauth/token", data=form, method="POST",
                                     headers={"Content-Type": "application/x-www-form-urlencoded"})
        try:
            with urllib.request.urlopen(req, timeout=20) as r:
                data = json.loads(r.read().decode())
            break
        except urllib.error.HTTPError as e:
            if e.code == 429 and attente:
                pause = attente.pop(0)
                try:
                    pause = min(max(float((e.headers or {}).get("Retry-After") or pause), 1), 60)
                except (TypeError, ValueError):
                    pass
                time.sleep(pause)
                continue
            if e.code == 429:
                raise _HubLimite(e)
            _hub_exchange_refus(e)
        except Exception as e:
            die(f"Hub injoignable pour l'échange de jeton : {e}", code=2)
    tok = data.get("access_token") if isinstance(data, dict) else None
    if not tok:
        die("réponse du Hub sans access_token (échange RFC 8693).", code=2)
    return tok, float(data.get("expires_in") or 900)


def _hub_exchange_refus(e):
    """Dit la vraie raison d'un refus d'échange, jamais un « relancer veridian login » par défaut."""
    # La vraie raison, jamais un « relancer veridian login » par défaut (13/12 : la personne était connectée, Cloudflare bloquait).
    corps = (e.read() or b"").decode(errors="replace")[:300]
    try:
        raison = json.loads(corps).get("error_description") or json.loads(corps).get("error") or corps
    except ValueError:
        raison = corps
    if "error code: 10" in corps:
        die(f"échange bloqué par Cloudflare avant le Hub (HTTP {e.code}, {corps.strip()}) : en-tête User-Agent refusé.", code=2)
    conseil = " ; relancer `veridian login`" if e.code == 401 or "invalid_grant" in corps else ""
    die(f"échange de jeton refusé par le Hub (HTTP {e.code}) : {raison.strip()}{conseil}.", code=2)


def owner_jwt(env, tenant_id, email=DEFAULT_OWNER_EMAIL):
    """JWT pour une route owner-only. En mode scopé (CLI `notifuse`), renvoie
    la clé API du client (ou refuse/opère en fallback, cf _scoped_jwt_or_fallback) —
    jamais le secret Hub. En mode admin (défaut), comportement historique."""
    if _SCOPED_MODE:
        return _scoped_jwt_or_fallback(env, tenant_id, want_owner=True)
    return _owner_jwt_impl(env, tenant_id, email)


def _owner_jwt_impl(env, tenant_id, email=DEFAULT_OWNER_EMAIL):
    """Jeton de la personne (JWT d'app du Hub), avec SES droits. Plus d'emprunt d'un propriétaire (fiche 108, phase 2)."""
    if hub_token_present():
        return hub_app_jwt(env)
    die("aucun jeton du Hub : l'emprunt d'un propriétaire est retiré (fiche 108). "
        "Connectez-vous (veridian login) pour agir avec VOS droits, ou entrez chez le client par hub open.", code=2)


def apikey_for(env, tenant_id):
    """JWT pour une route applicative non-owner. En mode scopé, la clé du
    client (ou fallback opérateur) ; en mode admin, comportement historique."""
    if _SCOPED_MODE:
        return _scoped_jwt_or_fallback(env, tenant_id, want_owner=False)
    return _apikey_for_impl(env, tenant_id)


def _apikey_for_impl(env, tenant_id):
    """Priorité : NOTIFUSE_API_KEY (machine, fournie) → JWT owner (cache disque, sinon dérivé du propriétaire du Hub ;
    l'owner a tous les droits). Plus de provision : l'api_key d'un espace existant n'a jamais été rendue de toute façon."""
    k = get_key(APIKEY_VAR, required=False)
    if k:
        return k
    return _owner_jwt_impl(env, tenant_id, DEFAULT_OWNER_EMAIL)


def _workspace_get(env, ws, jwt):
    """GET /api/workspaces.get. Un refus (clé d'un autre workspace) ou une erreur serveur est DIT, jamais lu
    comme « workspace sans intégration » : une liste vide issue d'un 403 est un faux résultat (fiche 79)."""
    code, wsd = call_jwt(env, "GET", "/api/workspaces.get", jwt, params={"id": ws})
    if code != 200 or not isinstance(wsd, dict):
        detail = wsd.get("error") if isinstance(wsd, dict) else wsd
        die(f"workspaces.get {ws} refusé ou en échec (HTTP {code}) : {detail}", code=2)
    return wsd


def jwt_for_route(env, resource_verb, workspace, prefer_owner=False):
    """Choisit le bon JWT pour une route applicative selon OWNER_ONLY."""
    if prefer_owner or resource_verb in OWNER_ONLY:
        return owner_jwt(env, workspace)
    return apikey_for(env, workspace)


# ---------------------------------------------------------------- generic app call
def app_call(env, resource_verb, workspace, body=None, params=None,
             method=None, prefer_owner=False):
    """Tape /api/<resource.verb> en choisissant méthode + auth automatiquement."""
    route = f"/api/{resource_verb}"
    is_get = method == "GET" or (method is None and resource_verb in GET_VERBS)
    jwt = jwt_for_route(env, resource_verb, workspace, prefer_owner)
    if is_get:
        q = dict(params or {})
        q.setdefault("workspace_id", workspace)
        return call_jwt(env, "GET", route, jwt, params=q)
    b = dict(body or {})
    b.setdefault("workspace_id", workspace)
    return call_jwt(env, "POST", route, jwt, body=b)


# ================================================================ COMMANDS
def _dns_txt(name):
    """Enregistrements TXT, via l'outil systeme pour ne dependre d'aucun paquet."""
    import subprocess
    try:
        r = subprocess.run(["dig", "+short", "TXT", name], capture_output=True, text=True, timeout=12)
        return [l.strip().strip('"') for l in r.stdout.splitlines() if l.strip()]
    except Exception:
        return []


def _dns_one(name, typ):
    import subprocess
    try:
        r = subprocess.run(["dig", "+short", typ, name], capture_output=True, text=True, timeout=12)
        return [l.strip().rstrip(".") for l in r.stdout.splitlines() if l.strip()]
    except Exception:
        return []


def _reverse(ip):
    """Reverse vu par plusieurs resolveurs.

    Un seul resolveur ment pendant la propagation : juste apres un changement,
    Google peut servir l'ancien nom quand Cloudflare sert deja le nouveau. Crier
    a la regression sur un cache perime apprend a ignorer l'outil, donc on
    interroge plusieurs sources et on signale la divergence pour ce qu'elle est.
    """
    import subprocess
    seen = []
    for resolver in ("@1.1.1.1", "@8.8.8.8", ""):
        cmd = ["dig", "+short", "-x", ip] + ([resolver] if resolver else [])
        try:
            r = subprocess.run(cmd, capture_output=True, text=True, timeout=12)
            v = r.stdout.strip().rstrip(".")
            if v:
                seen.append(v)
        except Exception:
            continue
    if not seen:
        return None
    # On retient la valeur majoritaire ; en cas d'egalite, la premiere vue.
    best = max(set(seen), key=seen.count)
    if len(set(seen)) > 1:
        return best + "  (propagation en cours, resolveurs divergents)"
    return best


def _shingles(text, size=4):
    import re
    t = re.sub(r"<[^>]+>", " ", text or "")
    t = re.sub(r"&[a-z]+;", " ", t)
    t = re.sub(r"[^\w\s'-]", " ", t)
    words = re.sub(r"\s+", " ", t).strip().lower().split()
    if len(words) < size:
        return {" ".join(words)} if words else set()
    return {" ".join(words[i:i + size]) for i in range(len(words) - size + 1)}


def _overlap(a, b):
    sa, sb = _shingles(a), _shingles(b)
    if not sa or not sb:
        return 0.0
    return 100.0 * len(sa & sb) / len(sa | sb)


def _overlap_severity(value):
    """Ignore shared scaffolding that is normal in short plain-text emails."""
    if value >= 80:
        return "blocking"
    if value >= 70:
        return "warning"
    return None


def _smtp_integrations(wobj):
    """Return SMTP integrations only; IMAP reply collectors are not senders."""
    return [
        integration for integration in (wobj.get("integrations") or [])
        if (((integration.get("email_provider") or {}).get("smtp") or {}).get("host"))
    ]


def _active_campaign_integrations(wobj):
    """Return the provider that Notifuse actually uses for marketing sends.

    A workspace can retain historical SMTP profiles. Counting all of them made
    campaign:audit advertise fictitious capacity and inspect dormant IPs.
    """
    configured = _smtp_integrations(wobj)
    settings = wobj.get("settings") or {}
    active_id = settings.get("marketing_email_provider_id") or wobj.get("marketing_email_provider_id")
    if not active_id:
        return []
    return [integration for integration in configured if integration.get("id") == active_id]


def _integration_daily_cap(integration):
    ep = integration.get("email_provider") or {}
    caps = ep.get("veridian_provider_class_daily_cap") or {}
    provider_total = sum(v for v in caps.values() if isinstance(v, (int, float)) and v > 0)
    profile_cap = ep.get("veridian_profile_daily_cap")
    if isinstance(profile_cap, (int, float)) and profile_cap > 0:
        return min(provider_total, profile_cap) if provider_total else profile_cap
    return provider_total


# Domaines dont la signature DKIM est faite par le fournisseur lui-meme avec un selecteur qui tourne (mesure du 27/10/2026 :
# un mail sorti du SMTP Gmail portait dkim=pass header.i=@gmail.com header.s=20251104, alors que `mail._domainkey.gmail.com`
# n'existe pas). Sonder le seul selecteur `mail` rendait un faux « sans cle DKIM » BLOQUANT sur tout profil Gmail.
_DKIM_SIGNE_PAR_LE_FOURNISSEUR = {"gmail.com", "googlemail.com"}


def _dkim_publie(domaine):
    """Cles DKIM trouvees pour un domaine d'envoi ; pour Gmail, la signature est celle de Google (non sondable)."""
    cles = _dns_txt(f"mail._domainkey.{domaine}")
    if not cles and domaine.lower() in _DKIM_SIGNE_PAR_LE_FOURNISSEUR:
        return ["signe par le fournisseur (d=" + domaine.lower() + ")"]
    return cles


def audit_exit_code(blocking, incomplete):
    """Contrat 0 / 1 / 2 : 0 = GO (avec ou sans réserve), 1 = NO-GO (bloquant), 2 = NON ABOUTI (un contrôle n'a pas pu tourner)."""
    return 1 if blocking else (2 if incomplete else 0)


AUDIT_NO_REPLY_MIN_SENT = 100  # envois d'avant aujourd'hui (7 j) à partir desquels « zéro réponse » devient suspect


def _audit_window_fix(ws, pid):
    return ("notifuse integrations:update %s --id %s --settings "
            "'{\"veridian_sending_window\":{\"days\":[1,2,3,4,5],\"start_hour\":9,\"end_hour\":18,\"timezone\":\"Europe/Paris\"}}'" % (ws, pid))


def audit_rotation_checks(ws, wobj, overview, reply_stats):
    """Contrôles des profils en rotation (fonction pure, testée). Rend (blocking, warnings, notes, incomplete).

    Chaque ligne dit quoi corriger et avec quelle commande. Leçon du 03/11/2026 : un profil en rotation SANS fenêtre
    d'envoi, sans jitter ni anti-hash a envoyé 150 mails par nuit pendant 2 jours, et l'audit rendait GO. Trou du
    05/11/2026 : 700 envois, 0 réponse détectée, aucune boîte ne lisait les réponses.
    overview = JSON de emailProfiles.overview (None = illisible), reply_stats = JSON de messages.replyStats (None = illisible).
    """
    blocking, warnings, notes, incomplete = [], [], [], []
    if not isinstance(overview, dict):
        incomplete.append("profils en rotation NON CONTRÔLÉS : emailProfiles.overview illisible (fenêtre, jitter, anti-hash, IMAP et "
                          "copies de réponses non vérifiés). Relance l'audit, ou lance `notifuse profiles:overview %s`" % ws)
        return blocking, warnings, notes, incomplete
    settings = (wobj or {}).get("settings") or {}
    blobs = {i.get("id"): (i.get("email_provider") or i.get("provider") or {}) for i in ((wobj or {}).get("integrations") or [])}
    rotation = [p for p in (overview.get("profiles") or [])
                if p.get("usage") == "commercial" and p.get("in_rotation") and not p.get("paused")]
    inboxes_global = overview.get("global_inboxes") or []
    any_inbox = bool(inboxes_global) or any(p.get("return_inbox") for p in (overview.get("profiles") or []))
    if not rotation:
        notes.append("aucun profil commercial en rotation : rien n'envoie, les contrôles de cadence ne s'appliquent pas")
    sent_before_today = 0
    for p in rotation:
        pid, name = p.get("integration_id"), p.get("name") or p.get("integration_id")
        prov = blobs.get(pid, {})
        pl = p.get("plan") or {}
        # 1. fenêtre d'envoi : BLOQUANT
        win = pl.get("window")
        configured = bool(win.get("configured")) if isinstance(win, dict) else bool(prov.get("veridian_sending_window") or settings.get("veridian_sending_window"))
        if not configured:
            blocking.append(f"profil {name} en rotation SANS fenêtre d'envoi : il enverra 24 h sur 24, nuits et week-ends compris "
                            f"(c'est ce qui a envoyé 150 mails par nuit le 03/11). Corriger : {_audit_window_fix(ws, pid)}")
        # 2. jitter : ATTENTION
        jit = prov.get("veridian_jitter_pct")
        if jit is None:
            jit = settings.get("veridian_jitter_pct")
        has_rates = bool(prov.get("veridian_provider_class_rates") or settings.get("veridian_provider_class_rates"))
        if jit is not None and float(jit) <= 0:
            warnings.append(f"profil {name} : jitter désactivé (0) : cadence métronomique, signature de machine. "
                            f"Corriger : notifuse integrations:update {ws} --id {pid} --settings '{{\"veridian_jitter_pct\":0.3}}'")
        elif jit is None and not has_rates:
            warnings.append(f"profil {name} : aucun jitter posé et aucun débit par classe (le défaut 0,30 ne s'applique que derrière la porte de débit) : "
                            f"cadence métronomique. Corriger : notifuse integrations:update {ws} --id {pid} --settings '{{\"veridian_jitter_pct\":0.3}}'")
        elif jit is None:
            notes.append(f"profil {name} : jitter non posé, défaut 0,30 appliqué par la porte de débit")
        # 3. anti-hash : ATTENTION
        ah = prov.get("veridian_anti_hash_enabled")
        if ah is None:
            ah = settings.get("veridian_anti_hash_enabled")
        if ah is False:
            warnings.append(f"profil {name} : anti-hash désactivé : deux mails au rendu identique peuvent partir vers un même fournisseur. "
                            f"Corriger : notifuse integrations:update {ws} --id {pid} --settings '{{\"veridian_anti_hash_enabled\":true}}'")
        # 4. IMAP de retour : ATTENTION si plus rien ne lit les réponses
        if not p.get("return_inbox"):
            if not inboxes_global:
                warnings.append(f"profil {name} : aucune boîte IMAP de retour liée (et aucune boîte globale) : les réponses des prospects ne sont lues par personne. "
                                f"Corriger : notifuse profiles:link-imap {ws} --id {pid} --imap <id de l'intégration IMAP> (liste : notifuse integrations:list {ws})")
            else:
                notes.append(f"profil {name} : pas de boîte IMAP liée, les retours passent par la boîte globale du workspace")
        # 5. copies de réponses redirigées en souffrance
        rf = p.get("reply_forward")
        if p.get("reply_forward_to") and not rf:
            notes.append(f"profil {name} : redirection configurée mais suivi absent de l'overview (serveur plus ancien ?)")
        if rf and rf.get("stats_known"):
            age = int(rf.get("oldest_unsent_age_seconds") or 0)
            if int(rf.get("waiting") or 0) > 0 and age >= REPLY_FORWARD_STALE_SECONDS:
                warnings.append(f"profil {name} : {rf.get('waiting')} copie(s) de réponse non envoyée(s) depuis {_fmt_age(age)} "
                                f"(classe dominante {rf.get('dominant_error_class') or 'aucune : reportées par le plafond'}). "
                                f"Corriger : notifuse profiles:overview {ws} pour le détail ; auth = mot de passe SMTP à refaire (integrations:create-smtp), "
                                f"reportées = relever le plafond (integrations:cold {ws} --id {pid} --reply-forward-daily-cap N)")
            if int(rf.get("failed_7d") or 0) > 0:
                warnings.append(f"profil {name} : {rf.get('failed_7d')} copie(s) de réponse ABANDONNÉE(S) sur 7 j (classe {rf.get('dominant_error_class') or 'inconnue'}) : "
                                f"le client n'a pas reçu ces réponses, à lui transmettre à la main. Détail : notifuse profiles:overview {ws}")
        elif rf and not rf.get("stats_known"):
            incomplete.append(f"profil {name} : suivi des copies de réponses illisible (journal non lu) : non contrôlé")
        for c in pl.get("classes") or []:
            sent_before_today += max(0, int(c.get("sent_7d") or 0) - int(c.get("sent_today") or 0))
    # 6. le trou du 05/11 : on envoie, personne ne lit les réponses, zéro réponse humaine détectée
    if rotation:
        if not isinstance(reply_stats, dict):
            incomplete.append("zéro réponse : contrôle NON ABOUTI (messages.replyStats illisible)")
        elif sent_before_today >= AUDIT_NO_REPLY_MIN_SENT and int(reply_stats.get("replied_human") or 0) == 0 and not any_inbox:
            warnings.append(f"la campagne envoie depuis plus d'un jour ({sent_before_today} envois sur 7 j avant aujourd'hui) avec 0 réponse humaine détectée "
                            f"ET aucune boîte de réponses liée au workspace : les réponses partent dans le vide (trou du 05/11). "
                            f"Corriger : notifuse integrations:create-imap {ws} puis notifuse profiles:link-imap {ws} --id <profil> --imap <id>")
        elif sent_before_today >= AUDIT_NO_REPLY_MIN_SENT and int(reply_stats.get("replied_human") or 0) == 0:
            notes.append(f"0 réponse humaine sur 7 j pour {sent_before_today} envois : une boîte est liée, mais vérifie qu'elle reçoit bien (notifuse mail:boxes)")
    return blocking, warnings, notes, incomplete


def cmd_campaign_audit(a):
    """Verdict AVANT envoi : est-ce qu'on peut lancer sans se cramer ?

    Chaque controle repond a une question qu'on paierait cher a decouvrir apres
    coup. Un point BLOQUANT signifie qu'envoyer degradera durablement la
    reputation d'un domaine — ce qui se repare en semaines, pas en heures.
    """
    ws = a.workspace
    blocking, warnings, notes = [], [], []
    P = lambda s: print(s, file=sys.stderr)

    P(f"╔══ AUDIT CAMPAGNE — workspace {ws} ══╗")

    # ---- 1. Emetteurs : domaines, IP, authentification ----
    # Le detail complet des providers (senders, plafonds, pixel) vit dans le
    # workspace ; la route de liste renvoie des senders a null. Se fier a la
    # liste ferait conclure "aucun expediteur" sur un workspace bien configure,
    # et un faux NO-GO ferait ignorer l'outil aussi surement qu'un faux GO.
    jwt = owner_jwt(a.env, ws)
    wsd = _workspace_get(a.env, ws, jwt)
    wobj = (wsd or {}).get("workspace", wsd) or {}
    configured_integrations = _smtp_integrations(wobj)
    integrations = _active_campaign_integrations(wobj)
    settings = wobj.get("settings") or {}
    active_provider_id = settings.get("marketing_email_provider_id") or wobj.get("marketing_email_provider_id")
    senders, hosts = [], set()
    for i in integrations:
        ep = i.get("email_provider") or {}
        for s in ep.get("senders") or []:
            addr = s.get("email") if isinstance(s, dict) else s
            if addr and "@" in addr:
                senders.append((i.get("name"), addr, ep))
        smtp = ep.get("smtp") or {}
        if smtp.get("host"):
            hosts.add(smtp["host"])
    domains = sorted({addr.split("@")[-1] for _, addr, _ in senders})

    P("\n── Emetteurs ──")
    P(f"  {len(integrations)} profil SMTP actif ({len(configured_integrations)} configure(s))")
    P(f"  {len(senders)} expediteur(s) sur {len(domains)} domaine(s) : {', '.join(domains) or 'AUCUN'}")
    if not active_provider_id:
        blocking.append("aucun provider marketing actif selectionne dans le workspace")
    elif not integrations:
        blocking.append(f"provider marketing actif {active_provider_id} introuvable ou sans SMTP")
    if not senders:
        blocking.append("aucun expediteur configure : rien ne peut partir")
    for _, addr, ep in senders:
        sid = None
        for s in ep.get("senders") or []:
            if isinstance(s, dict) and s.get("email") == addr:
                sid = s.get("id")
        if not sid:
            blocking.append(f"expediteur {addr} sans identifiant : aucun template ne peut le cibler")

    # ---- 2. Authentification de chaque domaine ----
    P("\n── Authentification des domaines ──")
    for d in domains:
        # DBL : un domaine liste est rejete quelle que soit l'IP qui l'expedie,
        # et le rejet cite le domaine trouve DANS le message. Mesure du 0807 :
        # agences-veridian.fr a ete liste alors que les trois IP restaient propres.
        dbl = _dns_one(f"{d}.dbl.spamhaus.org", "A")
        if dbl and dbl[0].startswith("127.255."):
            # 127.255.255.x = Spamhaus REFUSE de repondre (resolveur public), ce n'est ni « liste » ni « propre » (24/11/2026).
            P(f"  {d:<34} DBL non mesuree (refus Spamhaus {dbl[0]}) : interroger un serveur faisant autorite")
        elif dbl:
            blocking.append(f"{d} liste sur la DBL Spamhaus ({dbl[0]}) — tout envoi "
                            "portant ce domaine sera rejete, delistage a demander")
        spf = [t for t in _dns_txt(d) if t.startswith("v=spf1")]
        dkim = _dkim_publie(d)
        dmarc = [t for t in _dns_txt(f"_dmarc.{d}") if t.startswith("v=DMARC1")]
        ok = lambda b: "✓" if b else "✗"
        P(f"  {d:<34} SPF {ok(spf)}  DKIM {ok(dkim)}  DMARC {ok(dmarc)}")
        if not spf:
            blocking.append(f"{d} sans SPF : le destinataire ne peut pas verifier l'origine")
        if not dkim:
            blocking.append(f"{d} sans cle DKIM publiee : signature invalide ou absente")
        if not dmarc:
            warnings.append(f"{d} sans DMARC : aucune politique annoncee")

    # ---- 3. Reverse DNS des serveurs d'envoi, boucle fermee ----
    P("\n── Reverse DNS des serveurs SMTP ──")
    for h in sorted(hosts):
        ips = _dns_one(h, "A") + _dns_one(h, "AAAA")
        if not ips:
            warnings.append(f"{h} ne resout vers aucune adresse")
            continue
        for ip in ips:
            rev = _reverse(ip)
            clean = rev.split("  (")[0] if rev else None
            back = _dns_one(clean, "A") + _dns_one(clean, "AAAA") if clean else []
            closed = rev and ip in back
            generic = clean and any(k in clean for k in ("vps.ovh.net", "contaboserver", "amazonaws", "compute."))
            P(f"  {ip:<42} -> {rev or 'AUCUN'} {'✓ boucle fermee' if closed else '✗ boucle ouverte'}")
            if not rev:
                blocking.append(f"{ip} sans reverse DNS : rejet quasi systematique")
            elif generic:
                warnings.append(f"{ip} a un reverse generique d'hebergeur ({rev})")
            elif not closed:
                warnings.append(f"{ip} : le reverse {rev} ne renvoie pas vers cette adresse")

    # ---- 4. Plafonds et tracking ----
    P("\n── Cadence et discretion ──")
    total_day = 0
    for i in integrations:
        ep = i.get("email_provider") or {}
        caps = ep.get("veridian_provider_class_daily_cap") or {}
        pixels = ep.get("veridian_tracking_pixel") or {}
        total_day += _integration_daily_cap(i)
        if not caps:
            warnings.append(f"integration {i.get('name')} sans plafond journalier")
        if any(bool(v) for v in pixels.values()):
            warnings.append(f"integration {i.get('name')} avec pixel de suivi actif")
    P(f"  plafond cumule : ~{int(total_day)} envois/jour sur {len(integrations)} emetteur(s)")
    # Les plafonds sont poses PAR EMETTEUR, mais le serveur d'en face ne voit que
    # l'IP du relai. Trois emetteurs derriere une meme IP, c'est trois fois la
    # pression annoncee sur cette IP, et le destinataire limite au tiers du debit
    # attendu. Mesure du 0807 : OVH a repondu « 450 rate limit » a partir de sept
    # messages en vingt minutes depuis une seule IP.
    par_ip = {}
    for h in sorted(hosts):
        for ip in _dns_one(h, "A"):
            par_ip[ip] = par_ip.get(ip, 0) + sum(
                1 for i in integrations
                if ((i.get("email_provider") or {}).get("smtp") or {}).get("host") == h
            )
    for ip, n in par_ip.items():
        if n > 1:
            P(f"  {n} emetteur(s) partagent l'IP {ip} : la pression reelle y est {n}x l'annonce")
            warnings.append(f"{n} emetteurs partagent l'IP {ip} — les plafonds par emetteur "
                            "ne protegent pas cette IP, calibrer la cadence en consequence")
    if total_day == 0:
        warnings.append("aucun plafond journalier : rien ne freine un envoi qui derape")

    # ---- 4b. Profils en rotation : fenêtre, jitter, anti-hash, IMAP, copies de réponses ----
    P("\n── Profils en rotation ──")
    incomplete = []
    ov_code, overview = (0, None)
    rs = None
    try:
        akey = apikey_for(a.env, ws)
        ov_code, overview = call_jwt(a.env, "GET", "/api/veridian/emailProfiles.overview", akey, params={"workspace_id": ws})
        now_utc = datetime.now(timezone.utc)
        rs_code, rs = call_jwt(a.env, "GET", "/api/veridian/messages.replyStats", akey, params={
            "workspace_id": ws, "start": (now_utc - timedelta(days=7)).strftime("%Y-%m-%dT%H:%M:%SZ"),
            "end": now_utc.strftime("%Y-%m-%dT%H:%M:%SZ")})
        if rs_code != 200:
            rs = None
    except SystemExit:
        raise
    except Exception as e:  # réseau, JSON : un contrôle qui n'a pas pu tourner est DIT, jamais lu comme « tout va bien »
        P(f"  contrôle impossible : {e}")
    if ov_code != 200:
        overview = None
    rb, rw, rn, ri = audit_rotation_checks(ws, wobj, overview, rs)
    blocking += rb
    warnings += rw
    notes += rn
    incomplete += ri
    if isinstance(overview, dict):
        for p in overview.get("profiles") or []:
            if p.get("usage") == "commercial" and p.get("in_rotation") and not p.get("paused"):
                w = (p.get("plan") or {}).get("window") or {}
                P(f"  {p.get('name')} : fenêtre {'posée' if w.get('configured') else 'ABSENTE'} · IMAP {'lié' if p.get('return_inbox') else 'non lié'}"
                  + (f" · copies {((p.get('reply_forward') or {}).get('sent_24h', 0))} envoyées/24 h, {((p.get('reply_forward') or {}).get('waiting', 0))} en attente"
                     if p.get('reply_forward') else ""))

    # ---- 5. Recouvrement de contenu entre templates ----
    P("\n── Recouvrement de contenu (empreintes collaboratives) ──")
    st, payload = app_call(a.env, "templates.list", ws, method="GET")
    templates = (payload or {}).get("templates") or []
    bodies = []
    for t in templates:
        em = t.get("email") or {}
        src = em.get("mjml_source") or em.get("compiled_preview") or ""
        if src:
            bodies.append((t.get("id"), src))
    pairs = 0
    worst = (None, None, 0.0)
    for x in range(len(bodies)):
        for y in range(x + 1, len(bodies)):
            ov = _overlap(bodies[x][1], bodies[y][1])
            pairs += 1
            if ov > worst[2]:
                worst = (bodies[x][0], bodies[y][0], ov)
    if pairs:
        P(f"  {len(bodies)} template(s), pire recouvrement : {worst[0]} / {worst[1]} = {worst[2]:.1f} %")
        overlap_severity = _overlap_severity(worst[2])
        if overlap_severity == "blocking":
            blocking.append(f"templates {worst[0]} et {worst[1]} identiques a {worst[2]:.0f} % : "
                            "une seule empreinte pour toute la campagne")
        elif overlap_severity == "warning":
            warnings.append(f"templates {worst[0]} et {worst[1]} proches a {worst[2]:.0f} % : "
                            "rediger de vraies variantes, la personnalisation ne suffit pas")
    else:
        notes.append("moins de deux templates : rien a comparer")

    # ---- 6. Le vivier ----
    P("\n── Vivier ──")
    st, payload = app_call(a.env, "contacts.count", ws, method="GET")
    contacts = (payload or {}).get("total_contacts", 0)
    st, payload = app_call(a.env, "segments.list", ws, method="GET")
    segments = (payload or {}).get("segments") or []
    P(f"  {contacts} contact(s) · {len(segments)} segment(s)")
    if contacts == 0:
        blocking.append("aucun contact charge")
    if total_day and contacts:
        jours = contacts / max(total_day, 1)
        P(f"  a plafond constant, epuiser le vivier prendrait ~{jours:.0f} jour(s)")

    # ---- Verdict ----
    P("\n" + "═" * 64)
    for b in blocking:
        P(f"  🛑 BLOQUANT   {b}")
    for w in warnings:
        P(f"  ⚠️  ATTENTION  {w}")
    for i_ in incomplete:
        P(f"  ❓ NON ABOUTI  {i_}")
    for n in notes:
        P(f"  ·  {n}")
    verdict = "NO-GO" if blocking else ("NON ABOUTI" if incomplete else ("GO SOUS RESERVE" if warnings else "GO"))
    P(f"\n  VERDICT : {verdict}")
    print(json.dumps({"workspace": ws, "verdict": verdict, "blocking": blocking,
                      "warnings": warnings, "incomplete": incomplete, "senders": len(senders), "domains": domains,
                      "active_provider_id": active_provider_id,
                      "active_integrations": len(integrations),
                      "configured_smtp_integrations": len(configured_integrations),
                      "contacts": contacts, "daily_cap": int(total_day)},
                     indent=2, ensure_ascii=False))
    # Code de sortie du contrat 0 / 1 / 2 : 0 = GO (avec ou sans réserve), 1 = NO-GO (bloquant), 2 = NON ABOUTI.
    sys.exit(audit_exit_code(blocking, incomplete))


def cmd_doctor(a):
    env = a.env
    print(f"# notifuse doctor — env={env} ({BASES[env]})", file=sys.stderr)
    hc = health(env)
    print(f"  health        : {hc} {'✓' if hc == 200 else '✗'}", file=sys.stderr)
    # 15/12/2026 : le doctor jugeait sur la présence de NOTIFUSE_HUB_API_SECRET dans ~/credentials, clé morte depuis le
    # 12/12 puis retirée ; sans elle il sautait l'épreuve et rendait « ok » (faux vert). Il éprouve désormais
    # l'authentification d'opérateur que call_hmac emploie vraiment : prod = jeton du compte de service du Hub
    # (VERIDIAN_JETON, posé par `hub compte-service run`), staging = secret HMAC lu dans la Variable Nomad.
    auth = doctor_operator_auth(env)
    print(f"  auth opérateur: {auth['source']} {'présente ✓' if auth['present'] else ('sans objet' if auth['present'] is None else 'ABSENTE ✗')}",
          file=sys.stderr)

    # Aller-retour réel sur une route d'administration. 200/400 = authentification acceptée ; 401/403 = refusée.
    auth_ok = None
    auth_detail = ""
    if auth["present"]:
        st, p = call_hmac(env, "GET", "/api/veridian/admin/tenants?limit=1", None)
        auth_ok = st in (200, 400)
        auth_detail = f"HTTP {st}"
        print(f"  auth réelle   : {auth_detail} {'✓ (acceptée)' if auth_ok else '✗ (refusée)'}", file=sys.stderr)

    # cold-simulate (staging-only) : prouve le chemin verify/dry-run.
    cold_ok = None
    if env == "staging" and auth["present"]:
        st, p = call_hmac(env, "POST", "/api/veridian/admin/cold-simulate",
                          {"mode": "sending_window_decision", "workspace_id": "__doctor__"})
        cold_ok = st in (200, 400)
        print(f"  cold-simulate : HTTP {st} {'✓' if cold_ok else '✗ (staging-only ?)'}", file=sys.stderr)

    verdict = doctor_verdict(hc, auth["present"], auth_ok)
    result = {
        "env": env, "base": BASES[env],
        "health": hc, "health_ok": hc == 200,
        "operator_auth": auth["source"], "operator_auth_present": auth["present"], "operator_auth_ok": auth_ok,
        "cold_simulate_ok": cold_ok,
        "verdict": verdict,
    }
    print(json.dumps(result, indent=2, ensure_ascii=False))
    # Contrat 0 / 1 / 2 : 0 tout vrai · 1 service ou authentification en échec · 2 non abouti (rien pour s'authentifier).
    sys.exit({"ok": 0, "degraded": 1}.get(verdict, 2))


def doctor_operator_auth(env):
    """L'authentification que call_hmac emploiera, jamais l'ancienne clé de ~/credentials. present=None : sans objet
    (CLI utilisateur, qui n'a pas d'accès d'administration à éprouver)."""
    if _SCOPED_MODE:
        return {"source": "CLI utilisateur", "present": None}
    if env == "prod":
        return {"source": "compte de service du Hub", "present": bool(os.environ.get("VERIDIAN_JETON"))}
    # staging : call_hmac lit la Variable Nomad à l'appel et s'arrête en NON ABOUTI (code 2) si elle manque.
    return {"source": "secret HMAC staging (Variable Nomad)", "present": True}


def doctor_verdict(health_code, auth_present, auth_ok):
    if health_code != 200 or auth_ok is False:
        return "degraded"
    if auth_present is False:
        return "non_abouti"
    return "ok"


def hub_user_id_for_provision(env, email, given):
    """Personne du Hub du propriétaire (`owner_hub_user_id`). Prod : obligatoire (l'identifiant vient du Hub, jamais deviné).
    Staging : à défaut, uuid5(NAMESPACE_URL, adresse), stable d'un rejeu à l'autre."""
    import uuid
    if given:
        try:
            if str(uuid.UUID(given)) != given.lower():
                raise ValueError
        except ValueError:
            die(f"--owner-hub-user-id '{given}' n'est pas un UUID (36 caractères).", code=2)
        return given.lower()
    if env == "staging":
        return str(uuid.uuid5(uuid.NAMESPACE_URL, email))
    die(f"--owner-hub-user-id obligatoire sur --env {env} : l'UUID de la personne du Hub (jamais dérivé de l'adresse hors staging).", code=2)


def cmd_provision(a):
    body = {"tenant_id": a.tenant_id, "owner_email": a.email,
            "owner_hub_user_id": hub_user_id_for_provision(a.env, a.email, getattr(a, "owner_hub_user_id", None))}
    if a.name:
        body["workspace_name"] = a.name
    if a.plan:
        body["plan"] = a.plan
    st, p = call_hmac(a.env, "POST", "/api/tenants/provision", body)
    if st in (200, 201):
        print("# ⚠  api_key + auto_login_url renvoyés — persiste l'api_key (Hub). "
              "auto_login_url TTL ~60s.", file=sys.stderr)
    out(st, p)


def cmd_wipe(a):
    if not a.prefix and not a.ids:
        die("--prefix P OU --ids a,b requis")
    body = {}
    if a.prefix:
        body["prefix"] = a.prefix
    if a.ids:
        body["tenant_ids"] = [t.strip() for t in a.ids.split(",") if t.strip()]
    out(*call_hmac(a.env, "POST", "/api/veridian/admin/wipe-test-tenants", body))


# ---- verify / dry-run : batterie de prédicats cold, ZÉRO mail -----
COLD_MODES = [
    ("sending_window_decision", "fenêtre d'envoi (horaires ouvrables)"),
    ("daily_cap_decision", "cap journalier par destinataire"),
    ("class_cap_decision", "cap journalier par classe de provider"),
    ("per_sender_cap_decision", "cap journalier par sender (warmup IP)"),
    ("warmup_cap_decision", "cap total warmup progressif par infra"),
]


def cmd_verify(a):
    """DRY-RUN cold : frappe les PRÉDICATS EXACTS des gates worker, sans envoi."""
    if a.env != "staging":
        die("verify/dry-run = cold-simulate, STAGING-ONLY (503 ailleurs). "
            "Relance avec --env staging.")
    ws = a.workspace
    results = {}
    # 1. existence + plan via status léger
    st0, _ = call_hmac(a.env, "GET", f"/api/veridian/admin/tenants?prefix={urllib.parse.quote(ws)}", None)
    # 2. chaque gate
    for mode, label in COLD_MODES:
        body = {"mode": mode, "workspace_id": ws}
        if mode == "daily_cap_decision":
            body.update({"contact_email": a.contact or "probe@gmail.com",
                         "per_recipient_cap": a.cap or 1})
        elif mode == "class_cap_decision":
            body.update({"provider_class": a.cls or "google", "class_cap": a.cap or 1})
        elif mode == "per_sender_cap_decision":
            body.update({"sender_email": a.sender or "send@agences-veridian.fr",
                         "per_sender_cap": a.cap or 1})
        elif mode == "warmup_cap_decision":
            body.update({"sender_domain": a.sender_domain or "agences-veridian.fr",
                         "warmup_cap": a.cap or 1})
        elif mode == "sending_window_decision":
            # le gate exige une fenêtre à évaluer : défaut cold lun-ven 9h-18h.
            body["sending_window"] = {
                "days": [1, 2, 3, 4, 5], "start_hour": 9, "end_hour": 18,
                "timezone": a.tz or "Europe/Paris",
            }
            body["fallback_tz"] = a.tz or "Europe/Paris"
        st, p = call_hmac(a.env, "POST", "/api/veridian/admin/cold-simulate", body)
        results[mode] = {"http": st, "label": label, "result": p}
    summary = {
        "workspace": ws, "env": a.env, "mode": "DRY-RUN (zéro mail réel)",
        "gates": results,
        "note": "would_be_capped/would_be_skipped = le gate BLOQUERAIT cet envoi. "
                "C'est le prédicat exact du worker, pas un mock.",
    }
    print(json.dumps(summary, indent=2, ensure_ascii=False))
    bad = [m for m, r in results.items() if r["http"] not in (200, 400)]
    sys.exit(2 if bad else 0)


def cmd_status(a):
    """État consolidé : plan/quota (HMAC) + intégrations + breakdown (owner JWT)."""
    ws = a.workspace
    consolidated = {"workspace": ws, "env": a.env}

    # plan/quota via tenant status (HMAC, ne pollue pas). Plan et facturation : admin plateforme seulement,
    # donc absent avec une clé de workspace (fiche 79) ; présent en admin et en mode opérateur.
    if _SCOPED_MODE and os.environ.get("NOTIFUSE_OPERATOR") != "1":
        consolidated["tenant_status"] = "réservé à l'admin plateforme (plan et facturation) : non demandé avec une clé de workspace"
    else:
        st, p = call_hmac(a.env, "GET", f"/api/tenants/{urllib.parse.quote(ws)}/status", None)
        consolidated["tenant_status"] = {"http": st, "data": p}

    # owner JWT pour les reads riches
    try:
        jwt = owner_jwt(a.env, ws)
    except SystemExit:
        consolidated["owner_session"] = "indisponible (provision/owner JWT échoué)"
        print(json.dumps(consolidated, indent=2, ensure_ascii=False))
        sys.exit(2)

    # workspace.get (GET ?id=)
    wsd = _workspace_get(a.env, ws, jwt)
    consolidated["workspace"] = wsd.get("workspace", wsd)

    # contacts count
    _, cc = call_jwt(a.env, "GET", "/api/contacts.count", jwt, params={"workspace_id": ws})
    consolidated["contacts_count"] = cc

    # breakdown par classe
    _, bd = call_jwt(a.env, "GET", "/api/veridian/contacts.providerBreakdown", jwt,
                     params={"workspace_id": ws})
    consolidated["provider_breakdown"] = bd

    print(json.dumps(consolidated, indent=2, ensure_ascii=False))


def cmd_breakdown(a):
    params = {"workspace_id": a.workspace}
    if a.list:
        params["list_id"] = a.list
    jwt = jwt_for_route(a.env, "veridian/contacts.providerBreakdown", a.workspace)
    out(*call_jwt(a.env, "GET", "/api/veridian/contacts.providerBreakdown", jwt, params=params))


# ---- keys ----
def cmd_keys_list(a):
    # Mission 2026-10-04 : route dediee (listAPIKeys) plutot que de filtrer
    # workspaces.members a la main -- meme info, moins de bruit (pas les
    # membres humains), et couvre la route posee par la page console
    # "API & agents" au lieu de la laisser sans commande CLI.
    jwt = owner_jwt(a.env, a.workspace)
    out(*call_jwt(a.env, "GET", "/api/workspaces.listAPIKeys", jwt, params={"workspace_id": a.workspace}))


# Relais SMTP de soumission (fiche 71). Hôte par environnement : seul staging est posé à ce jour.
RELAY_HOSTS = {"staging": "relais-smtp.veridian.site"}


def cmd_relay_info(a):
    """relay:info — paramètres de connexion SMTP du relais de soumission pour un workspace.
    Lecture seule : liste les clés API (listAPIKeys, sans secret). N'affiche JAMAIS la clé :
    elle s'obtient une seule fois à la création (keys:mint) et ne se relit pas."""
    host = RELAY_HOSTS.get(a.env)
    if not host:
        die(f"relay:info : pas de relais SMTP posé en env '{a.env}' (posé : {', '.join(RELAY_HOSTS)}).")
    jwt = owner_jwt(a.env, a.workspace)
    st, data = call_jwt(a.env, "GET", "/api/workspaces.listAPIKeys", jwt, params={"workspace_id": a.workspace})
    if st != 200 or not isinstance(data, dict):
        out(st, data)
        return
    rows = data.get("api_keys") or data.get("keys") or data.get("data") or []
    emails = [r.get("email") for r in rows if isinstance(r, dict) and r.get("email")]
    print(f"Relais SMTP de soumission (workspace {a.workspace}, env {a.env})")
    print(f"  Hôte        : {host}")
    print("  Port        : 587")
    print("  Sécurité    : STARTTLS obligatoire (AUTH refusé en clair)")
    if emails:
        for e in emails:
            print(f"  Utilisateur : {e}")
    else:
        print("  Utilisateur : aucune clé API sur ce workspace (créer une clé : notifuse-admin keys:mint)")
    print("  Mot de passe: la clé API, affichée une seule fois à keys:mint (jamais relue par cette commande)")
    print("  Expéditeur  : l'adresse From doit être un expéditeur du profil transactionnel réservé du workspace")
    print("  Destinataires: un destinataire bounced ou complained est refusé (550 5.7.1) ; les autres partent")


def cmd_keys_provision(a):
    # createAPIKey attend `email_prefix` (PAS `email`) : le serveur forge
    # <prefix>@api.<workspace>. Renvoie {token, email}.
    jwt = owner_jwt(a.env, a.workspace)
    body = {"workspace_id": a.workspace, "email_prefix": a.prefix or "cli"}
    out(*call_jwt(a.env, "POST", "/api/workspaces.createAPIKey", jwt, body=body))


def _slugify_ws(ws):
    return re.sub(r"[^A-Z0-9]+", "_", ws.upper()).strip("_")


def _find_member(env, workspace, jwt, *, email=None, user_id=None):
    _, data = call_jwt(env, "GET", "/api/workspaces.members", jwt, params={"id": workspace})
    rows = data.get("members") or data.get("data") or [] if isinstance(data, dict) else []
    for m in rows:
        if not isinstance(m, dict):
            continue
        if email and m.get("email") == email:
            return m
        if user_id and (m.get("user_id") or m.get("id")) == user_id:
            return m
    return None


def _store_scoped_key(workspace, token, email):
    """Range la clé scopée dans ~/credentials/.all-creds.env sous une
    variable PAR WORKSPACE (jamais écrasée pour un autre workspace). N'écrit
    JAMAIS le secret dans un dépôt ni dans un log — ce fichier n'est pas versionné."""
    var = f"NOTIFUSE_API_KEY_{_slugify_ws(workspace)}"
    lines = ENV_PATH.read_text().splitlines() if ENV_PATH.exists() else []
    out_lines = []
    replaced = False
    for line in lines:
        if line.strip().startswith(f"{var}="):
            out_lines.append(f'{var}="{token}"')
            replaced = True
        else:
            out_lines.append(line)
    if not replaced:
        out_lines.append(f'{var}="{token}"')
    ENV_PATH.write_text("\n".join(out_lines) + "\n")
    return var


def cmd_keys_mint(a):
    """keys:mint — crée une clé API SCOPÉE à UN SEUL workspace (réservé à
    notifuse-admin, super clé). Repose sur workspaces.createAPIKey, déjà
    scopé CÔTÉ SERVEUR : le user créé n'est membre QUE de ce workspace
    (AuthenticateUserForWorkspace refuse toute autre workspace_id — preuve
    faite par la mission, cf §4 du brief). --role readonly pose en plus des
    permissions read-only (setUserPermissions) ; --role member (défaut) =
    permissions complètes MAIS confinées à ce workspace."""
    if a.role not in ("member", "readonly"):
        die("--role : seuls 'member' (défaut, complet sur CE workspace) et "
            "'readonly' sont supportés — pas de route serveur pour promouvoir "
            "une api_key en 'owner'.")
    jwt = owner_jwt(a.env, a.workspace)
    prefix = re.sub(r"[^a-z0-9-]+", "-", (a.name or f"client-{int(time.time())}").lower()).strip("-")
    code, resp = call_jwt(a.env, "POST", "/api/workspaces.createAPIKey", jwt,
                           body={"workspace_id": a.workspace, "email_prefix": prefix})
    if code not in (200, 201):
        out(code, resp)
        return
    token = resp.get("token") or resp.get("api_key")
    email = resp.get("email")
    if not token:
        die(f"createAPIKey n'a pas renvoyé de token : {resp}")
    if a.role == "readonly":
        m = _find_member(a.env, a.workspace, jwt, email=email)
        if not m:
            die("clé créée mais introuvable dans workspaces.members pour poser le read-only "
                "(relancer keys:revoke si besoin de nettoyer).")
        uid = m.get("user_id") or m.get("id")
        rc, rp = call_jwt(a.env, "POST", "/api/workspaces.setUserPermissions", jwt,
                           body={"workspace_id": a.workspace, "user_id": uid,
                                 "permissions": {r: {"read": True, "write": False}
                                                 for r in PERMISSION_RESOURCES}})
        if rc not in (200, 201):
            die(f"clé créée mais pose du read-only refusée (HTTP {rc}) : {rp}")
    masked = _mask_secret(token)
    if a.store:
        var = _store_scoped_key(a.workspace, token, email)
        out(200, {"workspace": a.workspace, "email": email, "role": a.role,
                  "stored_as": var, "env_file": str(ENV_PATH), "token_masked": masked})
    elif getattr(a, "print_secret", False) and sys.stdout.isatty():
        print(f"✓ clé scopée workspace={a.workspace} email={email} role={a.role}")
        print(f"  NOTIFUSE_API_KEY={token}")
        print("  (imprimée UNE fois, à un terminal humain ; --store la range dans "
              "~/credentials/.all-creds.env à la place)")
    else:
        # 26/11/2026 : imprimée en clair, la clé d'un espace a fini dans la sortie d'un agent (donc son
        # journal). La classe se supprime ici : par défaut la clé va dans un fichier 0600, jamais à l'écran.
        # --print-secret ne l'imprime qu'à un vrai terminal (TTY) ; une sortie capturée la refuse.
        path = _write_minted_key(a.workspace, email, token)
        out(200, {"workspace": a.workspace, "email": email, "role": a.role,
                  "key_file": str(path), "token_masked": masked,
                  "note": "clé dans key_file (0600), lue par `$(cat key_file)` ; --store pour la ranger dans les credentials"})


def _write_minted_key(workspace, email, token):
    """Range une clé fraîchement créée dans ~/.cache/notifuse-cli/keys/<espace>-<horodatage>.key, 0600, dossier 0700."""
    d = Path(os.path.expanduser("~/.cache/notifuse-cli/keys"))
    d.mkdir(parents=True, exist_ok=True)
    os.chmod(d, 0o700)
    slug = re.sub(r"[^A-Za-z0-9_-]+", "-", workspace or "espace")
    path = d / f"{slug}-{int(time.time())}.key"
    fd = os.open(str(path), os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as f:
        f.write(token + "\n")
    return path


def cmd_keys_revoke(a):
    """keys:revoke — révoque une api_key via la route DEDIEE revokeAPIKey
    (mission 2026-10-04 : coverage Go=199 vs CLI=195, cette route posee par
    la page console "API & agents" n'avait pas de commande). Plus sur que
    l'ancien removeMember generique : le serveur refuse explicitement
    ("target user is not an API key") si la cible n'est pas une clé API."""
    jwt = owner_jwt(a.env, a.workspace)
    user_id = a.user_id
    if not user_id:
        if not a.email:
            die("--user-id ou --email requis (voir `keys:list` pour les retrouver).")
        m = _find_member(a.env, a.workspace, jwt, email=a.email)
        if not m:
            die(f"aucun membre avec l'email {a.email} dans {a.workspace}.")
        user_id = m.get("user_id") or m.get("id")
    out(*call_jwt(a.env, "POST", "/api/workspaces.revokeAPIKey", jwt,
                   body={"workspace_id": a.workspace, "user_id": user_id}))


# ---- lists ----
def cmd_lists_create(a):
    body = _json_arg(a.data) if a.data else {
        "id": a.id, "name": a.name,
        "is_double_optin": bool(a.double_optin), "is_public": bool(a.public),
    }
    if a.description and "description" not in body:
        body["description"] = a.description
    body.setdefault("workspace_id", a.workspace)
    out(*app_call(a.env, "lists.create", a.workspace, body=body, method="POST"))


def cmd_lists_update(a):
    body = _json_arg(a.data) if a.data else {"id": a.id}
    if a.name:
        body["name"] = a.name
    body.setdefault("workspace_id", a.workspace)
    out(*app_call(a.env, "lists.update", a.workspace, body=body, method="POST"))


def cmd_lists_stats(a):
    # le handler attend le query param `list_id` (pas `id`).
    jwt = jwt_for_route(a.env, "lists.stats", a.workspace)
    out(*call_jwt(a.env, "GET", "/api/lists.stats", jwt,
                  params={"workspace_id": a.workspace, "list_id": a.id}))


# ---- segments ----
def cmd_segments_create(a):
    body = _json_arg(a.data) or {}
    body.setdefault("workspace_id", a.workspace)
    out(*app_call(a.env, "segments.create", a.workspace, body=body, method="POST"))


def cmd_segments_contacts(a):
    out(*app_call(a.env, "segments.contacts", a.workspace,
                  params={"workspace_id": a.workspace, "segment_id": a.id}, method="GET"))


def cmd_segments_rebuild(a):
    # Le handler rebuild utilise explicitement `segment_id`, contrairement à
    # segments.get/delete qui utilisent `id`.
    body = {"workspace_id": a.workspace, "segment_id": a.id}
    out(*app_call(a.env, "segments.rebuild", a.workspace, body=body, method="POST"))


# ---- members / team ----
def cmd_members_list(a):
    if not _SCOPED_MODE:
        # 24/11/2026 : la voie opérateur lit par la route signée. Avant, elle provisionnait l'espace pour obtenir un jeton owner et
        # 18 espaces sur 24 répondaient « workspace exists with different owner ».
        q = urllib.parse.urlencode({"workspace_id": a.workspace}) if a.workspace else ""
        st, p = call_hmac(a.env, "GET", "/api/veridian/membres" + ("?" + q if q else ""))
        if st == 200 and not (isinstance(p, dict) and isinstance(p.get("members"), list)):
            die("réponse sans liste de membres (route absente de cette version ?) : appartenance NON LUE.", code=2)
        out(st, p)
        return
    jwt = owner_jwt(a.env, a.workspace)
    out(*call_jwt(a.env, "GET", "/api/workspaces.members", jwt, params={"id": a.workspace}))


# Les 10 ressources Notifuse (cf internal/domain/workspace.go PermissionResource).
# ⚠ La route inviteMember NE POSE PAS de permissions par défaut : un member invité
# sans `permissions` arrive avec des droits VIDES → "Insufficient permissions: read
# access to contacts required" sur le dashboard. On pose donc les pleins droits par
# défaut (= domain.FullPermissions côté serveur), sauf restriction explicite.
PERMISSION_RESOURCES = ["contacts", "lists", "templates", "broadcasts", "transactional",
                        "workspace", "message_history", "blog", "automations", "llm"]


def full_permissions():
    return {r: {"read": True, "write": True} for r in PERMISSION_RESOURCES}


def _resolve_permissions(a):
    """Résout les permissions à poser depuis les flags.
    --permissions '<json>' : objet complet (prioritaire).
    --read-only            : les 10 ressources en read seul.
    --resources a,b,c      : restreint aux ressources listées (read+write).
    défaut                 : FullPermissions (les 10, read+write)."""
    if getattr(a, "permissions", None):
        return _json_arg(a.permissions)
    read_only = getattr(a, "read_only", False)
    rw = {"read": True, "write": not read_only}
    only = getattr(a, "resources", None)
    if only:
        wanted = [r.strip() for r in only.split(",") if r.strip()]
        bad = [r for r in wanted if r not in PERMISSION_RESOURCES]
        if bad:
            die(f"ressource(s) inconnue(s): {', '.join(bad)}. Valides: {', '.join(PERMISSION_RESOURCES)}")
        return {r: dict(rw) for r in wanted}
    return {r: dict(rw) for r in PERMISSION_RESOURCES}


def cmd_members_invite(a):
    # 24/11/2026 : un membre ne s'ajoute qu'au Hub (fiche 86). La route native est fermée ; l'invitation part par le Hub, qui
    # attache le membre avec tous les droits.
    if a.permissions or a.read_only or a.resources:
        die("le Hub attache un membre avec tous les droits : invite sans restriction, puis members:permissions après acceptation.", code=2)
    body = {"workspace_id": a.workspace, "email": a.email, "role": "member"}
    out(*call_jwt(a.env, "POST", "/api/veridian/workspaces.inviteMember", owner_jwt(a.env, a.workspace), body=body))


def cmd_members_remove(a):
    jwt = owner_jwt(a.env, a.workspace)
    body = {"workspace_id": a.workspace, "user_id": a.user_id}
    out(*call_jwt(a.env, "POST", "/api/workspaces.removeMember", jwt, body=body))


def cmd_members_permissions(a):
    jwt = owner_jwt(a.env, a.workspace)
    body = {"workspace_id": a.workspace, "user_id": a.user_id,
            "permissions": _resolve_permissions(a)}
    out(*call_jwt(a.env, "POST", "/api/workspaces.setUserPermissions", jwt, body=body))


def cmd_members_get_permissions(a):
    """Lit les permissions des membres (les members:list les porte déjà). Résumé
    lisible : par membre, les ressources avec r/w. Filtrable par user_id/email."""
    code, data = call_jwt(a.env, "GET", "/api/workspaces.members", owner_jwt(a.env, a.workspace),
                          params={"id": a.workspace})
    if code >= 300 or not isinstance(data, dict):
        out(code, data); return
    members = data.get("members") or data.get("data") or []
    want_uid = getattr(a, "user_id", None)
    want_email = getattr(a, "email", None)
    result = []
    for m in members:
        # members:list renvoie des userWorkspace (user_id + role + permissions).
        # Les api_key portent type=="api_key" ; les vrais users n'ont pas de type.
        if m.get("type") == "api_key":
            continue
        uid = m.get("user_id") or m.get("id")
        email = m.get("email")
        if want_uid and uid != want_uid:
            continue
        if want_email and email and email != want_email:
            continue
        perms = m.get("permissions") or {}
        granted = {r: ("rw" if p.get("write") else "r") if p.get("read") else "-"
                   for r, p in perms.items()}
        missing = [r for r in PERMISSION_RESOURCES if r not in perms or not perms[r].get("read")]
        result.append({"user_id": uid, "email": email, "role": m.get("role"),
                       "permissions": granted,
                       "full_access": not missing,
                       "missing_read": missing})
    out(200, {"workspace": a.workspace, "members": result})


MAGICLINK_PREFIX = "magiclink"
MAGICLINK_STALE_AFTER = 600  # secondes : au-delà, une clé "magiclink*" est une fuite à balayer


def _revoke_api_key_by_email(env, workspace, owner_token, email):
    """Révoque une clé API par son email technique. Renvoie (ok, détail)."""
    m = _find_member(env, workspace, owner_token, email=email)
    if not m:
        return False, "membre introuvable dans workspaces.members"
    uid = m.get("user_id") or m.get("id")
    st, p = call_jwt(env, "POST", "/api/workspaces.revokeAPIKey", owner_token,
                     body={"workspace_id": workspace, "user_id": uid})
    return st in (200, 201), f"HTTP {st}"


def _sweep_stale_magiclink_keys(env, workspace, owner_token, now=None):
    """Balaye les clés "magiclink*" laissées par d'anciens appels (avant le
    correctif du 08/10/2026 chaque magic-link en laissait une, 15 à la main le 07/10).
    Ne touche que celles de plus de MAGICLINK_STALE_AFTER secondes : un appel
    concurrent en cours garde sa clé. Renvoie le nombre révoqué."""
    st, data = call_jwt(env, "GET", "/api/workspaces.listAPIKeys", owner_token, params={"workspace_id": workspace})
    if st != 200 or not isinstance(data, dict):
        return 0
    rows = data.get("api_keys") or data.get("keys") or data.get("data") or []
    now = now or datetime.now(timezone.utc)
    revoked = 0
    for k in rows:
        if not isinstance(k, dict) or not str(k.get("name", "")).startswith(MAGICLINK_PREFIX):
            continue
        try:
            created = datetime.fromisoformat(str(k.get("created_at", "")).replace("Z", "+00:00"))
        except ValueError:
            continue
        if (now - created).total_seconds() < MAGICLINK_STALE_AFTER:
            continue
        rst, _ = call_jwt(env, "POST", "/api/workspaces.revokeAPIKey", owner_token,
                          body={"workspace_id": workspace, "user_id": k.get("user_id")})
        if rst in (200, 201):
            revoked += 1
    return revoked


def cmd_magic_link(a):
    die("magic-link retiré (fiche 108, phase 2) : aucun lien de connexion pour un autre compte ; "
        "l'assistance passe par hub open.", code=2)


def _hub_user_id_for(email):
    """Identifiant Hub d'un utilisateur, par le CLI `hub tenant <email>` (la
    route SSO l'exige). Échec explicite si le Hub ne le connaît pas."""
    import shutil
    import subprocess
    if not shutil.which("hub"):
        die("CLI `hub` introuvable : passe --hub-user-id <id> (hub tenant <email> le donne).")
    try:
        r = subprocess.run(["hub", "tenant", email], capture_output=True, text=True, timeout=60)
        uid = (json.loads(r.stdout).get("user") or {}).get("id")
    except Exception as e:  # noqa: BLE001
        die(f"impossible de lire l'identifiant Hub de {email} via `hub tenant` : {e}")
    if not uid:
        die(f"{email} est inconnu du Hub : pas de lien de connexion possible (hub user {email}).")
    return uid


# ---- customEvents ----
def cmd_events_upsert(a):
    # UpsertCustomEventRequest = champs AU TOP-LEVEL (email, event_name,
    # external_id, properties…), PAS d'enveloppe {event:...}. external_id requis.
    body = _json_arg(a.data) or {}
    body.setdefault("workspace_id", a.workspace)
    out(*app_call(a.env, "customEvents.upsert", a.workspace, body=body, method="POST"))


# ---- analytics / messages ----
def cmd_analytics_query(a):
    jwt = jwt_for_route(a.env, "analytics.query", a.workspace)
    body = {"workspace_id": a.workspace, "query": _json_arg(a.query)}
    out(*call_jwt(a.env, "POST", "/api/analytics.query", jwt, body=body))


def cmd_analytics_schemas(a):
    jwt = jwt_for_route(a.env, "analytics.schemas", a.workspace)
    out(*call_jwt(a.env, "POST", "/api/analytics.schemas", jwt,
                  body={"workspace_id": a.workspace}))


def cmd_messages_list(a):
    params = {"workspace_id": a.workspace}
    for kv in (a.param or []):
        k, _, v = kv.partition("=")
        params[k] = v
    out(*app_call(a.env, "messages.list", a.workspace, params=params, method="GET"))


# ---- integrations ----
def cmd_integrations_list(a):
    jwt = owner_jwt(a.env, a.workspace)
    wsd = _workspace_get(a.env, a.workspace, jwt)
    w = wsd.get("workspace", wsd)
    integs = (w.get("integrations") or [])
    # surface la config cold par infra
    view = []
    for i in integs:
        prov = i.get("email_provider") or i.get("provider") or {}
        view.append({
            "id": i.get("id"), "name": i.get("name"), "type": i.get("type"),
            "kind": prov.get("kind"),
            "senders": [s.get("email") for s in (prov.get("senders") or [])],
            "rate_limit_per_minute": prov.get("rate_limit_per_minute"),
            "veridian_provider_class_rates": prov.get("veridian_provider_class_rates"),
            "veridian_provider_class_daily_cap": prov.get("veridian_provider_class_daily_cap"),
            "veridian_per_recipient_daily_cap": prov.get("veridian_per_recipient_daily_cap"),
            "veridian_tracking_domain": prov.get("veridian_tracking_domain"),
            "veridian_excluded_provider_classes": prov.get("veridian_excluded_provider_classes"),
            # Redirection des réponses de prospects (fiche 78) : [] = aucune, comportement inchangé.
            "veridian_reply_forward_to": prov.get("veridian_reply_forward_to") or [],
            # Plafond de copies par 24 h glissantes (0/absent = défaut 500, maximum 5000).
            "veridian_reply_forward_daily_cap": prov.get("veridian_reply_forward_daily_cap") or 0,
            "veridian_reply_forward_transport": prov.get("veridian_reply_forward_transport") or "profile",
        })
    print(json.dumps({"workspace": a.workspace, "integrations": view}, indent=2, ensure_ascii=False))


def _run_iac(cmd, env, extra=None):
    if not IAC_SCRIPT.exists():
        die(f"IAC introuvable : {IAC_SCRIPT} (repo notifuse non monté ?)")
    args = ["bash", str(IAC_SCRIPT), cmd, "--env", env]
    if extra:
        args += extra
    try:
        rc = subprocess.call(args)
    except Exception as e:
        die(f"IAC {cmd} a échoué : {e}")
    sys.exit(rc)


def cmd_integrations_plan(a):
    extra = ["--manifest", a.manifest] if a.manifest else None
    _run_iac("plan", a.env, extra)


def cmd_integrations_apply(a):
    extra = ["--manifest", a.manifest] if a.manifest else []
    if a.yes:
        extra.append("--yes")
    _run_iac("apply", a.env, extra)


def cmd_integrations_cold(a):
    """Pose la config cold (rates/caps/exclusion/window/pixel/tracking) sur une infra.

    updateIntegration renvoie le provider COMPLET sinon on écrase senders/rate :
    on lit l'intégration, on patche les champs cold, on renvoie le tout. OWNER-ONLY.
    """
    jwt = owner_jwt(a.env, a.workspace)
    wsd = _workspace_get(a.env, a.workspace, jwt)
    w = wsd.get("workspace", wsd)
    integ = next((i for i in (w.get("integrations") or []) if i.get("id") == a.id), None)
    if not integ:
        die(f"intégration {a.id} introuvable dans {a.workspace}")
    prov = dict(integ.get("email_provider") or integ.get("provider") or {})
    if a.rates:
        prov["veridian_provider_class_rates"] = json.loads(a.rates)
    if a.daily_cap:
        prov["veridian_provider_class_daily_cap"] = json.loads(a.daily_cap)
    if a.per_recipient_cap is not None:
        prov["veridian_per_recipient_daily_cap"] = a.per_recipient_cap
    if a.exclude:
        prov["veridian_excluded_provider_classes"] = [c.strip() for c in a.exclude.split(",") if c.strip()]
    if a.tracking_domain:
        prov["veridian_tracking_domain"] = a.tracking_domain
    if a.pixel:
        prov["veridian_open_pixel_by_class"] = json.loads(a.pixel)
    thr = getattr(a, "bounce_freeze_threshold", None)
    if thr is not None:
        # Seuil du fusible de réputation (bounce dur 7 j) PAR PROFIL. 0 = retour au défaut 0.03.
        if thr != 0 and not (0.01 <= thr <= 0.15):
            die("--bounce-freeze-threshold doit être 0 (défaut 0.03) ou entre 0.01 et 0.15 (proportion : 0.08 = 8 %).")
        if thr == 0:
            prov.pop("veridian_hard_bounce_freeze_threshold", None)
        else:
            prov["veridian_hard_bounce_freeze_threshold"] = thr
    # Chauffe progressive de l'infra (veridian_warmup.go) : plafond TOTAL du jour = schedule[jour // step_days],
    # le dernier palier tient ensuite. Il PRIME sur les plafonds par classe. Depart = --warmup-start (defaut : maintenant).
    if getattr(a, "warmup_off", False):
        for k in ("veridian_warmup_started_at", "veridian_warmup_schedule", "veridian_warmup_step_days"):
            prov.pop(k, None)
    elif getattr(a, "warmup_schedule", None):
        sched = json.loads(a.warmup_schedule)
        if not (isinstance(sched, list) and sched and all(isinstance(x, int) and x > 0 for x in sched)):
            die("--warmup-schedule doit etre une liste JSON d'entiers > 0, ex [20,35,50]")
        prov["veridian_warmup_schedule"] = sched
        prov["veridian_warmup_step_days"] = a.warmup_step_days or 1
        prov["veridian_warmup_started_at"] = a.warmup_start or datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    # Redirection des réponses de prospects (fiche 78) : une copie de chaque réponse HUMAINE part vers ces
    # adresses (au plus 5) par le SMTP du profil, Reply-To = le prospect. --reply-forward-off la retire.
    if getattr(a, "reply_forward_off", False) and getattr(a, "reply_forward_to", None):
        die("--reply-forward-to et --reply-forward-off s'excluent.")
    if getattr(a, "reply_forward_off", False):
        prov.pop("veridian_reply_forward_to", None)
    elif getattr(a, "reply_forward_to", None):
        prov["veridian_reply_forward_to"] = parse_reply_forward_to(a.reply_forward_to, prov)
    # Plafond de copies par 24 h glissantes : fusible anti-boucle, JAMAIS une perte (au-delà, les copies sont
    # gardées « reportées » et partent dans l'ordre dès qu'une place se libère). 0 = retour au défaut (500).
    # Par quoi partent les copies (24/11/2026) : "system" = l'adresse de service de Notifuse (une copie par une adresse de
    # prospection finit en spam chez Google), "profile" = le SMTP du profil.
    if getattr(a, "reply_forward_transport", None):
        if a.reply_forward_transport == "system":
            prov["veridian_reply_forward_transport"] = "system"
        else:
            prov.pop("veridian_reply_forward_transport", None)
    if getattr(a, "reply_forward_daily_cap", None) is not None:
        cap = parse_reply_forward_daily_cap(a.reply_forward_daily_cap)
        if cap == 0:
            prov.pop("veridian_reply_forward_daily_cap", None)
        else:
            prov["veridian_reply_forward_daily_cap"] = cap
    body = {"workspace_id": a.workspace, "integration_id": a.id,
            "name": integ.get("name"), "provider": prov}
    out(*call_jwt(a.env, "POST", "/api/workspaces.updateIntegration", jwt, body=body))


REPLY_FORWARD_MAX = 5
REPLY_FORWARD_DEFAULT_CAP = 500
REPLY_FORWARD_MAX_CAP = 5000


def parse_reply_forward_daily_cap(n):
    """Valide --reply-forward-daily-cap : entier de 1 à 5000 (0 = défaut 500). Même règle que le serveur."""
    try:
        n = int(n)
    except (TypeError, ValueError):
        die("--reply-forward-daily-cap : un entier est attendu (1 à %d, 0 = défaut %d)." % (REPLY_FORWARD_MAX_CAP, REPLY_FORWARD_DEFAULT_CAP))
    if n < 0 or n > REPLY_FORWARD_MAX_CAP:
        die("--reply-forward-daily-cap : entre 1 et %d (0 = défaut %d), reçu %d." % (REPLY_FORWARD_MAX_CAP, REPLY_FORWARD_DEFAULT_CAP, n))
    return n
REPLY_FORWARD_RE = re.compile(r"^[A-Za-z0-9.!#$%&'*+/=?^_`{|}~-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$")


def parse_reply_forward_to(raw, prov=None):
    """Valide la liste --reply-forward-to (a@b.fr,c@d.fr) : 5 adresses nues au plus, jamais l'adresse d'envoi
    du profil. Le serveur revalide (c'est lui qui fait foi) ; ici on refuse tôt, sans appel réseau."""
    addrs = []
    for x in raw.split(","):
        x = x.strip().lower()
        if not x:
            continue
        if len(x) > 254 or not REPLY_FORWARD_RE.match(x):
            die(f"--reply-forward-to : adresse invalide {x!r} (adresses nues séparées par des virgules, ex a@b.fr,c@d.fr).")
        if x not in addrs:
            addrs.append(x)
    if not addrs:
        die("--reply-forward-to : aucune adresse. Pour retirer la redirection : --reply-forward-off.")
    if len(addrs) > REPLY_FORWARD_MAX:
        die(f"--reply-forward-to : {REPLY_FORWARD_MAX} adresses au plus (reçu {len(addrs)}).")
    own = {(sd.get("email") or "").strip().lower() for sd in ((prov or {}).get("senders") or [])}
    own.add((((prov or {}).get("smtp") or {}).get("username") or "").strip().lower())
    for x in addrs:
        if x in own:
            die(f"--reply-forward-to : {x} est une adresse d'envoi de ce profil (boucle).")
    return addrs


def cmd_integrations_create_smtp(a):
    jwt = owner_jwt(a.env, a.workspace)
    body = {
        "workspace_id": a.workspace, "name": a.name, "type": "email",
        "provider": {
            "kind": "smtp",
            "rate_limit_per_minute": a.rate or 60,
            # Un sender SANS id est inréférençable : aucun template ne peut le cibler et
            # tout envoi echoue ("Failed to send"). Le serveur ne comble pas l'id manquant
            # quand les senders arrivent bruts par l'API — c'est au client de le fournir.
            "senders": [{"id": str(uuid.uuid4()), "email": a.from_email,
                         "name": a.from_name or a.from_email, "is_default": True}],
            "smtp": {"host": a.host, "port": a.port, "username": a.user,
                     "password": secret_from_args(a), "use_tls": not a.no_tls},
        },
    }
    out(*call_jwt(a.env, "POST", "/api/workspaces.createIntegration", jwt, body=body))


def cmd_integrations_create_imap(a):
    jwt = owner_jwt(a.env, a.workspace)
    body = {
        "workspace_id": a.workspace, "name": a.name, "type": "imap",
        "imap_settings": {
            "host": a.host, "port": a.port, "use_tls": not a.no_tls,
            "username": a.user, "password": secret_from_args(a),
            "folder": a.folder or "INBOX",
            "polling_interval_seconds": a.interval or 60,
        },
    }
    if getattr(a, "tls_server_name", None):
        body["imap_settings"]["tls_server_name"] = a.tls_server_name
    out(*call_jwt(a.env, "POST", "/api/workspaces.createIntegration", jwt, body=body))


def cmd_integrations_create_supabase(a):
    """Crée une intégration Supabase (auth email hook + before-user-created hook).

    ⚠️ Le type Supabase de Notifuse N'EST PAS url+service_role_key : c'est le pont
    des hooks d'auth Supabase (Send Email Hook, Before User Created Hook). On
    configure les SIGNATURE KEYS de ces hooks (chiffrées au repos). Tous les champs
    sont optionnels côté validation (clés posées plus tard côté UI Supabase).
    """
    jwt = owner_jwt(a.env, a.workspace)
    settings = {"auth_email_hook": {}, "before_user_created_hook": {}}
    if a.email_hook_key:
        settings["auth_email_hook"]["signature_key"] = a.email_hook_key
    bu = settings["before_user_created_hook"]
    if a.user_hook_key:
        bu["signature_key"] = a.user_hook_key
    if a.add_to_lists:
        bu["add_user_to_lists"] = [l.strip() for l in a.add_to_lists.split(",") if l.strip()]
    if a.custom_json_field:
        bu["custom_json_field"] = a.custom_json_field
    if a.reject_disposable:
        bu["reject_disposable_email"] = True
    body = {"workspace_id": a.workspace, "name": a.name, "type": "supabase",
            "supabase_settings": settings}
    out(*call_jwt(a.env, "POST", "/api/workspaces.createIntegration", jwt, body=body))


def cmd_integrations_create_firecrawl(a):
    jwt = owner_jwt(a.env, a.workspace)
    fc = {"api_key": a.api_key}
    if a.base_url:
        fc["base_url"] = a.base_url
    body = {"workspace_id": a.workspace, "name": a.name, "type": "firecrawl",
            "firecrawl_settings": fc}
    out(*call_jwt(a.env, "POST", "/api/workspaces.createIntegration", jwt, body=body))


def cmd_integrations_create_llm(a):
    """Crée une intégration LLM (anthropic|openai). model REQUIS par l'API."""
    jwt = owner_jwt(a.env, a.workspace)
    kind = a.provider
    if kind not in ("anthropic", "openai"):
        die("--provider doit être 'anthropic' ou 'openai'.")
    default_model = "claude-sonnet-4-20250514" if kind == "anthropic" else "gpt-4o"
    sub = {"api_key": a.api_key, "model": a.model or default_model}
    if kind == "openai" and a.base_url:
        sub["base_url"] = a.base_url
    llm = {"kind": kind, kind: sub}
    body = {"workspace_id": a.workspace, "name": a.name, "type": "llm",
            "llm_provider": llm}
    out(*call_jwt(a.env, "POST", "/api/workspaces.createIntegration", jwt, body=body))


def _find_integration(env, workspace, integration_id, jwt=None):
    jwt = jwt or owner_jwt(env, workspace)
    wsd = _workspace_get(env, workspace, jwt)
    w = wsd.get("workspace", wsd)
    integ = next((i for i in (w.get("integrations") or []) if i.get("id") == integration_id), None)
    return integ, jwt


def cmd_integrations_get(a):
    integ, _ = _find_integration(a.env, a.workspace, a.id)
    if not integ:
        die(f"intégration {a.id} introuvable dans {a.workspace}")
    print(json.dumps(integ, indent=2, ensure_ascii=False))


def cmd_integrations_delete(a):
    jwt = owner_jwt(a.env, a.workspace)
    body = {"workspace_id": a.workspace, "integration_id": a.id}
    out(*call_jwt(a.env, "POST", "/api/workspaces.deleteIntegration", jwt, body=body))


def cmd_integrations_verify(a):
    """Vérifie un profil d'envoi (transport réel vers --to) puis pose
    VeridianTransportVerifiedAt. Admin : HMAC. Utilisateur : sa clé (écriture sur le workspace)."""
    body = {"workspace_id": a.workspace, "integration_id": a.id, "to": a.to}
    if _SCOPED_MODE:
        # CLI utilisateur (fiche 79) : route JWT du workspace, droit "ecriture sur workspace", 5 par minute.
        out(*call_jwt(a.env, "POST", "/api/veridian/emailProfiles.verify", owner_jwt(a.env, a.workspace), body=body))
        return
    out(*call_hmac(a.env, "POST", "/api/veridian/admin/email-integration.verify", body))


# ---------------------------------------------------------------- export opérateur
# Décision Robert 02/11/2026 : SMTP et IMAP seulement, en clair, pour reconstruire
# les profils d'envoi derrière VPN. Route HMAC Hub (jamais le JWT owner).
# RÈGLES : le secret ne passe jamais en argument, ne sort jamais sur stdout sans
# --stdout explicite, et le fichier est créé en 0600 (refus s'il existe déjà).
def _export_shell_quote(value):
    return "'" + str("" if value is None else value).replace("'", "'\\''") + "'"


def _export_env_text(payload):
    """Format --format env : NOM_TYPE_CHAMP='valeur', sourçable par le shell (set -a; . fichier)."""
    lines = []
    for i in payload.get("exported") or []:
        slug = re.sub(r"[^A-Z0-9]+", "_", (i.get("name") or i.get("integration_id") or "").upper()).strip("_")
        prefix = f"{slug or 'INTEGRATION'}_{str(i.get('type', '')).upper()}"
        if prefix[0].isdigit():
            prefix = "X_" + prefix
        fields = [("HOST", i.get("host")), ("PORT", i.get("port")), ("USERNAME", i.get("username")),
                  ("PASSWORD", i.get("password")), ("USE_TLS", "1" if i.get("use_tls") else "0")]
        if i.get("type") == "smtp":
            senders = i.get("senders") or []
            fields += [("AUTH_TYPE", i.get("auth_type")), ("EHLO_HOSTNAME", i.get("ehlo_hostname")),
                       ("FROM_EMAIL", senders[0].get("email") if senders else "")]
            oauth = i.get("oauth2") or {}
            if oauth:
                fields += [("OAUTH2_PROVIDER", oauth.get("provider")), ("OAUTH2_TENANT_ID", oauth.get("tenant_id")),
                           ("OAUTH2_CLIENT_ID", oauth.get("client_id")), ("OAUTH2_CLIENT_SECRET", oauth.get("client_secret")),
                           ("OAUTH2_REFRESH_TOKEN", oauth.get("refresh_token"))]
        else:
            fields += [("FOLDER", i.get("folder")), ("TLS_SERVER_NAME", i.get("tls_server_name"))]
        lines.append(f"# {i.get('name') or ''} (integration_id={i.get('integration_id')})")
        lines += [f"{prefix}_{k}={_export_shell_quote(v)}" for k, v in fields]
    for ne in payload.get("not_exportable") or []:
        lines.append(f"# NON EXPORTABLE : {ne.get('name') or ''} ({ne.get('type')}) integration_id={ne.get('integration_id')}")
    return "\n".join(lines) + "\n"


def cmd_integrations_export(a):
    """Export opérateur des identifiants SMTP/IMAP d'un workspace (HMAC admin).
    Exactement une sortie : --out FICHIER (0600, refus si existant) ou --stdout."""
    if bool(a.out) == bool(a.stdout):
        die("précise exactement une sortie : --out FICHIER (écrit en 0600) OU --stdout (explicite, le secret sort en clair).")
    body = {"workspace_id": a.workspace, "integration_id": a.id or ""}
    status, payload = call_hmac(a.env, "POST", "/api/veridian/admin/email-integration.export", body)
    if status != 200:
        detail = payload.get("message") or payload.get("error") or "réponse inattendue"
        die(f"export refusé (HTTP {status}) : {detail}")
    text = _export_env_text(payload) if a.format == "env" else json.dumps(payload, indent=2, ensure_ascii=False) + "\n"
    n_exp, n_ne = len(payload.get("exported") or []), len(payload.get("not_exportable") or [])
    if a.stdout:
        sys.stdout.write(text)
        print(f"✓ export stdout : {n_exp} exportée(s), {n_ne} non exportable(s)", file=sys.stderr)
        return
    if os.path.exists(a.out):
        die(f"refus d'écraser un fichier existant : {a.out}")
    fd = os.open(a.out, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        f.write(text)
    os.chmod(a.out, 0o600)  # indépendant de l'umask
    print(f"✓ export écrit : {a.out} (0600) : {n_exp} exportée(s), {n_ne} non exportable(s). "
          f"Le fichier contient des secrets : ne le copie pas hors du poste.", file=sys.stderr)


def cmd_integrations_update(a):
    """Update générique d'une intégration par type.

    ⚠️ Deux niveaux de validation côté serveur :
      1. UpdateIntegrationRequest.Validate (AVANT la préservation) — exige par ex.
         que firecrawl ait api_key OU encrypted_api_key DANS LA REQUÊTE.
      2. service.UpdateIntegration — préserve l'encrypted existant si le clair n'est
         pas re-fourni (Supabase/LLM/Firecrawl/IMAP).
    Conséquence : pour changer un champ NON-secret sans toucher la clé, il faut
    quand même renvoyer l'encrypted_* existant (sinon validate #1 rejette). On part
    donc des settings EXISTANTS comme base, et le clair fourni en flag override.
    --settings @file.json passe le bloc type-spécifique brut (échappatoire). OWNER-ONLY.
    """
    integ, jwt = _find_integration(a.env, a.workspace, a.id)
    if not integ:
        die(f"intégration {a.id} introuvable dans {a.workspace}")
    itype = integ.get("type")
    body = {"workspace_id": a.workspace, "integration_id": a.id,
            "name": a.name or integ.get("name")}
    raw = _json_arg(a.settings) if a.settings else None
    if itype == "email":
        prov = dict(integ.get("email_provider") or {})
        if raw:
            prov.update(raw)
        body["provider"] = prov
    elif itype == "supabase":
        # base = settings existants (porte les encrypted_signature_key) ; le clair override.
        settings = raw or dict(integ.get("supabase_settings") or
                               {"auth_email_hook": {}, "before_user_created_hook": {}})
        if a.email_hook_key:
            settings.setdefault("auth_email_hook", {})["signature_key"] = a.email_hook_key
        if a.user_hook_key:
            settings.setdefault("before_user_created_hook", {})["signature_key"] = a.user_hook_key
        body["supabase_settings"] = settings
    elif itype == "firecrawl":
        fc = raw or dict(integ.get("firecrawl_settings") or {})
        fc.pop("api_key", None)  # ne JAMAIS renvoyer le clair décrypté tel quel
        if a.api_key:
            fc["api_key"] = a.api_key
        if a.base_url:
            fc["base_url"] = a.base_url
        body["firecrawl_settings"] = fc
    elif itype == "llm":
        if raw:
            body["llm_provider"] = raw
        else:
            kind = a.provider or (integ.get("llm_provider") or {}).get("kind")
            if not kind:
                die("--provider requis (ou --settings @file.json) pour update LLM.")
            existing_sub = dict((integ.get("llm_provider") or {}).get(kind) or {})
            existing_sub.pop("api_key", None)  # garde encrypted_api_key, pas le clair
            sub = existing_sub
            sub["model"] = a.model or existing_sub.get("model")
            if a.api_key:
                sub["api_key"] = a.api_key
            if kind == "openai" and a.base_url:
                sub["base_url"] = a.base_url
            body["llm_provider"] = {"kind": kind, kind: sub}
    elif itype == "imap":
        imap = raw or dict(integ.get("imap_settings") or {})
        imap.pop("password", None)
        body["imap_settings"] = imap
    else:
        die(f"type d'intégration inconnu/non géré : {itype}. Utilise --settings @file.json.")
    out(*call_jwt(a.env, "POST", "/api/workspaces.updateIntegration", jwt, body=body))


# ---- profils d'envoi : vérité (lot 2, 08/10/2026) ----
def _fmt_classes_line(c):
    parts = [f"{c['class']:<18}"]
    if c.get("excluded"):
        parts.append("EXCLUE")
    if c.get("stopped"):
        parts.append("ARRÊTÉE (le fournisseur refuse en bloc)")
    if c.get("slowdown_factor", 1) > 1:
        parts.append(f"ralentie ÷{c['slowdown_factor']} ({c.get('slowdown_reason') or '?'})")
    if c.get("rate_configured"):
        parts.append(f"débit {c['rate_per_min']:g}/min" + (f" (configuré {c['rate_configured']:g})" if c['rate_per_min'] != c['rate_configured'] else ""))
    if c.get("daily_cap") is not None:
        cap = c["daily_cap"]
        base = c.get("daily_cap_configured")
        parts.append(f"plafond {cap}" + (f" (configuré {base})" if base != cap else "")
                     + f", envoyés {c.get('sent_today', 0)}"
                     + (f", reste {c['remaining']}" if c.get("remaining") is not None else ""))
    elif c.get("sent_today"):
        parts.append(f"envoyés {c['sent_today']}")
    if not c.get("sendable_now") and c.get("blocked_by") and not c.get("excluded") and not c.get("stopped"):
        parts.append(f"BLOQUÉE : {c['blocked_by']}")
    return "    " + " · ".join(parts)


def _class_is_notable(c):
    return bool(c.get("excluded") or c.get("stopped") or c.get("slowdown_factor", 1) > 1
                or c.get("rate_configured") or c.get("daily_cap") is not None or c.get("sent_today"))


BLOCK_LABELS = {
    "paused": "profil en pause", "not_in_rotation": "hors rotation", "unverified": "transport non vérifié",
    "window_closed": "fenêtre d'envoi fermée", "excluded_class": "classe exclue",
    "reputation_stopped": "fournisseur arrête (refus en bloc)", "warmup": "plafond de chauffe atteint",
    "profile_cap": "plafond du profil atteint", "per_sender": "plafond par expéditeur atteint",
    "class_cap": "plafond de la classe atteint",
}
GATE_LABELS = {"warmup": "chauffe", "profile_cap": "plafond du profil", "per_sender": "plafond par expéditeur",
               "class_cap": "plafonds par classe", "none": "aucune"}


CAPACITY_LIMIT_LABELS = {"warmup": "chauffe", "profile_cap": "plafond plat du profil", "per_sender": "plafond par expéditeur",
                         "class_caps": "plafonds journaliers des classes", "class_rates": "débits des classes",
                         "window_closed": "fenêtre fermée pour le reste du jour", "classes_blocked": "toutes les classes exclues ou arrêtées",
                         "none": "aucune limite"}
CAPACITY_LIMITER_LABELS = {"class_cap": "plafond", "rate": "débit", "excluded": "exclue", "reputation_stopped": "arrêtée (fusible)",
                           "window_closed": "fenêtre fermée", "none": "sans limite"}


def _fmt_capacity(pl):
    """Capacité du jour (lot 6) : somme des classes bornée par les portes de profil, configurée et utile."""
    c = pl.get("capacity") or {}
    if not c.get("applicable"):
        return []
    cfg, use = c.get("configured"), c.get("useful")
    out = []
    head = f"    capacité du jour : {cfg if cfg is not None else 'illimitée'}"
    if cfg is not None:
        head += f" (envoyés {c.get('sent', 0)} + reste {c.get('remaining_configured')})"
    if c.get("stock_known") and use is not None and cfg is not None and use != cfg:
        head += f" · utile {use} (stock dû insuffisant, {c.get('unusable')} inutilisables"
        head += f", surtout {c['stock_limiting_class']})" if c.get("stock_limiting_class") else ")"
    elif not c.get("stock_known"):
        head += " · stock dû non mesuré"
    out.append(head)
    lim = CAPACITY_LIMIT_LABELS.get(c.get("limiting"), c.get("limiting"))
    out.append(f"      limite : {lim}" + (f" (surtout {c['limiting_class']})" if c.get("limiting_class") else "")
               + (f" · somme des classes {c.get('sum_remaining')} restant" if c.get("sum_remaining") is not None else "")
               + (f" · plafond plat {c['flat_cap']} (facultatif)" if c.get("flat_cap") else " · aucun plafond plat"))
    if c.get("window_minutes_left") is not None and (pl.get("window") or {}).get("configured"):
        out.append(f"      fenêtre : {c['window_minutes_left']} min restantes sur {c.get('window_minutes_full')}"
                   + (f" · journée type {c['full_day_configured']}" if c.get("full_day_configured") is not None else ""))
    out.append("      par fournisseur : configuré / utile / envoyé / reste · limite")
    for k in sorted(pl.get("classes") or [], key=lambda x: -(x.get("capacity_configured") if x.get("capacity_configured") is not None else 10**9)):
        cc, cu = k.get("capacity_configured"), k.get("capacity_useful")
        rest = None if cu is None else max(0, cu - k.get("sent_today", 0))
        out.append(f"        {k['class']:<19} {'∞' if cc is None else cc:>5} / {'∞' if cu is None else cu:>5} / {k.get('sent_today', 0):>4} / {'∞' if rest is None else rest:>4}"
                   f" · {CAPACITY_LIMITER_LABELS.get(k.get('capacity_limiter'), k.get('capacity_limiter') or '')}"
                   + (f" · stock {k['stock']}" if k.get("stock") is not None else ""))
    return out


def _fmt_age(seconds):
    """Âge lisible : 45 s, 12 min, 2 h 30, 3 j."""
    s = int(seconds or 0)
    if s < 60:
        return f"{s} s"
    if s < 3600:
        return f"{s // 60} min"
    if s < 86400:
        h, m = divmod(s // 60, 60)
        return f"{h} h {m:02d}" if m else f"{h} h"
    return f"{s // 86400} j"


REPLY_FORWARD_STALE_SECONDS = 2 * 3600


def format_reply_forward_lines(rf):
    """Lignes de suivi de la redirection des réponses d'un profil (fonction pure, testée). rf = bloc
    `reply_forward` de l'overview, ou None. Un compteur illisible est dit tel quel, jamais présenté comme zéro."""
    if not rf:
        return []
    if not rf.get("stats_known"):
        return ["    copies      : compteurs ILLISIBLES (le journal n'a pas pu être lu) : ne pas lire comme « zéro »"]
    waiting, failed, deferred = int(rf.get("waiting") or 0), int(rf.get("failed_7d") or 0), int(rf.get("deferred") or 0)
    line = (f"    copies      : {rf.get('sent_24h', 0)} envoyées (24 h) · {waiting} en attente "
            f"({rf.get('pending', 0)} en cours, {rf.get('retry', 0)} à rejouer, {deferred} reportées par le plafond) · "
            f"{failed} en échec (7 j" + (f", classe dominante {rf['dominant_error_class']}" if rf.get("dominant_error_class") else "") + ")")
    out = [line]
    age = int(rf.get("oldest_unsent_age_seconds") or 0)
    if waiting:
        out.append(f"                  plus ancienne non envoyée : il y a {_fmt_age(age)}")
    if age >= REPLY_FORWARD_STALE_SECONDS and waiting:
        out.append("    ⚠️  copies BLOQUÉES depuis plus de 2 h : regarde la classe d'erreur (auth = mot de passe SMTP, smtp_4xx/network = serveur), "
                   "ou relève --reply-forward-daily-cap si elles sont reportées par le plafond")
    if failed:
        out.append(f"    ⚠️  {failed} copie(s) ABANDONNÉE(S) sur 7 j : la réponse du prospect n'a PAS atteint le client, à lui transmettre à la main")
    if deferred:
        out.append(f"    ℹ️  {deferred} copie(s) reportée(s) : plafond {rf.get('daily_cap')} par 24 h atteint, elles partent dès qu'une place se libère "
                   "(pour libérer plus vite : integrations:cold --id <profil> --reply-forward-daily-cap N)")
    return out


def format_profiles_overview(d):
    """Rendu lisible de /api/veridian/emailProfiles.overview (fonction pure, testée)."""
    L = []
    t = d.get("totals") or {}
    cap = t.get("commercial_capacity_today")
    L.append(f"Profils d'envoi, jour {d.get('date')} (UTC), fuseau {d.get('timezone') or 'non défini'}")
    L.append(f"  commercial : {t.get('commercial_sent_today', 0)} envoyés"
             + (f" sur {cap} de capacité" if cap is not None else " (capacité totale inconnue : un profil actif n'a aucun plafond)")
             + (f", dont {t['commercial_useful_capacity_today']} utiles (stock dû)" if t.get("commercial_useful_capacity_today") is not None else "")
             + f", {t.get('active_commercial_profiles', 0)} profil(s) actif(s), {t.get('paused_profiles', 0)} en pause"
             + f" · transactionnel : {t.get('transactional_sent_today', 0)} envoyés")
    for c in d.get("usage_conflicts") or []:
        L.append(f"  ⚠️  VIOLATION : le profil {c} est à la fois dans la rotation commerciale ET transactionnel")
    for p in d.get("profiles") or []:
        pl = p.get("plan") or {}
        usage = {"commercial": "commercial", "transactional": "transactionnel"}.get(p.get("usage"), "non assigné")
        flags = [usage, p.get("type") or p.get("kind")]
        if p.get("usage") == "commercial":
            flags.append("en rotation" if p.get("in_rotation") else "HORS rotation")
        flags.append(f"vérifié {str(p.get('verified_at'))[:10]}" if p.get("verified") else "NON vérifié")
        if p.get("paused"):
            flags.append("EN PAUSE")
        L.append("")
        L.append(f"● {p.get('name')}  [{' · '.join(str(x) for x in flags)}]  id {p.get('integration_id')}")
        senders = ", ".join(x["email"] + (" (défaut)" if x.get("is_default") else "") for x in p.get("senders") or [])
        L.append(f"    expéditeurs : {senders or 'aucun'}")
        rf = p.get("reply_forward_to") or []
        rfo = p.get("reply_forward")
        L.append("    réponses    : " + (f"copie vers {', '.join(rf)}" + (f" (plafond {rfo['daily_cap']} par 24 h)" if rfo else "") if rf else "aucune redirection"))
        L.extend(format_reply_forward_lines(rfo))
        ib = p.get("return_inbox")
        L.append("    IMAP lié    : " + (f"{ib['name']} ({ib['address']}, id {ib['integration_id']})"
                                          + (f", partagé avec {len(ib['linked_profiles']) - 1} autre(s) profil(s)" if len(ib.get('linked_profiles') or []) > 1 else "")
                                          if ib else "aucun (retours détectés par les boîtes globales du workspace)"))
        L.extend(format_inbox_reading(ib))
        if not pl.get("applicable"):
            L.append(f"    envoyés aujourd'hui : {pl.get('sent_today', 0)}"
                     + ("  (transactionnel : aucune porte commerciale, jamais plafonné par le worker)" if p.get("usage") == "transactional" else ""))
            continue
        L.extend(_fmt_capacity(pl))
        dc = pl.get("daily_cap_today")
        L.append("    plafond du jour : " + (f"{dc}  (porte limitante : {GATE_LABELS.get(pl.get('limiting_gate'), pl.get('limiting_gate'))}"
                                            + (f", {pl['limiting_detail']}" if pl.get("limiting_detail") else "") + ")"
                                            if dc is not None else "aucun plafond configuré"))
        rem = pl.get("remaining_today")
        L.append(f"    envoyés {pl.get('sent_today', 0)} · réservés {pl.get('reserved_today', 0)}"
                 + (f" · reste {rem} (porte la plus proche : {GATE_LABELS.get(pl.get('remaining_gate'), pl.get('remaining_gate'))})" if rem is not None else ""))
        for g in pl.get("gates") or []:
            L.append(f"      - {GATE_LABELS.get(g['name'], g['name'])}: {g['used']}/{g['cap']} ({g.get('detail', '')})")
        w = pl.get("window") or {}
        if w.get("configured"):
            days = ",".join(str(x) for x in (w.get("days") or []))
            L.append(f"    fenêtre : {'ouverte' if w.get('open_now') else 'FERMÉE'} (jours {days}, {w.get('start_hour')}h-{w.get('end_hour')}h {w.get('timezone')}, source {w.get('source')})"
                     + ("" if w.get("open_now") else f", réouverture {w.get('next_open_at')}"))
        else:
            L.append("    fenêtre : aucune (envoi 24/7)")
        wu = pl.get("warmup") or {}
        if wu.get("active"):
            L.append(f"    chauffe : jour {wu.get('day')}/{wu.get('of')}, plafond {wu.get('cap_today')}")
        if pl.get("excluded_classes"):
            L.append(f"    classes exclues : {', '.join(pl['excluded_classes'])}")
        if pl.get("complaints_7d"):
            L.append(f"    fusible : {pl['complaints_7d']} plainte(s) sur 7 j, domaine ralenti ÷{pl.get('domain_slowdown_factor')} (jamais arrêté)")
        L.append(f"    origine des tables : plafonds par classe = {pl.get('class_caps_source')}, débits par classe = {pl.get('class_rates_source')}; "
                 f"cadence technique {pl.get('native_rate_per_min')}/min")
        notable = [c for c in pl.get("classes") or [] if _class_is_notable(c)]
        if notable:
            L.append("    par classe :")
            L.extend(_fmt_classes_line(c) for c in notable)
        if pl.get("sendable_now"):
            ok = sum(1 for c in pl.get("classes") or [] if c.get("sendable_now"))
            L.append(f"    ▶ envoie maintenant : oui ({ok} classe(s) ouvertes)")
        else:
            why = ", ".join(BLOCK_LABELS.get(b, b) for b in pl.get("blocked_by") or []) or "toutes les classes bloquées"
            L.append(f"    ▶ envoie maintenant : NON ({why})")
    gi = d.get("global_inboxes") or []
    if gi:
        L.append("")
        L.append("Boîtes de retour globales du workspace (liées à aucun profil) :")
        for ib in gi:
            L.append(f"  - {ib['name']} ({ib['address']}, id {ib['integration_id']})")
    return "\n".join(L)


def _fetch_overview(a):
    jwt = apikey_for(a.env, a.workspace)
    return call_jwt(a.env, "GET", "/api/veridian/emailProfiles.overview", jwt, params={"workspace_id": a.workspace})


def cmd_profiles_overview(a):
    st, data = _fetch_overview(a)
    if st != 200 or not isinstance(data, dict):
        out(st, data)
        return
    if a.json:
        print(json.dumps(data, indent=2, ensure_ascii=False))
    else:
        print(format_profiles_overview(data))


def compute_profile_gaps(data):
    """Pure : à partir du JSON de profiles:overview, par profil commercial actif et par classe : configurée, utile (stock),
    envoyée aujourd'hui, habituel (envoyé sur 7 jours / 5 jours ouvrés). Une classe MANQUE quand sa capacité configurée dépasse
    ce que le stock permet (cause « stock ») ; elle est ABSENTE quand elle envoyait avant (7 j) et n'a plus de stock du tout.
    Rend une liste de profils avec un résumé et des actions chiffrées (contacts à inscrire par classe)."""
    res = []
    for p in (data.get("profiles") or []):
        pl = p.get("plan") or {}
        if p.get("usage") != "commercial" or p.get("paused") or not p.get("in_rotation", True):
            continue
        rows, manque, absentes = [], 0, []
        for c in (pl.get("classes") or []):
            if c.get("excluded"):
                continue
            conf = int(c.get("capacity_configured") or 0)
            util = int(c.get("capacity_useful") or 0)
            sent = int(c.get("sent_today") or 0)
            hab = round(int(c.get("sent_7d") or 0) / 5.0, 1)
            stock = int(c.get("stock") or 0)
            cause = ("plafond atteint" if c.get("blocked_by") == "class_cap" and stock == 0 and sent >= conf > 0
                     else "ralentie" if int(c.get("slowdown_factor") or 1) > 1
                     else "stock insuffisant" if util < conf else "")
            short = max(0, conf - util)
            if short:
                manque += short
            if hab >= 1 and stock == 0 and sent < conf and util == 0:
                absentes.append(c["class"])
            rows.append({"class": c["class"], "configuree": conf, "utile": util, "envoyee": sent, "stock": stock,
                         "habituel_par_jour": hab, "manque": short, "cause": cause,
                         "a_inscrire": short * 3 if short else 0})
        conf_t = sum(r["configuree"] for r in rows)
        util_t = sum(r["utile"] for r in rows)
        res.append({"profil": p.get("name"), "plafond_du_jour": pl.get("daily_cap_today"), "envoyes": pl.get("sent_today"),
                    "configuree_totale": conf_t, "utile_totale": util_t, "manque_total": manque,
                    "classes_absentes": absentes, "classes": rows})
    return res


def format_profile_gaps(res):
    lines = []
    for r in res:
        pct = round(100 * r["utile_totale"] / r["configuree_totale"]) if r["configuree_totale"] else 0
        lines.append("● %s : plafond du jour %s, envoyés %s, capacité utile %s/%s (%s %%), manque %s envois faute de stock"
                     % (r["profil"], r["plafond_du_jour"], r["envoyes"], r["utile_totale"], r["configuree_totale"], pct, r["manque_total"]))
        if r["classes_absentes"]:
            lines.append("  classes ABSENTES (envoyaient avant, plus de stock) : " + ", ".join(r["classes_absentes"]))
        lines.append("  %-20s %6s %6s %6s %6s %8s  %s" % ("classe", "config", "utile", "envoy", "stock", "habituel", "à inscrire (≈3 j)"))
        for c in sorted(r["classes"], key=lambda c: -c["manque"]):
            if c["configuree"] or c["envoyee"]:
                lines.append("  %-20s %6d %6d %6d %6d %8.1f  %s%s" % (c["class"], c["configuree"], c["utile"], c["envoyee"], c["stock"],
                             c["habituel_par_jour"], c["a_inscrire"] or "", ("  (%s)" % c["cause"]) if c["cause"] else ""))
    return "\n".join(lines)


def cmd_profiles_gaps(a):
    st, data = _fetch_overview(a)
    if st != 200 or not isinstance(data, dict):
        out(st, data)
        return
    res = compute_profile_gaps(data)
    if a.json:
        print(json.dumps(res, indent=2, ensure_ascii=False))
    else:
        print(format_profile_gaps(res))


def _patch_email_profile(a, mutate):
    """Lit l'intégration email, applique mutate(provider), renvoie le provider COMPLET
    (updateIntegration remplace tout, comme integrations:cold). OWNER-ONLY."""
    jwt = owner_jwt(a.env, a.workspace)
    wsd = _workspace_get(a.env, a.workspace, jwt)
    w = wsd.get("workspace", wsd)
    integ = next((i for i in (w.get("integrations") or []) if i.get("id") == a.id), None)
    if not integ:
        die(f"intégration {a.id} introuvable dans {a.workspace}")
    if integ.get("type") != "email":
        die(f"{a.id} n'est pas un profil d'envoi (type {integ.get('type')}).")
    prov = dict(integ.get("email_provider") or integ.get("provider") or {})
    mutate(prov, w)
    body = {"workspace_id": a.workspace, "integration_id": a.id, "name": integ.get("name"), "provider": prov}
    out(*call_jwt(a.env, "POST", "/api/workspaces.updateIntegration", jwt, body=body))


def cmd_profiles_link_imap(a):
    scope = getattr(a, "scope", None)
    if bool(a.imap) and bool(a.none):
        die("--imap et --none s'excluent.")
    if not a.imap and not a.none and not scope:
        die("donne --imap <id de l'intégration IMAP>, OU --none pour retirer le lien, OU --scope pour changer la portée de la boîte liée.")

    def mutate(prov, w):
        if a.none:
            prov.pop("veridian_return_imap_integration_id", None)
            prov.pop("veridian_return_imap_scope", None)
            return
        if a.imap:
            target = next((i for i in (w.get("integrations") or []) if i.get("id") == a.imap), None)
            if not target or target.get("type") != "imap":
                die(f"{a.imap} n'est pas une intégration IMAP de {a.workspace} (le serveur refuserait en 400).")
            prov["veridian_return_imap_integration_id"] = a.imap
        if scope in ("replies", "all"):
            # « all » se dit explicitement : une boîte personnelle (Gmail entière...) ne garde sinon que les réponses (24/11/2026).
            prov["veridian_return_imap_scope"] = scope
    _patch_email_profile(a, mutate)


def _profile_admin_call(a, route, extra=None):
    """Lot 4 : usage et pause passent par l'API dédiée (une écriture, règles côté
    serveur), plus par updateIntegration. Droit requis : workspace:write."""
    jwt = apikey_for(a.env, a.workspace)
    body = {"workspace_id": a.workspace, "integration_id": a.id}
    body.update(extra or {})
    out(*call_jwt(a.env, "POST", route, jwt, body=body))


def cmd_profiles_set_usage(a):
    # 02/12/2026 (incident client) : jamais de déplacement silencieux. Le serveur refuse et nomme le profil
    # qui tient le rôle, ou la pause ; ces drapeaux sont les confirmations explicites.
    extra = {"usage": a.usage}
    if a.remplacer_transactionnel:
        extra["replace_transactional"] = True
    if a.jour_et_nuit:
        extra["always_open"] = True
    if a.remplacer_defaut:
        extra["replace_default"] = True
    if a.reprendre:
        extra["resume"] = True
    _profile_admin_call(a, "/api/veridian/emailProfiles.setUsage", extra)


def cmd_profiles_pause(a):
    _profile_admin_call(a, "/api/veridian/emailProfiles.pause")


def cmd_profiles_resume(a):
    _profile_admin_call(a, "/api/veridian/emailProfiles.resume")


GMAIL_APP_PASSWORD_URL = "https://myaccount.google.com/apppasswords"


def read_secret_input(secret_file=None, from_stdin=False, label="secret"):
    """Lit un secret sur stdin ou dans un fichier. Jamais en argument de ligne de commande
    (visible dans `ps` et l'historique du shell). Retire seulement le saut de ligne final.
    Sur un terminal, la saisie est masquée (getpass). Le secret n'est ni affiché ni loggé."""
    if secret_file and from_stdin:
        die(f"{label} : --secret-stdin et --secret-file sont exclusifs.")
    if secret_file:
        path = Path(secret_file).expanduser()
        try:
            if os.name == "posix" and path.stat().st_mode & 0o077:
                print(f"⚠ {path} est lisible par d'autres utilisateurs (chmod 600 recommandé).", file=sys.stderr)
            value = path.read_text(encoding="utf-8")
        except OSError as exc:
            die(f"{label} : fichier illisible ({exc.strerror or 'erreur'}).")
    elif from_stdin:
        if sys.stdin.isatty():
            value = getpass.getpass(f"{label} (saisie masquée) : ")
        else:
            value = sys.stdin.read()
    else:
        die(f"{label} : --secret-stdin ou --secret-file est requis (jamais en argument).")
    value = value.rstrip("\r\n")
    if not value:
        die(f"{label} vide.")
    return value


def redact_secrets(payload, secrets):
    """Masque toute occurrence d'un secret dans une réponse avant affichage."""
    text = json.dumps(payload, ensure_ascii=False)
    for secret in secrets:
        if secret:
            text = text.replace(json.dumps(secret, ensure_ascii=False)[1:-1], "***")
    return json.loads(text)


def build_profile_create_body(a, secret, imap_secret=None):
    """Corps de POST /api/veridian/emailProfiles.create. Pur : testable sans réseau."""
    if a.type == "gmail-app-password":
        body = {
            "workspace_id": a.workspace, "type": "gmail_app_password", "name": a.name,
            "sender_email": a.from_email, "sender_name": a.from_name or a.from_email,
            # Google affiche le mot de passe d'application en quatre groupes séparés par des espaces.
            "app_password": "".join(secret.split()),
            "gmail_account_type": a.account_type or "personal",
        }
        if a.daily_cap:
            body["profile_daily_cap"] = a.daily_cap
        return body
    if not (a.host and a.user):
        die("--type smtp exige --host et --user (et --port, 587 par défaut).")
    body = {
        "workspace_id": a.workspace, "type": "smtp_imap", "name": a.name,
        "sender_email": a.from_email, "sender_name": a.from_name or a.from_email,
        "smtp": {"host": a.host, "port": a.port or 587, "use_tls": not a.no_tls,
                 "username": a.user, "password": secret},
    }
    if a.imap_host:
        body["imap"] = {"host": a.imap_host, "port": a.imap_port or 993, "use_tls": True,
                        "username": a.imap_user or a.user,
                        "password": imap_secret if imap_secret else secret,
                        "folder": a.imap_folder or "INBOX"}
    return body


def cmd_profiles_create(a):
    """Crée un profil d'envoi (et sa boîte IMAP de retour) en une seule écriture serveur."""
    secret = read_secret_input(a.secret_file, a.secret_stdin, "secret du profil")
    imap_secret = None
    if getattr(a, "imap_secret_file", None):
        imap_secret = read_secret_input(a.imap_secret_file, False, "secret IMAP")
    body = build_profile_create_body(a, secret, imap_secret)
    secrets = [secret, imap_secret, body.get("app_password")]
    if a.dry_run:
        print(json.dumps(redact_secrets(body, secrets), indent=2, ensure_ascii=False))
        return
    jwt = owner_jwt(a.env, a.workspace)
    status, payload = call_jwt(a.env, "POST", "/api/veridian/emailProfiles.create", jwt, body=body)
    out(status, redact_secrets(payload, secrets))


def cmd_profiles_gmail_accounts(a):
    """Les Gmail reliés au Hub de la personne, la limite de son plan et le profil de l'espace qui emploie chacun."""
    q = urllib.parse.urlencode({"workspace_id": a.workspace})
    status, payload = call_jwt(a.env, "GET", "/api/veridian/emailProfiles.gmailAccounts?" + q, owner_jwt(a.env, a.workspace))
    out(status, payload)


def cmd_profiles_disconnect_gmail(a):
    """Révoque au Hub le jeton Google d'un profil Gmail (Hub) ; supprimer ensuite le profil (integrations:delete)."""
    body = {"workspace_id": a.workspace, "integration_id": a.id}
    status, payload = call_jwt(a.env, "POST", "/api/veridian/emailProfiles.disconnectGmail", owner_jwt(a.env, a.workspace), body=body)
    out(status, payload)


def cmd_profiles_use_sending_password(a):
    """Le serveur essaie UNE fois de lire la boîte avec le mot de passe d'envoi du même compte ; refusé ou muet, rien ne change (fiche 123)."""
    body = {"workspace_id": a.workspace, "integration_id": a.imap}
    status, payload = call_jwt(a.env, "POST", "/api/veridian/emailProfiles.useSendingPassword", owner_jwt(a.env, a.workspace), body=body)
    out(status, payload)


def cmd_profiles_read_gmail(a):
    """Lit aussi les réponses dans un Gmail relié au Hub, sur le MÊME profil (fiche 112). Sans secret : rattache la boîte que l'espace lit déjà."""
    secret = read_secret_input(a.secret_file, a.secret_stdin, "mot de passe d'application") if (a.secret_file or a.secret_stdin) else ""
    password = "".join(secret.split())
    body = {"workspace_id": a.workspace, "integration_id": a.id, "app_password": password}
    status, payload = call_jwt(a.env, "POST", "/api/veridian/emailProfiles.readGmail", owner_jwt(a.env, a.workspace), body=body)
    out(status, redact_secrets(payload, [secret, password]))


def format_inbox_reading(ib):
    """Ligne « lecture » d'une boîte de retour (champ reading de l'overview ; absent d'un serveur plus ancien)."""
    r = (ib or {}).get("reading")
    if not r:
        return []
    depuis = f"depuis le {r['last_ok_at'][:16].replace('T', ' ')} UTC" if r.get("last_ok_at") else "jamais lue"
    peut = r.get("sending_profile_id") and r.get("password_differs")
    etat = r.get("state")
    if etat == "refused":
        geste = (f"profiles:use-sending-password <ws> --imap {ib['integration_id']} (même compte, autre mot de passe à l'envoi)" if peut
                 else "le client saisit un nouveau mot de passe (Profils d'envoi > Modifier cette boîte)")
        return [f"    🔴 LECTURE REFUSÉE {depuis} : réponses et rebonds invisibles. Réparer : {geste}"]
    if etat == "failing":
        return [f"    🔴 BOÎTE INJOIGNABLE {depuis} : réponses et rebonds invisibles. Vérifier l'hôte et le port"]
    lignes = {"checking": ["    lecture     : réglage changé, prochaine relève dans quelques minutes"], "unknown": ["    lecture     : NON MESURÉE"]}.get(etat, [])
    if peut:
        lignes.append("    ⚠ mots de passe de lecture et d'envoi différents pour ce même compte : en révoquer un demande de changer les deux réglages")
    return lignes


# ---- Espace as code (15/12/2026, brief CLI/API/doc, fiche 111) -----------------------------------------------
# `notifuse-admin appliquer <fichier.yaml|json> [--a-blanc]` : listes, modèles et profils d'envoi d'un espace décrits
# dans un fichier, rejouable (ne crée que ce qui manque). Un fichier faux est refusé AVANT le premier appel réseau.
# Les secrets des profils ne sont jamais dans le fichier : `secret_fichier` pointe un fichier 0600 lu à l'application.
# L'espace existe déjà (il naît au Hub) ; le fichier d'un vrai client vit dans son dossier, jamais dans un dépôt d'app.
APPLIQUER_CLES = {"espace", "listes", "modeles", "profils"}
APPLIQUER_LISTE = {"id", "nom", "description", "double_optin", "public"}
APPLIQUER_MODELE = {"id", "nom", "categorie", "sujet", "mjml", "texte"}
APPLIQUER_PROFIL = {"nom", "type", "expediteur", "nom_expediteur", "hote", "port", "utilisateur", "secret_fichier",
                    "sans_tls", "imap_hote", "imap_port", "plafond_jour", "type_compte"}
APPLIQUER_CATEGORIES = {"marketing", "transactional", "welcome", "opt_in", "unsubscribe", "bounce", "blocklist", "other"}


def lire_espace_as_code(chemin):
    """Lit et valide le fichier (YAML ou JSON). Pur, sans réseau : toute faute -> liste d'erreurs, rien n'est appliqué."""
    try:
        texte = open(chemin, encoding="utf-8").read()
    except OSError as e:
        return None, [f"fichier illisible : {e}"]
    if chemin.endswith((".yaml", ".yml")):
        try:
            import yaml
        except ImportError:
            return None, ["PyYAML absent : fournir le fichier en JSON"]
        try:
            d = yaml.safe_load(texte)
        except yaml.YAMLError as e:
            return None, [f"YAML invalide : {e}"]
    else:
        try:
            d = json.loads(texte)
        except ValueError as e:
            return None, [f"JSON invalide : {e}"]
    if not isinstance(d, dict):
        return None, ["le fichier doit décrire un objet (espace, listes, modeles, profils)"]
    err = []
    if set(d) - APPLIQUER_CLES:
        err.append(f"clés inconnues : {', '.join(sorted(set(d) - APPLIQUER_CLES))}")
    if not str(d.get("espace") or "").strip():
        err.append("« espace » (id de l'espace Mail) obligatoire")
    for sect, permis, requis in (("listes", APPLIQUER_LISTE, ("id", "nom")), ("modeles", APPLIQUER_MODELE, ("id", "nom", "sujet")),
                                  ("profils", APPLIQUER_PROFIL, ("nom", "type", "expediteur", "secret_fichier"))):
        items = d.get(sect) or []
        if not isinstance(items, list):
            err.append(f"« {sect} » doit être une liste")
            continue
        vus = set()
        for i, it in enumerate(items):
            ou = f"{sect}[{i}]"
            if not isinstance(it, dict):
                err.append(f"{ou} : objet attendu")
                continue
            if set(it) - permis:
                err.append(f"{ou} : champs inconnus {', '.join(sorted(set(it) - permis))}")
            for r in requis:
                if not str(it.get(r) or "").strip():
                    err.append(f"{ou} : « {r} » obligatoire")
            # Règles du serveur reprises ici pour refuser AVANT le réseau (15/12 en prod : nom de modèle > 32 -> 400 à mi-course).
            # internal/domain/list.go (id alphanumérique <= 32, nom <= 255) et template.go (id [A-Za-z0-9_-] <= 32, nom <= 32).
            iid, nom = str(it.get("id") or ""), str(it.get("nom") or "")
            if sect == "listes" and iid and not (iid.isascii() and iid.isalnum() and len(iid) <= 32):
                err.append(f"{ou} : id « {iid} » : lettres et chiffres seulement, 32 au plus")
            if sect == "listes" and len(nom) > 255:
                err.append(f"{ou} : nom de plus de 255 caractères")
            if sect == "modeles" and iid and not re.fullmatch(r"[A-Za-z0-9_-]{1,32}", iid):
                err.append(f"{ou} : id « {iid} » : lettres, chiffres, _ et -, 32 au plus")
            if sect == "modeles" and len(nom) > 32:
                err.append(f"{ou} : nom de {len(nom)} caractères, 32 au plus (limite du serveur)")
            cle = it.get("id") or it.get("nom")
            if cle in vus:
                err.append(f"{ou} : « {cle} » en double")
            vus.add(cle)
            if sect == "modeles":
                if bool(it.get("mjml")) == bool(it.get("texte")):
                    err.append(f"{ou} : exactement un de « mjml » ou « texte »")
                if it.get("categorie", "marketing") not in APPLIQUER_CATEGORIES:
                    err.append(f"{ou} : catégorie « {it.get('categorie')} » inconnue ({', '.join(sorted(APPLIQUER_CATEGORIES))})")
            if sect == "profils":
                if it.get("type") not in ("smtp", "gmail-app-password"):
                    err.append(f"{ou} : type « {it.get('type')} » (smtp ou gmail-app-password)")
                if it.get("type") == "smtp" and not (it.get("hote") and it.get("utilisateur")):
                    err.append(f"{ou} : un profil smtp exige « hote » et « utilisateur »")
                sf = os.path.expanduser(str(it.get("secret_fichier") or ""))
                if sf and not os.path.isfile(sf):
                    err.append(f"{ou} : secret_fichier introuvable ({sf})")
    return d, err


def _modele_corps(espace, m):
    """Corps de templates.create : mode code (MJML source), le texte brut emballé dans un MJML minimal."""
    if m.get("mjml"):
        source, texte = m["mjml"], None
    else:
        import html as _h
        texte = m["texte"]
        corps = "<br/>".join(_h.escape(l) for l in texte.splitlines())
        source = f"<mjml><mj-body><mj-section><mj-column><mj-text>{corps}</mj-text></mj-column></mj-section></mj-body></mjml>"
    email = {"subject": m["sujet"], "editor_mode": "code", "mjml_source": source}
    if texte:
        email["text"] = texte
    return {"workspace_id": espace, "id": m["id"], "name": m["nom"], "channel": "email",
            "category": m.get("categorie", "marketing"), "email": email}


def _appliquer_valider(a):
    """Appelée par main() AVANT tout réseau : le fichier est lu et validé, ou refusé (code 1)."""
    d, err = lire_espace_as_code(a.fichier)
    if err:
        for e in err:
            print(f"✗ {e}", file=sys.stderr)
        die(f"fichier refusé ({len(err)} faute(s)), rien n'a été appliqué.")
    a.description = d


def cmd_appliquer(a):
    d = getattr(a, "description", None)
    if d is None:
        _appliquer_valider(a)
        d = a.description
    ws = str(d["espace"]).strip()
    etapes = []

    def etape(quoi, etat, detail=""):
        etapes.append({"etape": quoi, "etat": etat, "detail": detail})
        print(f"  {etat:<10} {quoi}{(' : ' + detail) if detail else ''}", file=sys.stderr)

    print(f"# appliquer {a.fichier} -> espace {ws} ({a.env}){' — À BLANC, rien ne sera écrit' if a.a_blanc else ''}", file=sys.stderr)
    st, w = app_call(a.env, "workspaces.get", ws, params={"id": ws}, method="GET")
    if st != 200:
        die(f"espace {ws} illisible (HTTP {st}) : il naît au Hub, le créer d'abord.", code=2)
    noms_profils = {i.get("name") for i in ((w.get("workspace") or w).get("integrations") or [])}

    for l in d.get("listes") or []:
        quoi = f"liste {l['id']}"
        st, _ = app_call(a.env, "lists.get", ws, params={"id": l["id"]}, method="GET")
        if st == 200:
            etape(quoi, "deja")
            continue
        if a.a_blanc:
            etape(quoi, "a_faire")
            continue
        body = {"id": l["id"], "name": l["nom"], "description": l.get("description") or "",
                "is_double_optin": bool(l.get("double_optin")), "is_public": bool(l.get("public"))}
        st, p = app_call(a.env, "lists.create", ws, body=body, method="POST")
        etape(quoi, "fait" if st in (200, 201) else "echec", "" if st in (200, 201) else f"HTTP {st} {str(p)[:160]}")

    # Modèles : la liste visible fait foi. templates.get (amont) rend aussi un modèle supprimé (suppression logique, lecture
    # sans filtre deleted_at, vu le 15/12 en prod) : il passerait pour « deja ».
    modeles_visibles = set()
    if d.get("modeles"):
        st, tl = app_call(a.env, "templates.list", ws, method="GET")
        if st != 200:
            die(f"modèles de l'espace illisibles (HTTP {st}).", code=2)
        modeles_visibles = {t.get("id") for t in (tl.get("templates") or [])}
    for m in d.get("modeles") or []:
        quoi = f"modèle {m['id']}"
        if m["id"] in modeles_visibles:
            etape(quoi, "deja")
            continue
        if a.a_blanc:
            etape(quoi, "a_faire")
            continue
        body = _modele_corps(ws, m)
        garde_phrases_texte(json.dumps(body, ensure_ascii=False), "le modèle à créer")
        st, p = app_call(a.env, "templates.create", ws, body=body, method="POST")
        etape(quoi, "fait" if st in (200, 201) else "echec", "" if st in (200, 201) else f"HTTP {st} {str(p)[:160]}")

    for pr in d.get("profils") or []:
        quoi = f"profil {pr['nom']}"
        if pr["nom"] in noms_profils:
            etape(quoi, "deja")
            continue
        if a.a_blanc:
            etape(quoi, "a_faire")
            continue
        secret = read_secret_input(os.path.expanduser(pr["secret_fichier"]), False, f"secret du profil {pr['nom']}")
        ns = argparse.Namespace(
            type=pr["type"], workspace=ws, name=pr["nom"], from_email=pr["expediteur"], from_name=pr.get("nom_expediteur"),
            account_type=pr.get("type_compte"), daily_cap=pr.get("plafond_jour"), host=pr.get("hote"), user=pr.get("utilisateur"),
            port=pr.get("port"), no_tls=bool(pr.get("sans_tls")), imap_host=pr.get("imap_hote"), imap_port=pr.get("imap_port"),
            imap_user=None, imap_folder=None)
        body = build_profile_create_body(ns, secret)
        st, p = call_jwt(a.env, "POST", "/api/veridian/emailProfiles.create", owner_jwt(a.env, ws), body=body)
        p = redact_secrets(p, [secret, body.get("app_password")])
        etape(quoi, "fait" if st in (200, 201) else "echec", "" if st in (200, 201) else f"HTTP {st} {str(p)[:160]}")

    compte = {e: sum(x["etat"] == e for x in etapes) for e in ("fait", "deja", "a_faire", "en_attente", "echec")}
    print(json.dumps({"espace": ws, "a_blanc": a.a_blanc, "bilan": compte, "etapes": etapes}, indent=2, ensure_ascii=False))
    sys.exit(1 if compte["echec"] else 0)


def cmd_prospection_stats(a):
    jwt = apikey_for(a.env, a.workspace)
    out(*call_jwt(a.env, "GET", "/api/veridian/prospection.stats", jwt,
                  params={"workspace_id": a.workspace, "start": a.start, "end": a.end}))


# ---- L3 (29/10/2026) : politique d'envoi et stock -----------------------------
# policy:show     = GET  /api/veridian/policy.get            (workspace:read)
# policy:set      = POST /api/veridian/policy.set            (workspace:write)
# policy:reset    = POST /api/veridian/policy.reset          (workspace:write)
# policy:priority = GET|POST /api/veridian/policy.priority.* (campagnes et automations, lecture / écriture)
# Les règles par défaut sont des DONNÉES du serveur (catalogue de presets) : le CLI n'en recopie aucune.
_POLICY_RULES = ("daily_cap", "rate_per_min", "warmup_share", "slowdown_threshold")


def _fr_num(x, decimals=1):
    s = ("%.*f" % (decimals, x)).rstrip("0").rstrip(".") if decimals else "%d" % round(x)
    return s.replace(".", ",")


def _fr_pct(x):
    return _fr_num(x * 100, 1) + " %"


def _fr_rate(per_min):
    if per_min >= 1:
        return _fr_num(per_min, 1) + " mails/min"
    return "1 mail/" + _fr_num(1 / per_min, 1) + " min" if per_min > 0 else "non bridée"


def format_policy(view, explain=False):
    """Pure : tableau lisible de policy.get. Une valeur surchargée pour ce workspace porte un « * » ;
    « masqué » signale qu'un profil pose sa propre valeur (la règle ne s'y applique pas)."""
    lines = []
    head = "%-20s %9s %-15s %8s %7s  %-20s" % ("classe", "plafond/j", "cadence", "chauffe", "seuil", "réponses (envois)")
    lines.append(head)
    for c in view.get("classes") or []:
        def mark(v):
            return "*" if v.get("source") == "workspace_override" else ""
        cap, rate, wu, th = c["daily_cap"], c["rate_per_min"], c["warmup_share"], c["slowdown_threshold"]
        obs = c.get("observed") or {}
        rr = obs.get("reply_rate")
        resp = ("%s (%d)" % (_fr_pct(rr), obs.get("sent", 0))) if rr is not None else "aucun envoi"
        if obs.get("basis") == "catalog" and rr is not None:
            resp += " cat."
        masked = " masqué: " + ", ".join(cap["shadowed_by"]) if cap.get("shadowed_by") else ""
        lines.append("%-20s %9s %-15s %8s %7s  %-20s%s" % (
            c["class"], str(cap["value"]) + mark(cap), _fr_rate(rate["value"]) + mark(rate),
            _fr_pct(wu["value"]) + mark(wu), _fr_pct(th["value"]) + mark(th), resp, masked))
        if explain:
            lines.append("    " + c.get("explanation", ""))
    lines.append("")
    lines.append("* = surchargé pour ce workspace (policy:set). Les autres valeurs sont les règles par défaut du catalogue du %s (%d surcharges)."
                 % (view.get("catalog_as_of", "?"), view.get("overrides", 0)))
    lines.append("cat. = réponses mesurées dans le catalogue (ce workspace n'a pas encore envoyé vers cette classe).")
    return "\n".join(lines)


def cmd_policy_show(a):
    jwt = apikey_for(a.env, a.workspace)
    st, data = call_jwt(a.env, "GET", "/api/veridian/policy.get", jwt,
                        params={"workspace_id": a.workspace, "class": getattr(a, "klass", None)})
    if st != 200 or not isinstance(data, dict) or a.json:
        out(st, data)
        return
    print(format_policy(data, explain=a.explain or bool(getattr(a, "klass", None))))


def cmd_policy_set(a):
    body = {"workspace_id": a.workspace, "class": a.klass}
    for flag, key in (("cap", "daily_cap"), ("rate", "rate_per_min"), ("warmup_share", "warmup_share"), ("threshold", "slowdown_threshold")):
        v = getattr(a, flag)
        if v is not None:
            body[key] = v
    if len(body) == 2:
        die("rien à poser : donne au moins --cap, --rate, --warmup-share ou --threshold.")
    if a.reason:
        body["reason"] = a.reason
    jwt = apikey_for(a.env, a.workspace)
    out(*call_jwt(a.env, "POST", "/api/veridian/policy.set", jwt, body=body))


def cmd_policy_reset(a):
    bad = [r for r in (a.rule or []) if r not in _POLICY_RULES]
    if bad:
        die("règle inconnue %s (attendu : %s)." % (", ".join(bad), ", ".join(_POLICY_RULES)))
    body = {"workspace_id": a.workspace, "class": a.klass}
    if a.rule:
        body["rules"] = a.rule
    jwt = apikey_for(a.env, a.workspace)
    out(*call_jwt(a.env, "POST", "/api/veridian/policy.reset", jwt, body=body))


# ---- Fiche 116 (24/12/2026) : pause d'un hébergeur destinataire par ses MX ---------------------
# mx:pause-list   = GET  /api/veridian/mxPause.list    (workspace:read)
# mx:pause-set    = POST /api/veridian/mxPause.set     (workspace:write)
# mx:pause-delete = POST /api/veridian/mxPause.delete  (workspace:write)
def cmd_mx_pause_list(a):
    jwt = apikey_for(a.env, a.workspace)
    out(*call_jwt(a.env, "GET", "/api/veridian/mxPause.list", jwt, params={"workspace_id": a.workspace}))


def cmd_mx_pause_set(a):
    body = {"workspace_id": a.workspace, "suffix": a.suffix}
    if a.reason:
        body["reason"] = a.reason
    jwt = apikey_for(a.env, a.workspace)
    out(*call_jwt(a.env, "POST", "/api/veridian/mxPause.set", jwt, body=body))


def cmd_mx_pause_delete(a):
    jwt = apikey_for(a.env, a.workspace)
    out(*call_jwt(a.env, "POST", "/api/veridian/mxPause.delete", jwt, body={"workspace_id": a.workspace, "suffix": a.suffix}))


# automation:daily-cap     = GET  /api/veridian/automations.dailyCap     (automations:read)
# automation:set-daily-cap = POST /api/veridian/automations.setDailyCap  (automations:write), parcours gratuit du Hub (fiche 122)
def cmd_automation_daily_cap(a):
    jwt = apikey_for(a.env, a.workspace)
    out(*call_jwt(a.env, "GET", "/api/veridian/automations.dailyCap", jwt, params={"workspace_id": a.workspace, "automation_id": a.id}))


def cmd_automation_set_daily_cap(a):
    jwt = apikey_for(a.env, a.workspace)
    body = {"workspace_id": a.workspace, "automation_id": a.id, "daily_cap": a.cap or None}
    out(*call_jwt(a.env, "POST", "/api/veridian/automations.setDailyCap", jwt, body=body))


def format_priorities(data):
    """Pure : liste des priorités d'envoi. * = posée par policy:priority (sinon le défaut)."""
    lines = ["%-10s %-38s %-10s %9s %8s  %s" % ("type", "identifiant", "statut", "priorité", "en file", "nom")]
    for s in data.get("sources") or []:
        lines.append("%-10s %-38s %-10s %8d%s %8d  %s" % (s["source_type"], s["source_id"], s.get("status", ""), s["priority"],
                                                          "*" if s.get("explicit") else " ", s.get("pending", 0), s.get("name", "")))
    lines.append("")
    lines.append("* = posée (sinon défaut %s). %s" % (data.get("default_priority", 5), data.get("note", "")))
    return "\n".join(lines)


def cmd_policy_priority(a):
    jwt = apikey_for(a.env, a.workspace)
    if a.broadcast and a.automation:
        die("une seule source à la fois : --broadcast OU --automation.")
    src_type, src_id = ("broadcast", a.broadcast) if a.broadcast else ("automation", a.automation) if a.automation else (None, None)
    if a.set is not None and a.clear:
        die("--set et --clear s'excluent.")
    if (a.set is not None or a.clear) and not src_id:
        die("--set et --clear visent une source : donne --broadcast ID ou --automation ID.")
    if a.set is not None:
        if not 2 <= a.set <= 9:
            die("priorité hors plage : 2 à 9 (1 est réservé au transactionnel de séquence, 5 est le défaut).")
        out(*call_jwt(a.env, "POST", "/api/veridian/policy.priority.set", jwt,
                      body={"workspace_id": a.workspace, "source_type": src_type, "source_id": src_id, "priority": a.set}))
        return
    if a.clear:
        out(*call_jwt(a.env, "POST", "/api/veridian/policy.priority.clear", jwt,
                      body={"workspace_id": a.workspace, "source_type": src_type, "source_id": src_id}))
        return
    st, data = call_jwt(a.env, "GET", "/api/veridian/policy.priority.list", jwt, params={"workspace_id": a.workspace})
    if st != 200 or not isinstance(data, dict) or a.json:
        out(st, data)
        return
    if src_id:
        data["sources"] = [s for s in data.get("sources") or [] if s["source_type"] == src_type and s["source_id"] == src_id]
    print(format_priorities(data))


# ---- L3 (29/10/2026) : stock par classe -----------------------------------------
# stock:overview = GET  /api/veridian/stock.overview    (contacts:read + message_history:read)
# stock:config   = GET  /api/veridian/stock.config      (workspace:read) ; avec options : POST stock.config.set (workspace:write)
def format_stock(data):
    """Pure : le tableau de stock-par-classe.py (inscrits, réserve, total, plafond/j, jours) + la part jamais contactée,
    la couverture à planifier, le statut et le besoin de réapprovisionnement. Ordre du serveur = celui du script."""
    def num(v):
        return "-" if v is None else _fr_num(v, 1)
    lines = ["%-20s %8s %8s %7s %9s %6s | %9s %7s %-12s %8s" % (
        "classe", "inscrits", "réserve", "total", "plafond/j", "jours", "non envoy", "j. plan", "statut", "à chercher")]
    for c in data.get("classes") or []:
        lines.append("%-20s %8d %8d %7d %9d %6s | %9d %7s %-12s %8d" % (
            c["class"], c["enrolled"], c["reserve"], c["prospectable"], c["capacity_today"], num(c.get("days_of_coverage")),
            c["unsent"], num(c.get("days_unsent")), c.get("status", ""), c.get("restock_need", 0)))
    t = data.get("totals") or {}
    lines.append("%-20s %8d %8d %7d %9d %6s | %9d %7s %-12s %8d" % (
        "TOTAL", t.get("enrolled", 0), t.get("reserve", 0), t.get("prospectable", 0), t.get("capacity_today", 0),
        num(t.get("days_of_coverage")), t.get("unsent", 0), num(t.get("days_unsent")), "", t.get("restock_need", 0)))
    lines.append("")
    lines.append("jours = total / plafond du jour (définition de stock-par-classe.py, baisse avec l'heure et s'annule hors fenêtre d'envoi) ;")
    lines.append("non envoy = jamais contactés ; j. plan = non envoyés / capacité d'une journée entière ; à chercher = contacts manquants pour %s jours."
                 % data.get("target_days", "?"))
    lines.append("listes : %s." % {"request": "celles de la commande", "config": "définition enregistrée (stock:config)",
                                     "automations": "listes des automations actives (aucune définition enregistrée)",
                                     "none": "AUCUNE (donner --enrolled-list ou enregistrer stock:config)"}.get(data.get("config_source"), "?"))
    return "\n".join(lines)


def _stock_params(a):
    p = {"workspace_id": a.workspace, "days": getattr(a, "days", None), "enrolled_list": getattr(a, "enrolled_list", None),
         "reserve_list": getattr(a, "reserve_list", None), "exclude_email_regex": getattr(a, "exclude_email_regex", None),
         "class_field": getattr(a, "class_field", None)}
    if getattr(a, "require", None):
        p["require_non_empty"] = ",".join(a.require)
    if getattr(a, "exclude_prefix", None):
        for item in a.exclude_prefix:
            if ":" not in item:
                die("--exclude-prefix attend colonne:préfixe (ex. custom_string_1:cart_), reçu « %s »." % item)
        p["exclude_prefix"] = ",".join(a.exclude_prefix)
    return p


def cmd_stock_overview(a):
    jwt = apikey_for(a.env, a.workspace)
    st, data = call_jwt(a.env, "GET", "/api/veridian/stock.overview", jwt, params=_stock_params(a))
    if st != 200 or not isinstance(data, dict) or a.json:
        out(st, data)
        return
    print(format_stock(data))


def cmd_stock_config(a):
    jwt = apikey_for(a.env, a.workspace)
    st, cur = call_jwt(a.env, "GET", "/api/veridian/stock.config", jwt, params={"workspace_id": a.workspace})
    changing = any(getattr(a, k) for k in ("enrolled_list", "reserve_list", "enroll_automation", "exclude_email_regex", "class_field",
                                          "require", "exclude_prefix", "target_days"))
    if not changing or st != 200:
        out(st, cur)
        return
    cfg = dict(cur.get("config") or {})
    for flag, key in (("enrolled_list", "enrolled_list_id"), ("reserve_list", "reserve_list_id"), ("enroll_automation", "enroll_automation_id"),
                      ("exclude_email_regex", "exclude_email_regex"), ("class_field", "class_field"), ("target_days", "target_days")):
        v = getattr(a, flag)
        if v:
            cfg[key] = v
    if a.require:
        cfg["require_non_empty"] = a.require
    if a.exclude_prefix:
        pref = {}
        for item in a.exclude_prefix:
            col, _, p = item.partition(":")
            if not col or not p:
                die("--exclude-prefix attend colonne:préfixe (ex. custom_string_1:cart_), reçu « %s »." % item)
            pref.setdefault(col, []).append(p)
        cfg["exclude_prefixes"] = pref
    body = {"workspace_id": a.workspace}
    body.update(cfg)
    out(*call_jwt(a.env, "POST", "/api/veridian/stock.config.set", jwt, body=body))


# ---- L3 (29/10/2026) : suggestion d'inscription -----------------------------------
# policy:suggest-enrollment = GET /api/veridian/policy.suggest-enrollment (contacts:read + message_history:read). N'inscrit PERSONNE.
def format_suggestion(data, workspace="<ws>", batch=20):
    """Pure : tableau de la suggestion, et, si les adresses sont là, les commandes d'inscription à lancer À LA MAIN (par lots)."""
    def pct(v):
        return _fr_pct(v)
    lines = ["%-20s %9s %8s %8s %9s %9s %10s %9s %7s" % (
        "classe", "capacité/j", "horizon", "relances", "inscrits*", "réserve", "à inscrire", "à chasser", "rép.")]
    for c in data.get("classes") or []:
        lines.append("%-20s %9d %8d %8d %9d %9d %10d %9d %7s" % (
            c["class"], c["capacity_per_day"], c["horizon_capacity"], c["followups_due"], c["enrolled_unsent"], c["reserve_unsent"],
            c["suggest_enroll"], c["shortfall"], pct(c.get("reply_rate_smoothed", 0))))
    t = data.get("totals") or {}
    lines.append("%-20s %9d %8s %8d %9s %9s %10d %9d" % ("TOTAL", t.get("capacity_per_day", 0), "", t.get("followups_due", 0), "", "",
                                                        t.get("suggest_enroll", 0), t.get("shortfall", 0)))
    lines.append("")
    lines.append("horizon = capacité/j x %s jours d'envoi ; relances = contacts déjà en séquence dont la prochaine étape échoit dans l'horizon (elles passent avant) ;" % data.get("days"))
    lines.append("* inscrits non envoyés ; réserve = éligible (jamais contactée, ni désabonnée ni rejetée, pas déjà inscrite) ; rép. = taux de réponse observé (lissé).")
    rp = data.get("restock_priority") or []
    if rp:
        lines.append("")
        lines.append("À CHASSER, dans cet ordre (les classes qui répondent le plus d'abord) : " +
                     ", ".join("%s %d" % (r["class"], r["shortfall"]) for r in rp))
    auto = data.get("enroll_automation_id") or "<ID_AUTOMATION>"
    cmds = []
    for c in data.get("classes") or []:
        emails = c.get("emails") or []
        for i in range(0, len(emails), batch):
            cmds.append("# %s (%d à %d sur %d)\nnotifuse automations:enroll %s --id %s --emails %s" % (
                c["class"], i + 1, min(i + batch, len(emails)), len(emails), workspace, auto, ",".join(emails[i:i + batch])))
    if cmds:
        lines.append("")
        lines.append("RIEN n'a été inscrit. Pour inscrire (à lancer toi-même, lot par lot) :")
        lines.extend(cmds)
    else:
        lines.append("")
        lines.append("RIEN n'a été inscrit. Ajoute --emails pour obtenir les adresses à inscrire.")
    return "\n".join(lines)


def cmd_policy_suggest(a):
    jwt = apikey_for(a.env, a.workspace)
    params = _stock_params(a)
    if a.emails:
        params["include_emails"] = "true"
    if a.limit:
        params["limit"] = a.limit
    st, data = call_jwt(a.env, "GET", "/api/veridian/policy.suggest-enrollment", jwt, params=params)
    if st != 200 or not isinstance(data, dict) or a.json:
        out(st, data)
        return
    print(format_suggestion(data, workspace=a.workspace))


# ---- Fiche 85 (24/11/2026) : import en masse, réservoirs, activation ---------------
# contacts:intake = POST /api/veridian/contacts.intake (contacts:write, lists:write avec --lists)
# reservoir:status = GET /api/veridian/reservoir.summary ; reservoir:activate = POST /api/veridian/reservoir.activate
_INTAKE_BATCH = 1000


def split_batches(items, size=_INTAKE_BATCH):
    """Pure : découpe en lots."""
    return [items[i:i + size] for i in range(0, len(items), size)]


def merge_intake(total, part):
    """Pure : additionne le résultat d'un lot dans le total."""
    for k in ("received", "created", "updated", "existing", "subscribed"):
        total[k] = total.get(k, 0) + (part.get(k) or 0)
    sk = total.setdefault("skipped", {})
    for k, v in (part.get("skipped") or {}).items():
        sk[k] = sk.get(k, 0) + v
    total["details"] = (total.get("details") or []) + (part.get("details") or [])
    total["details"] = total["details"][:50]
    if part.get("triggers"):
        total["triggers"] = part["triggers"]
    return total


def _csv_list(v):
    return [x.strip() for x in v.split(",") if x.strip()] if v else []


def cmd_contacts_intake(a):
    if a.file.endswith(".csv"):
        contacts = _read_contacts_csv(a.file)
    else:
        with open(a.file, encoding="utf-8") as fh:
            contacts = json.load(fh)
    if not isinstance(contacts, list) or not contacts:
        die(f"{a.file} : aucun contact (CSV avec colonne email, ou tableau JSON).")
    jwt = apikey_for(a.env, a.workspace)
    total = {"dry_run": a.dry_run}
    batches = split_batches(contacts)
    for n, chunk in enumerate(batches, 1):
        body = {"workspace_id": a.workspace, "contacts": chunk, "dry_run": a.dry_run, "allow_triggers": a.allow_triggers}
        if a.lists:
            body["list_ids"] = _csv_list(a.lists)
        if a.dedupe:
            body["dedupe"] = _csv_list(a.dedupe)
        if a.existing:
            body["existing"] = a.existing
        st, data = call_jwt(a.env, "POST", "/api/veridian/contacts.intake", jwt, body=body)
        if st != 200:
            print(f"lot {n}/{len(batches)} refusé, les lots précédents sont écrits (rejouable sans doublon)", file=sys.stderr)
            out(st, data)
            return
        merge_intake(total, data)
    out(200, total)


def cmd_reservoir_status(a):
    params = {"workspace_id": a.workspace}
    if a.lists:
        params["list_ids"] = a.lists
    if a.automation:
        params["automation_id"] = a.automation
    st, data = call_jwt(a.env, "GET", "/api/veridian/reservoir.summary", apikey_for(a.env, a.workspace), params=params)
    out(st, data)


def cmd_contacts_state(a):
    out(*call_jwt(a.env, "POST", "/api/veridian/contacts.state", apikey_for(a.env, a.workspace), body={"workspace_id": a.workspace, "emails": _csv_list(a.emails)}))


def cmd_liens_rapport(a):
    """Clics par lien d'un envoi : clics totaux et cliqueurs uniques par URL (GET /api/veridian/liens.rapport)."""
    params = {"workspace_id": a.workspace, "broadcast_id": a.broadcast}
    out(*call_jwt(a.env, "GET", "/api/veridian/liens.rapport", apikey_for(a.env, a.workspace), params=params))


def cmd_reservoir_lists(a):
    out(*call_jwt(a.env, "GET", "/api/veridian/reservoir.lists", apikey_for(a.env, a.workspace), params={"workspace_id": a.workspace}))


def cmd_reservoir_activate(a):
    body = {"workspace_id": a.workspace, "automation_id": a.automation, "dry_run": a.dry_run, "include_contacted": a.include_contacted}
    if a.list:
        body["list_id"] = a.list
    if a.segment:
        body["segment_id"] = a.segment
    if a.emails:
        body["emails"] = _csv_list(a.emails)
    if a.limit:
        body["limit"] = a.limit
    if a.batch_id:
        body["batch_id"] = a.batch_id
    st, data = call_jwt(a.env, "POST", "/api/veridian/reservoir.activate", apikey_for(a.env, a.workspace), body=body)
    out(st, data)


# ---- Lot 1 (10/10/2026) : « pourquoi ce mail n'est pas parti » -------------
# queue:explain  = GET  /api/veridian/queue.explain    (automations:read)
# logs:decisions = GET  /api/veridian/decisions.list   (automations:read)
# queue:recompute = POST /api/veridian/queue.recompute (automations:write, --yes requis)
_OUTCOMES = ("sent", "deferred", "failed", "discarded", "exited", "recomputed")
_GROUP_BY = ("automation", "node", "reason", "profile", "class")
_SINCE_DURATION = re.compile(r"^\d+[smhd]$")


def parse_since(value):
    """--since : durée (30m, 2h, 7d) ou date RFC3339. Renvoie la valeur validée, telle quelle
    pour le serveur (qui accepte les deux). Une valeur incompréhensible = erreur 1, pas d'appel."""
    if value is None:
        return None
    v = value.strip()
    if _SINCE_DURATION.match(v):
        return v
    try:
        datetime.fromisoformat(v.replace("Z", "+00:00"))
        return v
    except ValueError:
        die(f"--since '{value}' invalide : durée (30m, 2h, 7d) ou date RFC3339 (2026-10-10T08:00:00Z).")


def _ts(v):
    """Horodatage ISO -> 'AAAA-MM-JJ HH:MM' (UTC). Vide -> '-'."""
    if not v:
        return "-"
    return str(v).replace("T", " ")[:16]


def _fmt_delay(sec):
    if sec in (None, ""):
        return "-"
    try:
        s = int(sec)
    except (TypeError, ValueError):
        return str(sec)
    if s >= 86400:
        return f"{s // 86400}j{(s % 86400) // 3600:02d}h"
    if s >= 3600:
        return f"{s // 3600}h{(s % 3600) // 60:02d}"
    if s >= 60:
        return f"{s // 60}min"
    return f"{s}s"


def _j(v):
    return "-" if v is None else (v if isinstance(v, str) else json.dumps(v, ensure_ascii=False))


def _table(rows, header):
    widths = [max(len(str(x)) for x in col) for col in zip(header, *rows)] if rows else [len(h) for h in header]
    fmt = lambda r: "  ".join(str(c).ljust(w) for c, w in zip(r, widths)).rstrip()
    return [fmt(header)] + [fmt(r) for r in rows]


def format_trace(trace):
    """Trace de décision, un gate par ligne : gate  verdict  valeur  limite  délai (fonction pure, testée)."""
    if not trace:
        return ["(aucune trace : décision hors échantillon ou niveau réduit)"]
    L = [f"classe {trace.get('class') or '-'} · niveau {trace.get('level') or '-'}"]
    anc = trace.get("anchor")
    if anc:
        L.append(f"ancre : profil {anc.get('profile')} ({'disponible' if anc.get('available') else 'indisponible'})")
    for c in trace.get("candidates") or []:
        L.append(f"profil {c.get('profile_name') or c.get('profile')} <{c.get('from') or '-'}> : {c.get('outcome')}")
        rows = []
        for g in c.get("gates") or []:
            name = g.get("gate", "?") + (f"({g['name']})" if g.get("name") else "")
            rows.append((name, g.get("verdict", "-"), _j(g.get("value")), _j(g.get("limit")), _fmt_delay(g.get("delay_s"))))
        if rows:
            L += ["  " + ln for ln in _table(rows, ("gate", "verdict", "valeur", "limite", "délai"))]
    d = trace.get("decision") or {}
    if d:
        L.append(f"décision : {d.get('outcome')} {d.get('reason') or ''}"
                 + (f" ({d['detail']})" if d.get("detail") else "")
                 + (f" jusqu'à {_ts(d['until'])} (délai {_fmt_delay(d.get('delay_s'))})" if d.get("until") else ""))
    return L


def format_queue_groups(data):
    """Tableau groupé de queue.explain (fonction pure, testée)."""
    L = [f"{data.get('total', 0)} entrée(s) en file · workspace {data.get('workspace_id')} · {_ts(data.get('generated_at'))} UTC"]
    rows = []
    for g in data.get("groups") or []:
        reason = g.get("reason") or "-"
        if g.get("reason_detail"):
            reason += f"/{g['reason_detail']}"
        nxt = "-"
        if g.get("next_attempt_min"):
            nxt = _ts(g["next_attempt_min"])
            if g.get("next_attempt_max") and g["next_attempt_max"] != g["next_attempt_min"]:
                nxt += " .. " + _ts(g["next_attempt_max"])
        rows.append((g.get("automation_name") or g.get("automation_id") or "-", g.get("node_id") or "-", reason,
                     g.get("profile_name") or g.get("profile_id") or "-", g.get("class") or "-",
                     g.get("count", 0), g.get("never_examined", 0), _ts(g.get("oldest_created_at")), nxt))
    if rows:
        L += _table(rows, ("automation", "nœud", "raison", "profil", "classe", "count", "jamais examinés", "plus ancienne", "prochaine tentative"))
    else:
        L.append("(aucun groupe)")
    o = data.get("orphans") or {}
    L.append(f"orphelins : {o.get('count', 0)}"
             + "".join(f" · {b.get('automation_name') or b.get('automation_id')}/{b.get('node_id') or '-'} : {b.get('count')}"
                       for b in o.get("by_node") or []))
    return L


def format_queue_entry(e, decision=None):
    """Détail d'une entrée + dernière décision gate par gate (fonction pure, testée)."""
    L = [f"entrée {e.get('id')} · {e.get('status')} · {e.get('contact_email') or '-'}",
         f"  automation {e.get('automation_name') or e.get('automation_id')} · nœud {e.get('node_id') or '-'} · "
         f"profil {e.get('profile_name') or '-'} · classe {e.get('class') or '-'}",
         f"  créée {_ts(e.get('created_at'))} · priorité {e.get('priority', '-')} · tentatives {e.get('attempts')}/{e.get('max_attempts')} · prochaine {_ts(e.get('next_retry_at'))}",
         f"  raison {e.get('reason') or '-'}" + (f" ({e['reason_detail']})" if e.get("reason_detail") else "")
         + f" · reportée {_ts(e.get('deferred_at'))} jusqu'à {_ts(e.get('defer_until'))} ({e.get('defer_count') or 0} report(s))",
         f"  examinée la 1re fois {_ts(e.get('first_examined_at'))}, la dernière {_ts(e.get('last_examined_at'))}"]
    if e.get("last_error"):
        L.append(f"  dernière erreur : {e['last_error']}")
    if decision:
        L.append(f"dernière décision {_ts(decision.get('at'))} : {decision.get('outcome')} {decision.get('reason') or ''}"
                 + (f" ({decision['detail']})" if decision.get("detail") else ""))
        L += ["  " + ln for ln in format_trace(decision.get("trace"))]
    else:
        L.append("dernière décision : aucune enregistrée")
    return L


def cmd_queue_explain(a):
    jwt = apikey_for(a.env, a.workspace)
    group_by = None
    if a.group_by:
        parts = [p.strip() for p in a.group_by.split(",") if p.strip()]
        bad = [p for p in parts if p not in _GROUP_BY]
        if bad:
            die(f"--group-by : valeur(s) inconnue(s) {', '.join(bad)} (permis : {', '.join(_GROUP_BY)}).")
        group_by = ",".join(parts)
    params = {"workspace_id": a.workspace, "group_by": group_by, "automation_id": a.automation,
              "node_id": a.node, "reason": a.reason, "profile_id": a.profile, "class": a.klass,
              "status": a.status, "entry_id": a.entry}
    st, data = call_jwt(a.env, "GET", "/api/veridian/queue.explain", jwt, params=params)
    if st != 200 or not isinstance(data, dict):
        out(st, data)
        return
    entry = data.get("entry")
    decision = None
    if a.entry and entry:
        decision = entry.get("last_decision")
        if not decision or not decision.get("trace"):
            st2, d2 = call_jwt(a.env, "GET", "/api/veridian/decisions.list", jwt,
                               params={"workspace_id": a.workspace, "entry_id": a.entry, "trace": "1", "limit": 1})
            if st2 != 200:
                out(st2, d2)
                return
            found = (d2 or {}).get("decisions") or []
            decision = found[0] if found else decision
            entry["last_decision"] = decision
    if a.json:
        print(json.dumps(data, indent=2, ensure_ascii=False))
    elif a.entry:
        if not entry:
            die(f"entrée {a.entry} introuvable dans {a.workspace}.")
        print("\n".join(format_queue_entry(entry, decision)))
    else:
        print("\n".join(format_queue_groups(data)))


def format_decisions(decisions, trace=False):
    L = []
    for d in decisions:
        reason = d.get("reason") or ""
        if d.get("detail"):
            reason += f" ({d['detail']})"
        L.append(f"{_ts(d.get('at'))}  {d.get('outcome', '-'):<10} {reason or '-'}  {d.get('contact_email') or '-'}  "
                 f"{d.get('automation_id') or '-'}/{d.get('node_id') or '-'}  profil {d.get('profile_name') or d.get('profile_id') or '-'}"
                 + (f"  jusqu'à {_ts(d['until'])}" if d.get("until") else "")
                 + f"  entrée {d.get('entry_id') or '-'}")
        if trace:
            L += ["    " + ln for ln in format_trace(d.get("trace"))]
    return L


def _fetch_decisions(env, workspace, params, max_pages):
    """Pages de /api/veridian/decisions.list. Renvoie (décisions, curseur restant, niveau) ; une réponse non 200 sort (code 2)."""
    jwt = apikey_for(env, workspace)
    decisions, cursor, level, pages = [], None, None, 0
    while pages < max_pages:
        p = dict(params)
        if cursor:
            p["cursor"] = cursor
        st, data = call_jwt(env, "GET", "/api/veridian/decisions.list", jwt, params=p)
        if st != 200 or not isinstance(data, dict):
            out(st, data)
            sys.exit(2)
        pages += 1
        decisions += data.get("decisions") or []
        level = data.get("level", level)
        cursor = data.get("next_cursor") or None
        if not cursor:
            break
    return decisions, cursor, level


def cmd_logs_decisions(a):
    since = parse_since(a.since)
    params = {"workspace_id": a.workspace, "email": a.email, "automation_id": a.automation, "node_id": a.node,
              "entry_id": a.entry, "reason": a.reason, "outcome": a.outcome, "since": since,
              "limit": a.limit, "trace": "1" if a.trace else None}
    decisions, cursor, level = _fetch_decisions(a.env, a.workspace, params, 5 if a.all else 1)
    if a.json:
        print(json.dumps({"decisions": decisions, "next_cursor": cursor or "", "level": level}, indent=2, ensure_ascii=False))
        return
    print("\n".join(format_decisions(decisions, a.trace)) if decisions else "(aucune décision)")
    if cursor:
        print(f"… suite disponible : next_cursor={cursor}"
              + (" (limite de 5 pages atteinte)" if a.all else " (relance avec --all pour suivre jusqu'à 5 pages)"),
              file=sys.stderr)


def gateway_alternation(decisions, until=None):
    """Alternance des éditeurs de passerelle sur des décisions « sent » tracées (fonction pure, testée).
    Seules les décisions de classe security_gateway comptent, dans l'ordre chronologique ; l'éditeur est celui que le
    serveur a lu au dépilage (trace.editor, depuis le 11/12/2026 ; absent avant : « ? »). Renvoie un dict :
    envois, éditeurs distincts, plus longue série d'un même éditeur, heure de fin de cette série, séquence."""
    rows = []
    for d in decisions:
        tr = d.get("trace") or {}
        if tr.get("class") != "security_gateway":
            continue
        at = d.get("at") or ""
        if until and at >= until:
            continue
        rows.append((at, tr.get("editor") or "?"))
    rows.sort()
    missing = sum(1 for _, e in rows if e == "?")
    if missing:
        # Éditeur inconnu (décision antérieure au 11/12/2026 au soir) : la série ne se mesure pas. NON ABOUTI, jamais une
        # série inventée en comptant « ? » comme un éditeur.
        return {"envois_passerelle": len(rows), "editeurs_distincts": None, "plus_longue_serie": None, "fin_de_serie": "-",
                "sans_editeur": missing, "sequence": [f"{_ts(at)} {ed}" for at, ed in rows]}
    best, run, prev, best_at = 0, 0, None, ""
    for at, ed in rows:
        run = run + 1 if ed == prev else 1
        if run > best:
            best, best_at = run, at
        prev = ed
    return {"envois_passerelle": len(rows), "editeurs_distincts": len({e for _, e in rows}),
            "plus_longue_serie": best, "fin_de_serie": _ts(best_at) if best_at else "-",
            "sans_editeur": 0,
            "sequence": [f"{_ts(at)} {ed}" for at, ed in rows]}


def cmd_logs_alternance(a):
    since = parse_since(a.since)
    params = {"workspace_id": a.workspace, "outcome": "sent", "since": since, "limit": 200, "trace": "1"}
    decisions, cursor, _ = _fetch_decisions(a.env, a.workspace, params, 20)
    res = gateway_alternation(decisions, a.until)
    if cursor:
        res["tronque"] = True
    if a.json:
        print(json.dumps(res, indent=2, ensure_ascii=False))
    else:
        if res["plus_longue_serie"] is None:
            print(f"NON ABOUTI : {res['sans_editeur']} envoi(s) sur {res['envois_passerelle']} sans éditeur dans la trace "
                  "(décisions antérieures au 11/12/2026 au soir) ; la série ne se mesure pas")
        else:
            print(f"{res['envois_passerelle']} envoi(s) vers des passerelles, {res['editeurs_distincts']} éditeur(s), "
                  f"plus longue série d'un même éditeur : {res['plus_longue_serie']} (fin {res['fin_de_serie']} UTC)")
        for ln in res["sequence"]:
            print("  " + ln)
    if cursor:
        print("… plus de 4000 envois : période tronquée, resserre --since/--until", file=sys.stderr)
    if res["plus_longue_serie"] is None:
        sys.exit(2)


def cmd_queue_recompute(a):
    if not a.automation and not a.entry:
        die("queue:recompute exige --automation X ou --entry ID (jamais « tout le workspace »).")
    if not 1 <= a.limit <= 5000:
        die("--limit doit être compris entre 1 et 5000.")
    body = {"workspace_id": a.workspace, "automation_id": a.automation, "node_id": a.node, "reason": a.reason,
            "profile_id": a.profile, "entry_ids": a.entry or None, "limit": a.limit}
    body = {k: v for k, v in body.items() if v is not None}
    if not a.yes:
        print("DRY-RUN (rien n'est envoyé) : POST /api/veridian/queue.recompute")
        print(json.dumps(body, indent=2, ensure_ascii=False))
        print("Effet : next_retry_at remis à NULL et raison effacée sur les entrées pending/failed du filtre ; "
              "rien n'est supprimé, aucune tentative consommée. Ajoute --yes pour l'exécuter.", file=sys.stderr)
        return
    jwt = apikey_for(a.env, a.workspace)
    out(*call_jwt(a.env, "POST", "/api/veridian/queue.recompute", jwt, body=body))


# ---- L1b (29/10/2026) : réconciliateur ---------------------------------------
# reconcile:run     = POST /api/veridian/reconcile.run     (lit, écrit seulement la table des écarts)
# reconcile:report  = GET  /api/veridian/reconcile.report  (lecture)
# reconcile:resolve = POST /api/veridian/reconcile.resolve (apply | dry_run | dismiss)
# Codes de sortie : 0 tout concorde, 1 des écarts ouverts, 2 non abouti (contrôle ou appel).
_SEV_FR = {"critical": "CRITIQUE", "warning": "à corriger", "info": "info"}
_CHECK_FR = {"ok": "ok", "ecarts": "ÉCARTS", "non_abouti": "NON ABOUTI"}


def format_reconcile(rep):
    L = []
    for c in rep.get("checks") or []:
        extra = f" : {c['error']}" if c.get("error") else (f" ({c['count']})" if c.get("count") else "")
        L.append(f"  {c.get('number', '?')}. {c.get('title', c.get('check'))} : {_CHECK_FR.get(c.get('status'), c.get('status'))}{extra}")
    findings = rep.get("findings") or []
    sm = rep.get("summary") or {}
    L.append(f"{sm.get('open', len(findings))} écart(s) ouvert(s) : {sm.get('critical', 0)} critique(s), {sm.get('warning', 0)} à corriger, {sm.get('info', 0)} info"
             + (f" ; {sm['not_reached']} contrôle(s) non abouti(s)" if sm.get("not_reached") else ""))
    for f in findings:
        mark = "résolu" if f.get("resolved_at") else _SEV_FR.get(f.get("severity"), f.get("severity"))
        L.append("")
        L.append(f"[{mark}] {f.get('title')}   id {f.get('id')}  ({f.get('check')})")
        L.append(f"    attendu : {f.get('expected')}")
        L.append(f"    observé : {f.get('observed')}")
        L.append(f"    cause   : {f.get('explanation')}")
        act = f.get("proposed_action")
        if act:
            L.append(f"    réparer : {act.get('label')} ({act.get('impact')})  -> notifuse reconcile:resolve <ws> --id {f.get('id')} --yes")
        else:
            L.append("    réparer : aucune réparation automatique")
    return L


def reconcile_exit_code(rep):
    sm = rep.get("summary") or {}
    if sm.get("not_reached"):
        return 2
    return 1 if sm.get("open") else 0


def cmd_reconcile_run(a):
    jwt = apikey_for(a.env, a.workspace)
    body = {"workspace_id": a.workspace}
    if a.check:
        body["checks"] = a.check
    st, rep = call_jwt(a.env, "POST", "/api/veridian/reconcile.run", jwt, body=body)
    if st != 200 or not isinstance(rep, dict):
        out(st, rep)
        sys.exit(2)
    print(json.dumps(rep, indent=2, ensure_ascii=False) if a.json else "\n".join(format_reconcile(rep)))
    sys.exit(reconcile_exit_code(rep))


def cmd_reconcile_report(a):
    jwt = apikey_for(a.env, a.workspace)
    params = {"workspace_id": a.workspace, "check": a.check, "include_resolved": "true" if a.all else None}
    st, rep = call_jwt(a.env, "GET", "/api/veridian/reconcile.report", jwt, params=params)
    if st != 200 or not isinstance(rep, dict):
        out(st, rep)
        sys.exit(2)
    print(json.dumps(rep, indent=2, ensure_ascii=False) if a.json else "\n".join(format_reconcile(rep)))
    sys.exit(reconcile_exit_code(rep))


def cmd_reconcile_resolve(a):
    if a.dry_run and a.dismiss:
        die("--dry-run et --dismiss s'excluent.")
    action = "dismiss" if a.dismiss else ("dry_run" if a.dry_run else "apply")
    body = {"workspace_id": a.workspace, "finding_id": a.finding_id, "action": action}
    if a.note:
        body["note"] = a.note
    if action == "apply" and not a.yes:
        print("DRY-RUN (rien n'est envoyé) : POST /api/veridian/reconcile.resolve")
        print(json.dumps(body, indent=2, ensure_ascii=False))
        print("Ajoute --yes pour appliquer la réparation (--dry-run pour la simuler côté serveur).", file=sys.stderr)
        return
    jwt = apikey_for(a.env, a.workspace)
    st, res = call_jwt(a.env, "POST", "/api/veridian/reconcile.resolve", jwt, body=body)
    out(st, res)
    if isinstance(res, dict) and action == "apply" and not res.get("verified"):
        sys.exit(1)


# ---- L2 : dossiers natifs (V65) ----
# folders:*  = /api/veridian/folders.*  ; segments:move|lists:move|templates:move = /api/veridian/<kind>.move
_FOLDER_KINDS = ("segments", "lists", "templates")


def _folder_position(a):
    pos = getattr(a, "position", None)
    before = getattr(a, "before", None)
    if pos is not None and before:
        die("--position et --before s'excluent.")
    if pos is not None and pos < 0:
        die("--position doit être >= 0.")
    return pos, before


def format_folder_tree(data):
    """Arbre lisible (fonction pure, testée) : dossiers indentés avec compteur, objets en dessous."""
    folders = data.get("folders") or []
    items = data.get("items") or []
    by_folder = {}
    for it in items:
        by_folder.setdefault(it.get("folder_id"), []).append(it)
    kids = {}
    for f in folders:
        kids.setdefault(f.get("parent_id"), []).append(f)
    L = [f"{data.get('kind')} : {len(items)} objet(s), {len(folders)} dossier(s)"]
    adopt = data.get("adopt")
    if adopt and (adopt.get("adopted") or adopt.get("folders_created")):
        L.append(f"  (rangés d'après leur nom pendant cet appel : {adopt.get('adopted', 0)} objet(s), {adopt.get('folders_created', 0)} dossier(s) créé(s))")
    for w in (adopt or {}).get("warnings") or []:
        L.append(f"  ! {w}")

    def walk(parent, depth):
        pad = "  " * depth
        for f in kids.get(parent, []):
            empty = " (vide)" if not f.get("count") else ""
            L.append(f"{pad}▸ {f['name']}  [{f.get('count', 0)}]{empty}  id={f['id']}")
            walk(f["id"], depth + 1)
            for it in by_folder.get(f["id"], []):
                L.append(f"{pad}  · {it['label']}  id={it['id']}")

    walk(None, 0)
    for it in by_folder.get(None, []):
        L.append(f"· {it['label']}  id={it['id']}")
    return L


def cmd_folders_list(a):
    jwt = apikey_for(a.env, a.workspace)
    st, data = call_jwt(a.env, "GET", "/api/veridian/folders.list", jwt, params={"workspace_id": a.workspace, "kind": a.kind})
    if st != 200 or not isinstance(data, dict) or a.json:
        out(st, data)
        return
    print("\n".join(format_folder_tree(data)))


def cmd_folders_create(a):
    if bool(a.path) == bool(a.name):
        die("folders:create exige --name N (avec --parent) OU --path \"A / B\".")
    if a.path and a.parent:
        die("--path exclut --parent.")
    pos, before = _folder_position(a)
    body = {"workspace_id": a.workspace, "kind": a.kind, "name": a.name, "path": a.path, "parent_id": a.parent,
            "position": pos, "before_id": before}
    out(*call_jwt(a.env, "POST", "/api/veridian/folders.create", apikey_for(a.env, a.workspace),
                  body={k: v for k, v in body.items() if v is not None}))


def cmd_folders_rename(a):
    body = {"workspace_id": a.workspace, "id": a.id, "name": a.name}
    out(*call_jwt(a.env, "POST", "/api/veridian/folders.rename", apikey_for(a.env, a.workspace), body=body))


def cmd_folders_move(a):
    pos, before = _folder_position(a)
    parent = "" if a.parent in (None, "root", "racine") else a.parent
    body = {"workspace_id": a.workspace, "id": a.id, "parent_id": parent, "position": pos, "before_id": before}
    out(*call_jwt(a.env, "POST", "/api/veridian/folders.move", apikey_for(a.env, a.workspace),
                  body={k: v for k, v in body.items() if v is not None}))


def cmd_folders_delete(a):
    body = {"workspace_id": a.workspace, "id": a.id, "contents": "to_parent" if a.to_parent else "refuse"}
    out(*call_jwt(a.env, "POST", "/api/veridian/folders.delete", apikey_for(a.env, a.workspace), body=body))


def _csv(s):
    return [x.strip() for x in s.split(",") if x.strip()] if s else None


def cmd_folders_reorder(a):
    folders, items = _csv(a.folders), _csv(a.items)
    if not folders and not items:
        die("folders:reorder exige --folders id,id et/ou --items id,id.")
    parent = "" if a.parent in (None, "root", "racine") else a.parent
    body = {"workspace_id": a.workspace, "kind": a.kind, "parent_id": parent, "folder_ids": folders, "item_ids": items}
    out(*call_jwt(a.env, "POST", "/api/veridian/folders.reorder", apikey_for(a.env, a.workspace),
                  body={k: v for k, v in body.items() if v is not None}))


def _cmd_items_move(kind):
    def run(a):
        ids = a.id or []
        if not ids:
            die(f"{kind}:move exige au moins un --id.")
        dests = [bool(a.folder), bool(a.path), bool(a.root)]
        if sum(dests) != 1:
            die("indique exactement une destination : --folder ID, --path \"A / B\" ou --root.")
        pos, before = _folder_position(a)
        body = {"workspace_id": a.workspace, "ids": ids, "folder_id": a.folder if a.folder else ("" if a.root else None),
                "folder_path": a.path, "position": pos, "before_id": before, "name": a.name}
        out(*call_jwt(a.env, "POST", f"/api/veridian/{kind}.move", apikey_for(a.env, a.workspace),
                      body={k: v for k, v in body.items() if v is not None}))
    return run


# ---- generic resource CRUD helpers ----
def _json_arg(s):
    if not s:
        return None
    try:
        if s.startswith("@"):
            return json.loads(Path(s[1:]).read_text())
        return json.loads(s)
    except FileNotFoundError:
        die(f"fichier JSON introuvable : {s[1:]}")
    except json.JSONDecodeError as e:
        die(f"JSON invalide ({'fichier '+s[1:] if s.startswith('@') else 'inline'}) : {e}")


# ---- settings (workspace) ----
# Champs de WorkspaceSettings RÉELLEMENT persistés par l'allowlist UpdateWorkspace
# (internal/service/workspace_service.go:347-412). Un champ hors de cette liste est
# silencieusement droppé côté serveur → on N'EXPOSE QUE ceux-là (anti-piège pixel
# staging 2026-06-11). Valeur = type Python attendu pour le coercion de settings:set.
SETTINGS_KEYS = {
    "website_url": str, "logo_url": str, "cover_url": str, "timezone": str,
    "file_manager": "json", "transactional_email_provider_id": str,
    "marketing_email_provider_id": str, "email_tracking_enabled": bool,
    "custom_endpoint_url": str, "custom_field_labels": "json",
    "blog_enabled": bool, "blog_settings": "json",
    "default_language": str, "languages": "json", "template_blocks": "json",
    # Veridian cold outreach (fallback workspace de la cascade) :
    "veridian_provider_class_rates": "json", "veridian_open_pixel_by_class": "json",
    "veridian_provider_class_daily_cap": "json", "veridian_per_recipient_daily_cap": int,
    "veridian_per_sender_daily_cap": int, "veridian_sending_window": "json",
    "veridian_jitter_pct": float, "veridian_anti_hash_enabled": bool,
    "veridian_anti_hash_window_hours": int, "veridian_excluded_provider_classes": "json", "veridian_marketing_email_provider_ids": "json",
    "veridian_thread_followups": bool,
}


def _coerce_setting(key, value):
    """Coerce une valeur string CLI vers le type attendu par WorkspaceSettings."""
    t = SETTINGS_KEYS.get(key)
    if t is None:
        die(f"clé settings inconnue/non éditable : {key}. "
            f"Éditables : {', '.join(sorted(SETTINGS_KEYS))}")
    if t == "json":
        try:
            return json.loads(value)
        except Exception:
            die(f"valeur de '{key}' attendue en JSON (ex '[\"fr\"]' ou '{{...}}'). Reçu : {value}")
    if t is bool:
        return value.lower() in ("1", "true", "yes", "on")
    if t is int:
        return int(value)
    if t is float:
        return float(value)
    return value


def _fetch_workspace(env, ws, jwt=None):
    jwt = jwt or owner_jwt(env, ws)
    wsd = _workspace_get(env, ws, jwt)
    return wsd.get("workspace", wsd), jwt


def cmd_settings_get(a):
    w, _ = _fetch_workspace(a.env, a.workspace)
    settings = w.get("settings", {})
    if getattr(a, "key", None):
        print(json.dumps({a.key: settings.get(a.key)}, indent=2, ensure_ascii=False))
        return
    print(json.dumps({"workspace": a.workspace, "name": w.get("name"),
                      "settings": settings}, indent=2, ensure_ascii=False))


def _save_settings(env, ws, jwt, w, settings):
    """workspaces.update attend le workspace COMPLET {id, name, settings} et
    re-valide (timezone/default_language/languages requis). On renvoie donc les
    settings fusionnés intégralement, jamais un patch partiel."""
    body = {"id": ws, "name": w.get("name") or ws, "settings": settings}
    return call_jwt(env, "POST", "/api/workspaces.update", jwt, body=body)


def cmd_settings_set(a):
    """Patche UNE clé de settings (merge sur l'existant puis update complet)."""
    w, jwt = _fetch_workspace(a.env, a.workspace)
    settings = dict(w.get("settings") or {})
    settings[a.key] = _coerce_setting(a.key, a.value)
    out(*_save_settings(a.env, a.workspace, jwt, w, settings))


def cmd_settings_update(a):
    """Merge un objet settings (--file s.json ou --data '{...}') sur l'existant."""
    if not a.file and not a.data:
        die("--file <path.json> OU --data '<json>' requis.")
    try:
        if a.file:
            patch = json.loads(Path(a.file).read_text())
        else:
            patch = _json_arg(a.data)
    except FileNotFoundError:
        die(f"fichier introuvable : {a.file}")
    except json.JSONDecodeError as e:
        die(f"JSON invalide ({a.file or 'inline'}) : {e}")
    if not isinstance(patch, dict):
        die("--file/--data doit être un objet JSON de settings (ex {\"timezone\":\"Europe/Paris\"}).")
    unknown = [k for k in patch if k not in SETTINGS_KEYS]
    if unknown and not a.force:
        die(f"clés non persistées par l'allowlist UpdateWorkspace : {unknown}. "
            f"Elles seraient silencieusement droppées. Retire-les ou passe --force pour ignorer l'avertissement.")
    w, jwt = _fetch_workspace(a.env, a.workspace)
    settings = dict(w.get("settings") or {})
    settings.update(patch)
    out(*_save_settings(a.env, a.workspace, jwt, w, settings))


# ---- templates:push (contenu réel depuis fichier, code-mode MJML/HTML) ----
# === Garde-fou « préheader = nom du gabarit » (incidents 2026-08-07 / 2026-08-24) ===
#
# Le 2026-08-07, des gabarits cold ont été poussés sur le workspace `coldtunnel`
# avec `<mj-preview>{nom du gabarit}</mj-preview>` — « Ouverture observation »,
# « Premier contact », « Cloture »… Le préheader n'est pas une métadonnée
# interne : c'est le TEXTE D'APERÇU que le destinataire lit dans sa boîte, juste
# après l'objet. Le 2026-08-24, ces libellés sont en plus retombés en première
# ligne du corps texte de 215 mails cold, avant la salutation.
#
# On refuse donc AU PUSH ce que l'audit a dû rattraper après coup. Un préheader
# est soit une vraie accroche commerciale écrite pour le prospect, soit absent
# (le client mail retombe alors sur les premiers mots du corps — ce que fait un
# mail écrit à la main, et l'effet recherché en cold 1-to-1).
RX_MJ_PREVIEW = re.compile(r"<mj-preview\s*>(.*?)</mj-preview\s*>", re.S | re.I)


def _fold_label(s):
    return " ".join((s or "").split()).strip().lower()



# ---- GARDE-FOU : aucune phrase de désinscription formatée dans un mail de prospection (Robert, 27/10/2026)
# Pourquoi : « répondez stop » était dans les 17 modèles d'Arnaud ; Robert : « c'est censé être des mails écrits parfaitement à la
# main, donc tu me dégages cette phrase à chaque fois ». Une règle écrite dans un skill n'a pas suffi (la session qui génère les
# modèles l'a remise) : le refus est donc DANS l'outil, à trois endroits : publier un modèle (push/create/update), ACTIVER une
# séquence et y INSCRIRE des contacts (les modèles sont relus un par un). Lecture impossible = refus (fail-closed).
# La désinscription n'est pas supprimée : elle est traitée par l'outil (réponse négative, rebond, plainte => contact sorti).
# Dérogation, cas précis et décidé par Robert seul : NOTIFUSE_AUTORISE_PHRASE_STOP=1 (affichée à chaque usage).
_RX_PHRASES_INTERDITES = [re.compile(p, re.I) for p in (
    r"(?:répondez|repondez|écrivez|ecrivez|envoyez|tapez|reply(?:\s+with)?|answer)\s*(?:par|avec|with)?\s*[«\"“'‹]?\s*stop\b",
    r"[«“\"]\s*stop\s*[»”\"]",
    r"pour ne plus recevoir",
    r"ne plus recevoir de message",
    r"je retire votre adresse",
    r"retire votre adresse de mes contacts",
    r"si vous (?:ne souhaitez|préférez que je ne vous écrive)\s+(?:plus|pas d(?:&#x27;|['’])autre|aucun autre)",
    r"if you (?:do not|don['’]t|would rather not) (?:wish|want) to receive",
    r"reply\s+[\"“]?stop",
)]


def phrases_interdites(texte):
    """Extraits interdits trouvés dans un texte de mail (HTML/MJML déséchappé). [] = propre."""
    t = html.unescape(re.sub(r"<[^>]+>", " ", texte or ""))
    return [m.group(0).strip()[:90] for rx in _RX_PHRASES_INTERDITES for m in rx.finditer(t)]


def garde_phrases_texte(texte, origine):
    """Refuse (SystemExit, code 4) si le texte contient une phrase de désinscription formatée."""
    trouvees = phrases_interdites(texte)
    if not trouvees:
        return
    if os.environ.get("NOTIFUSE_AUTORISE_PHRASE_STOP") == "1":
        print(f"⚠️ DÉROGATION NOTIFUSE_AUTORISE_PHRASE_STOP=1 : {origine} garde {trouvees[:2]} (décision de Robert uniquement)", file=sys.stderr)
        return
    die(
        f"REFUS : {origine} contient une phrase de désinscription formatée : {trouvees[:3]}\n"
        f"  Règle de Robert (27/10/2026) : les mails de prospection doivent se lire comme écrits à la main.\n"
        f"  Pas de « répondez stop », « pour ne plus recevoir de message de ma part », « je retire votre adresse ».\n"
        f"  La désinscription est traitée par l'outil (réponse négative, rebond, plainte => contact sorti), pas par une phrase.\n"
        f"  Retire la phrase puis relance. Dérogation : seulement sur ordre de Robert, NOTIFUSE_AUTORISE_PHRASE_STOP=1.",
        code=4)


def _texte_modele(t):
    e = (t or {}).get("email") or {}
    return " ".join(str(e.get(k) or "") for k in ("mjml_source", "plain_text", "subject", "subject_preview")) + " " + json.dumps(e.get("visual_editor_tree") or {}, ensure_ascii=False)


def _ids_modeles(automation):
    ids = []
    for n in (automation or {}).get("nodes") or []:
        cfg = n.get("config") or {}
        if n.get("type") == "email" and cfg.get("template_id"):
            ids.append(cfg["template_id"])
    return ids


def garde_sequence(a):
    """Avant `automations:activate` et `automations:enroll` : relit CHAQUE modèle de la séquence. Illisible => refus."""
    if getattr(a, "cmd", "") not in ("automations:activate", "automations:enroll"):
        return
    st, d = app_call(a.env, "automations.get", a.workspace, params={"workspace_id": a.workspace, "automation_id": a.id}, method="GET")
    auto = (d or {}).get("automation", d) if isinstance(d, dict) else None
    if st != 200 or not isinstance(auto, dict) or not auto.get("nodes"):
        die(f"REFUS (fail-closed) : séquence {a.id} illisible (HTTP {st}) : je ne peux pas relire ses modèles, donc je n'active ni n'inscris.", code=4)
    for tid in _ids_modeles(auto):
        st, t = app_call(a.env, "templates.get", a.workspace, params={"workspace_id": a.workspace, "id": tid}, method="GET")
        tpl = (t or {}).get("template", t) if isinstance(t, dict) else None
        if st != 200 or not isinstance(tpl, dict):
            die(f"REFUS (fail-closed) : modèle {tid} de la séquence {a.id} illisible (HTTP {st}).", code=4)
        garde_phrases_texte(_texte_modele(tpl), f"le modèle {tid} de la séquence {a.id}")


def check_preview_not_template_name(mjml_source, name, template_id=None):
    """Refuse un MJML dont le <mj-preview> vaut le nom (ou l'id) du gabarit."""
    m = RX_MJ_PREVIEW.search(mjml_source or "")
    if not m:
        return
    preview = _fold_label(m.group(1))
    if not preview:
        return
    candidates = {_fold_label(name)}
    if template_id:
        candidates.add(_fold_label(template_id))
        candidates.add(_fold_label(template_id).replace("-", " "))
    candidates.add(_fold_label(name).replace(" ", "-"))
    candidates.discard("")
    if preview in candidates:
        die(
            f"REFUS : le <mj-preview> vaut le nom interne du gabarit ({m.group(1).strip()!r}).\n"
            f"  Le préheader est le texte d'aperçu LU PAR LE DESTINATAIRE dans sa boîte,\n"
            f"  affiché juste après l'objet — pas un libellé de gestion.\n"
            f"  Incident du 2026-08-07 : des gabarits cold poussés ainsi sur `coldtunnel`\n"
            f"  ont exposé « Ouverture observation » aux prospects ; le 2026-08-24 le même\n"
            f"  libellé est reparti en première ligne du corps texte de 215 mails.\n"
            f"  Corrige au choix :\n"
            f"    • retire le <mj-preview> (recommandé en cold 1-to-1 : la boîte affiche\n"
            f"      alors les premiers mots du corps, comme pour un mail écrit à la main) ;\n"
            f"    • ou écris une VRAIE accroche commerciale destinée au prospect."
        )


def cmd_templates_push(a):
    """Create OR update IDEMPOTENT d'un template email avec le contenu RÉEL d'un
    FICHIER (MJML ou HTML), en CODE MODE (editor_mode=code + mjml_source).

    Pourquoi code mode : Notifuse n'a PAS de convertisseur MJML→visual_editor_tree
    (seulement tree→MJML). Le visual mode exigerait donc de construire l'arbre à la
    main. Le code mode stocke le MJML brut dans email.mjml_source — c'est le chemin
    IA-first natif (cf domain/template.go EmailTemplate.Validate, EditorModeCode).
    Le HTML brut est wrappé dans <mjml><mj-body><mj-raw> pour rester compilable.

    Idempotence : --id fourni → update ; sinon on cherche un template du même name
    → update ; sinon create. --real-send ENVOIE un vrai mail de test (gated).
    """
    plain_text = None
    if a.plain_text_file:
        if not Path(a.plain_text_file).exists():
            die(f"fichier introuvable : {a.plain_text_file}")
        plain_text = Path(a.plain_text_file).read_text(encoding="utf-8")
        if not plain_text.strip():
            die("le fichier texte brut est vide")
        escaped = html.escape(plain_text).replace("\r\n", "\n").replace("\r", "\n").replace("\n", "<br />\n")
        raw = f"<mjml><mj-body><mj-section><mj-column><mj-text>{escaped}</mj-text></mj-column></mj-section></mj-body></mjml>"
        fname = a.plain_text_file.lower()
        is_html = False
    else:
        if not Path(a.file).exists():
            die(f"fichier introuvable : {a.file}")
        raw = Path(a.file).read_text(encoding="utf-8")
        fname = a.file.lower()
        is_html = fname.endswith((".html", ".htm")) or a.as_html
    if is_html and "<mjml" not in raw.lower():
        # wrap HTML brut dans un squelette MJML mj-raw (compilable, pas de réécriture)
        mjml_source = ("<mjml><mj-body><mj-raw>\n" + raw + "\n</mj-raw></mj-body></mjml>")
    else:
        mjml_source = raw

    # Garde-fou amont : un préheader ne doit JAMAIS valoir le nom du gabarit.
    check_preview_not_template_name(mjml_source, a.name, a.id)
    garde_phrases_texte(mjml_source, f"le modèle {a.id or a.name}")

    jwt = jwt_for_route(a.env, "templates.create", a.workspace, prefer_owner=False)

    # résout l'id cible (idempotence par --id puis par name)
    target_id = a.id
    existing = None
    if not target_id:
        _, lst = call_jwt(a.env, "GET", "/api/templates.list", jwt,
                          params={"workspace_id": a.workspace})
        for t in (lst.get("templates") or []):
            if t.get("name") == a.name:
                existing = t
                target_id = t.get("id")
                break
    else:
        _, tg = call_jwt(a.env, "GET", "/api/templates.get", jwt,
                         params={"workspace_id": a.workspace, "id": target_id})
        existing = tg.get("template")
    if not target_id:
        # slug déterministe depuis le name (≤32, [A-Za-z0-9_-])
        slug = re.sub(r"[^A-Za-z0-9_-]", "-", a.name).strip("-")[:32] or f"tpl{int(time.time())}"
        target_id = slug

    test_data = _json_arg(a.test_data) if a.test_data else {}
    email_block = {
        "editor_mode": "code",
        "mjml_source": mjml_source,
        "subject": a.subject or a.name,
        "compiled_preview": mjml_source,
    }
    if plain_text is not None:
        email_block["text"] = plain_text
        email_block["plain_text_only"] = True
    if a.subject_preview is not None:
        email_block["subject_preview"] = a.subject_preview
    if a.sender_id:
        email_block["sender_id"] = a.sender_id
    if a.reply_to:
        email_block["reply_to"] = a.reply_to

    # validation par compile (zéro envoi) — prouve que le MJML compile
    if not a.no_validate:
        cbody = {"workspace_id": a.workspace,
                 "message_id": f"cli-push-{int(time.time())}",
                 "mjml_source": mjml_source, "channel": "email",
                 "subject": email_block["subject"]}
        if test_data:
            cbody["test_data"] = test_data
        cst, cp = call_jwt(a.env, "POST", "/api/templates.compile", jwt, body=cbody)
        if cst not in (200, 201) or (isinstance(cp, dict) and cp.get("error")):
            die(f"compilation MJML échouée (HTTP {cst}) : {cp}. "
                f"Corrige le template ou passe --no-validate.")

    payload = {
        "workspace_id": a.workspace, "id": target_id, "name": a.name[:32],
        "channel": "email", "category": (a.category or "marketing")[:20],
        "email": email_block, "test_data": test_data,
    }
    verb = "templates.update" if existing else "templates.create"
    st, p = call_jwt(a.env, "POST", f"/api/{verb}", jwt, body=payload)
    result = {"action": "update" if existing else "create", "template_id": target_id,
              "http": st, "response": p}

    if a.real_send:
        if not a.to:
            die("--real-send exige --to <email>.")
        # envoi de test via un broadcast n'est pas direct ; on utilise transactional
        # seulement si une notif existe. Ici on signale honnêtement la limite.
        result["test_send"] = ("templates n'a pas d'endpoint d'envoi direct ; "
                               "utilise transactional:send ou broadcasts:send-test "
                               "avec ce template. (--real-send no-op ici)")
    print(json.dumps(result, indent=2, ensure_ascii=False))
    if st not in (200, 201):
        sys.exit(2)


def cmd_list(a):
    """Générique list : <resource>.list en GET avec filtres optionnels."""
    params = {"workspace_id": a.workspace}
    for kv in (getattr(a, "param", None) or []):
        k, _, v = kv.partition("=")
        params[k] = v
    out(*app_call(a.env, f"{a.resource}.list", a.workspace, params=params, method="GET"))


def cmd_get(a):
    params = {"workspace_id": a.workspace, "id": a.id}
    if a.resource == "automations":
        params["automation_id"] = params.pop("id")
    out(*app_call(a.env, f"{a.resource}.get", a.workspace, params=params, method="GET"))


def cmd_delete(a):
    body = {"workspace_id": a.workspace, "id": a.id}
    out(*app_call(a.env, f"{a.resource}.delete", a.workspace, body=body, method="POST"))


# broadcasts
def cmd_broadcasts_create(a):
    body = _json_arg(a.data) or {}
    body.setdefault("workspace_id", a.workspace)
    out(*app_call(a.env, "broadcasts.create", a.workspace, body=body, method="POST"))


def cmd_broadcasts_action(a):
    body = {"workspace_id": a.workspace, "id": a.id}
    out(*app_call(a.env, f"broadcasts.{a.action}", a.workspace, body=body, method="POST"))


def cmd_broadcasts_schedule(a):
    body = {"workspace_id": a.workspace, "id": a.id}
    if a.at:
        try:
            scheduled = datetime.fromisoformat(a.at.replace("Z", "+00:00"))
        except ValueError as exc:
            die(f"date ISO invalide pour --at : {a.at} ({exc})")
        if scheduled.tzinfo is not None:
            scheduled = scheduled.astimezone(timezone.utc)
            body["timezone"] = "UTC"
        body["scheduled_date"] = scheduled.strftime("%Y-%m-%d")
        body["scheduled_time"] = scheduled.strftime("%H:%M")
        body["send_now"] = False
    else:
        body["send_now"] = True
    out(*app_call(a.env, "broadcasts.schedule", a.workspace, body=body, method="POST"))


def cmd_broadcasts_send_test(a):
    if not a.real_send:
        die("broadcasts:send-test envoie un VRAI mail de test → exige --real-send "
            "(staging route vers la boîte Lark de Robert). Préfère verify/dry-run.")
    body = {"workspace_id": a.workspace, "broadcast_id": a.id, "recipient_email": a.email}
    out(*app_call(a.env, "broadcasts.sendToIndividual", a.workspace, body=body, method="POST"))


# templates
def cmd_templates_create(a):
    body = _json_arg(a.data) or {}
    garde_phrases_texte(json.dumps(body, ensure_ascii=False), "le modèle à créer")
    body.setdefault("workspace_id", a.workspace)
    out(*app_call(a.env, "templates.create", a.workspace, body=body, method="POST"))


def cmd_templates_compile(a):
    # templates.compile rend un visual_editor_tree MJML (PAS un template_id) +
    # message_id requis. Soit on fournit --tree (l'arbre), soit --id pour récupérer
    # l'arbre du template existant via templates.get, puis on compile.
    body = {"workspace_id": a.workspace, "message_id": f"cli-compile-{int(time.time())}"}
    if a.tree:
        body["visual_editor_tree"] = _json_arg(a.tree)
    elif a.id:
        jwt = jwt_for_route(a.env, "templates.get", a.workspace)
        _, tg = call_jwt(a.env, "GET", "/api/templates.get", jwt,
                         params={"workspace_id": a.workspace, "id": a.id})
        tpl = tg.get("template", tg)
        tree = (tpl.get("email") or {}).get("visual_editor_tree")
        if not tree:
            die(f"template {a.id} sans visual_editor_tree (rien à compiler).")
        body["visual_editor_tree"] = tree
    else:
        die("--tree @file.json (arbre MJML) OU --id <template_id> requis.")
    if a.data:
        body["test_data"] = _json_arg(a.data)
    if a.body:
        body.update(_json_arg(a.body))
    out(*app_call(a.env, "templates.compile", a.workspace, body=body, method="POST"))


# contacts
def cmd_contacts_count(a):
    out(*app_call(a.env, "contacts.count", a.workspace, params={"workspace_id": a.workspace}, method="GET"))


def cmd_contacts_get(a):
    out(*app_call(a.env, "contacts.getByEmail", a.workspace,
                  params={"workspace_id": a.workspace, "email": a.email}, method="GET"))


def cmd_contacts_upsert(a):
    contact = _json_arg(a.data) if a.data else {"email": a.email}
    body = {"workspace_id": a.workspace, "contact": contact}
    out(*app_call(a.env, "contacts.upsert", a.workspace, body=body, method="POST"))


# Patch 2026-10-04 (audit skill distribue) : le skill AGENTS.md distribue
# documentait `contacts:import --file contacts.csv --list-id <id>` -- deux
# flags qui n'ont JAMAIS existe (la vraie commande attendait --data JSON +
# --lists). Plutot que de corriger juste la doc, on ajoute le CSV reel cote
# CLI : plus naturel pour un client qui exporte depuis un tableur, et
# borne en lots pour ne pas timeout / payload-trop-gros sur un import de
# 100 000 lignes (cf mission "fournisseur destinataire a l'import").
_CONTACTS_IMPORT_BATCH_SIZE = 500


def _csv_number(v, where):
    """Pure : le nombre écrit dans une cellule (virgule ou point décimal)."""
    t = str(v).strip().replace("\u202f", "").replace("\u00a0", "").replace(" ", "").replace(",", ".")
    try:
        n = float(t)
    except ValueError:
        die(f"{where} n'est pas un nombre : {v!r}")
    if n != n or n in (float("inf"), float("-inf")):
        die(f"{where} n'est pas un nombre fini : {v!r}")
    return int(n) if n.is_integer() else n


def import_tally(total, status, body, sent):
    """Pure : ajoute le résultat d'UN appel contacts.import au total. Rien n'est réputé importé : seul compte ce que le serveur dit avoir relu dans
    l'espace (`report`, fiche 94). Sans relecture, l'appel est « non vérifié ». Autrefois l'absence d'un champ valait succès (25/11, 806 faux)."""
    total["total_rows"] = total.get("total_rows", 0) + sent
    total["batches"] = total.get("batches", 0) + 1
    for k in ("created", "updated", "failed", "duplicates", "verified"):
        total.setdefault(k, 0)
    states = total.setdefault("_states", [])
    ops = body.get("operations") if isinstance(body, dict) else None
    if status not in (200, 201) or not isinstance(ops, list):
        total["failed"] += sent
        states.append("echec")
        total.setdefault("errors", []).append({"http": status, "error": (body or {}).get("error") if isinstance(body, dict) else str(body)[:200]})
        return total
    for o in ops:
        if o.get("action") in ("create", "update"):
            total["created" if o["action"] == "create" else "updated"] += 1
        else:
            total["failed"] += 1
            if len(total.setdefault("errors", [])) < 20:
                total["errors"].append({"email": o.get("email") or "", "error": o.get("error") or "refusé"})
    rep = body.get("report")
    if not isinstance(rep, dict) or rep.get("verified") is None:
        states.append("non_verifie")
        return total
    total["duplicates"] += rep.get("duplicates") or 0
    total["verified"] += rep["verified"]
    for lid, l in (rep.get("lists") or {}).items():
        cur = total.setdefault("lists", {}).setdefault(lid, {"subscribed": 0, "other": 0, "absent": 0})
        for k in ("subscribed", "other", "absent"):
            cur[k] += l.get(k) or 0
        if l.get("unknown"):
            cur["unknown"] = True  # la liste n'existe pas dans l'espace
    for motif, n in (rep.get("hors_envoi") or {}).items():  # adresses mortes : entrées, mais inscrites « bounced »
        cur = total.setdefault("hors_envoi", {})
        cur[motif] = cur.get(motif, 0) + n
    states.append(rep.get("state") or "non_verifie")
    return total


def import_state(total):
    """Pure : l'état d'ensemble et son code de sortie (0 complet, 1 incomplet, 2 non abouti)."""
    states = set(total.pop("_states", []))
    if states == {"complet"}:
        return "complet", 0
    if states == {"echec"}:
        return "echec", 1
    if not states or "non_verifie" in states:
        return "non_verifie", 2
    return "partiel", 1


def _read_contacts_csv(path):
    """Lit un CSV (premiere ligne = en-tetes) et retourne une liste de dicts.
    Colonne 'email' obligatoire (au moins une ligne non vide). Toutes les
    autres colonnes sont transmises telles quelles -- c'est l'API qui valide
    les champs reconnus, pas le CLI."""
    try:
        f = open(path, "r", encoding="utf-8-sig", newline="")
    except OSError as e:
        die(f"impossible de lire {path} : {e}")
    with f:
        reader = csv.DictReader(f)
        if not reader.fieldnames or "email" not in reader.fieldnames:
            die(f"{path} : en-tete 'email' manquant (colonnes trouvees : {reader.fieldnames}).")
        rows, sans_email = [], 0
        for i, row in enumerate(reader, start=2):  # 1 = en-tete
            email = (row.get("email") or "").strip()
            if not email:
                sans_email += 1
                continue
            contact = {k: v for k, v in row.items() if v not in (None, "")}
            contact["email"] = email
            # custom_json_1..5 : un CSV ne porte que du texte ; l'API attend un OBJET. Sans ce parse, le segment
            # écrit par `odh export notifuse` (boucle empirique ODH-0183) arrivait en chaîne et était perdu (24/10).
            for k in list(contact):
                if k.startswith("custom_json_"):
                    try:
                        contact[k] = json.loads(contact[k])
                    except (TypeError, ValueError) as e:
                        die(f"{path} ligne {i} : {k} n'est pas du JSON valide ({e}) : {contact[k]!r}")
                elif k.startswith("custom_number_"):
                    # Un CSV ne porte que du texte ; l'API attend un nombre et refuse tout le contact (25/11 : 806 lignes perdues).
                    contact[k] = _csv_number(contact[k], f"{path} ligne {i} : {k}")
            rows.append(contact)
        if sans_email:
            print(f"{path} : {sans_email} ligne(s) sans email, non envoyée(s)", file=sys.stderr)
        return rows


def cmd_contacts_import(a):
    csv_path = getattr(a, "file", None)
    if csv_path and a.data:
        die("--file et --data sont exclusifs (un seul mode d'import à la fois).")
    if not csv_path and not a.data:
        die("il faut --data (tableau JSON) ou --file (CSV avec en-tete email,...).")

    lists = getattr(a, "lists", None)
    subscribe_to_lists = [l.strip() for l in lists.split(",") if l.strip()] if lists else None

    contacts = _read_contacts_csv(csv_path) if csv_path else _json_arg(a.data)
    if not isinstance(contacts, list):
        die("--data doit être un tableau JSON de contacts (ou @file.json).")
    if not contacts:
        die(f"{csv_path or '--data'} : aucun contact avec un email non vide.")
    total, ops = {}, []
    for chunk in split_batches(contacts, _CONTACTS_IMPORT_BATCH_SIZE):
        body = {"workspace_id": a.workspace, "contacts": chunk}
        if subscribe_to_lists:
            body["subscribe_to_lists"] = subscribe_to_lists
        status, resp = app_call(a.env, "contacts.import", a.workspace, body=body, method="POST")
        import_tally(total, status, resp, len(chunk))
        if not csv_path and isinstance(resp, dict):
            ops += resp.get("operations") or []
    state, code = import_state(total)
    res = {"state": state, **total}
    if not csv_path:
        res["operations"] = ops
    out(200, res)
    if total.get("hors_envoi"):
        print(f"{sum(total['hors_envoi'].values())} adresse(s) déjà connue(s) comme mortes : entrées dans l'espace, aucun mail ne leur sera envoyé.", file=sys.stderr)
    if code:
        print({"echec": "ÉCHEC : rien n'est entré dans l'espace.", "partiel": "PARTIEL : lire failed, verified, lists et errors.",
               "non_verifie": "NON ABOUTI : le résultat n'a pas pu être relu dans l'espace."}[state], file=sys.stderr)
        sys.exit(code)


def cmd_contacts_delete(a):
    body = {"workspace_id": a.workspace, "email": a.email}
    out(*app_call(a.env, "contacts.delete", a.workspace, body=body, method="POST"))


def cmd_corbeille_list(a):
    out(*app_call(a.env, "veridian/corbeille.list", a.workspace, params={"genre": a.genre, "recherche": a.recherche or ""}, method="GET"))


def cmd_corbeille_restaurer(a):
    out(*app_call(a.env, "veridian/corbeille.restaurer", a.workspace, body={"id": a.id}, method="POST"))


def cmd_corbeille_vider(a):
    out(*app_call(a.env, "veridian/corbeille.vider", a.workspace, body={"id": a.id, "confirme": a.confirme}, method="POST"))


def cmd_lists_subscribe(a):
    contact = {"email": a.email}
    if a.data:
        contact.update(_json_arg(a.data))
    body = {"workspace_id": a.workspace, "contact": contact,
            "list_ids": [l.strip() for l in a.lists.split(",") if l.strip()]}
    out(*app_call(a.env, "lists.subscribe", a.workspace, body=body, method="POST"))


# automations
def cmd_automations_create(a):
    body = {"workspace_id": a.workspace, "automation": _json_arg(a.data)}
    out(*app_call(a.env, "automations.create", a.workspace, body=body, method="POST"))


def cmd_automations_action(a):
    body = {"workspace_id": a.workspace, "automation_id": a.id}
    out(*app_call(a.env, f"automations.{a.action}", a.workspace, body=body, method="POST"))


def cmd_automations_update(a):
    automation = _json_arg(a.data)
    automation.setdefault("id", a.id)
    body = {"workspace_id": a.workspace, "automation": automation}
    out(*app_call(a.env, "automations.update", a.workspace, body=body, method="POST"))


def cmd_automations_enroll(a):
    body = {"workspace_id": a.workspace, "automation_id": a.id,
            "contact_emails": [e.strip() for e in a.emails.split(",") if e.strip()]}
    out(*app_call(a.env, "automations.enroll", a.workspace, body=body, method="POST"))


# transactional
def cmd_transactional_create(a):
    body = {"workspace_id": a.workspace, "notification": _json_arg(a.data)}
    out(*app_call(a.env, "transactional.create", a.workspace, body=body, method="POST"))


def cmd_transactional_send(a):
    if not a.real_send:
        die("transactional:send envoie un VRAI mail → exige --real-send "
            "(staging route vers la boîte Lark de Robert).")
    notif = {"id": a.id, "contact": {"email": a.email}, "channels": ["email"]}
    if a.data:
        notif["data"] = _json_arg(a.data)
    body = {"workspace_id": a.workspace, "notification": notif}
    out(*app_call(a.env, "transactional.send", a.workspace, body=body, method="POST"))


# webhooks
def cmd_webhooks_create(a):
    body = {"workspace_id": a.workspace, "name": a.name, "url": a.url,
            "event_types": [e.strip() for e in (a.events or "").split(",") if e.strip()]}
    out(*app_call(a.env, "webhookSubscriptions.create", a.workspace, body=body, method="POST"))


def cmd_webhooks_action(a):
    body = {"workspace_id": a.workspace, "id": a.id}
    out(*app_call(a.env, f"webhookSubscriptions.{a.action}", a.workspace, body=body, method="POST"))


def cmd_webhooks_deliveries(a):
    out(*app_call(a.env, "webhookSubscriptions.deliveries", a.workspace,
                  params={"workspace_id": a.workspace, "id": a.id}, method="GET"))


# ---- admin (HMAC) ----
def cmd_admin_tenants(a):
    q = []
    if a.prefix:
        q.append(f"prefix={urllib.parse.quote(a.prefix)}")
    if a.orphans:
        q.append("include_orphans=true")
    if a.limit:
        q.append(f"limit={a.limit}")
    qs = ("?" + "&".join(q)) if q else ""
    out(*call_hmac(a.env, "GET", f"/api/veridian/admin/tenants{qs}", None))


def cmd_admin_grant(a):
    body = {"tenant_id": a.tenant_id}
    if a.reason:
        body["reason"] = a.reason
    out(*call_hmac(a.env, "POST", "/api/veridian/admin/grant-unlimited", body))


def cmd_admin_gc(a):
    body = {"dry_run": a.dry_run}
    if a.cap:
        body["cap"] = a.cap
    if a.include_clients:
        body["include_orphans"] = True
    out(*call_hmac(a.env, "POST", "/api/veridian/admin/gc-orphan-workspace-dbs", body))


# ---- admins d'espace (rôle « admin » : tous les droits d'un propriétaire sauf supprimer l'espace, transférer la propriété,
# retirer un propriétaire). Route HMAC Hub /api/hub/workspace-admins. Une PERSONNE du Hub (hub_user_id), jamais une adresse.
WORKSPACE_ADMINS_ROUTE = "/api/hub/workspace-admins"
_WSADMIN_ERRORS = {
    "user_not_in_app": "cette personne du Hub n'a pas de compte dans l'app : la relier d'abord (sync-member / attach-member).",
    "not_a_member": "cette personne n'est pas membre de l'espace : l'attacher d'abord (tenants:attach-member).",
    "tenant_not_found": "espace inconnu : rien n'a été modifié.",
    "admin_withdrawn": "le rôle admin a été retiré à cette personne : --reinstate pour le rétablir.",
    "is_owner": "cette personne est propriétaire : le rôle admin ne s'applique pas à un propriétaire.",
}
_UUID_RE = re.compile(r"^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")


def _hub_user_uuid(value, flag):
    """UUID d'une personne du Hub, ou refus (sortie 2). Une adresse n'est JAMAIS acceptée (fiche 89)."""
    if not value or not _UUID_RE.match(value):
        die(f"{flag} : l'UUID de la personne du Hub (36 caractères) est requis, jamais une adresse "
            f"({'adresse refusée' if value and '@' in value else 'valeur invalide'}).", code=2)
    return value.lower()


def _error_code(payload):
    if isinstance(payload, dict):
        for k in ("code", "error"):
            if isinstance(payload.get(k), str):
                return payload[k]
    return ""


def _wsadmin_change(a, action):
    body = {"workspace_id": a.workspace, "hub_user_id": _hub_user_uuid(a.hub_user_id, "--hub-user-id"),
            "action": action, "reason": a.reason}
    if a.actor_hub_user_id:
        body["actor_hub_user_id"] = _hub_user_uuid(a.actor_hub_user_id, "--actor-hub-user-id")
    if action == "grant":
        body["reinstate"] = bool(a.reinstate)
    if not a.yes:
        print(f"DRY-RUN (rien n'est envoyé) : POST {WORKSPACE_ADMINS_ROUTE}")
        print(json.dumps(body, indent=2, ensure_ascii=False))
        print("Ajoute --yes pour l'exécuter.", file=sys.stderr)
        return
    st, p = call_hmac(a.env, "POST", WORKSPACE_ADMINS_ROUTE, body)
    hint = _WSADMIN_ERRORS.get(_error_code(p))
    if st not in (200, 201) and hint:
        print(f"✗ {hint}", file=sys.stderr)
    out(st, p)


def cmd_workspace_admins_grant(a):
    _wsadmin_change(a, "grant")


def cmd_workspace_admins_revoke(a):
    _wsadmin_change(a, "revoke")


def cmd_workspace_admins_list(a):
    q = urllib.parse.urlencode({"workspace_id": a.workspace})
    st, p = call_hmac(a.env, "GET", f"{WORKSPACE_ADMINS_ROUTE}?{q}")
    if st == 200 and not (isinstance(p, dict) and isinstance(p.get("members"), list)):
        die("réponse sans liste de membres (route absente de cette version ?) : rôles NON LUS.", code=2)
    out(st, p)


OWNER_EXISTS_MSG = "un autre propriétaire humain existe ; --transfer pour lui retirer la propriété"


def cmd_admin_attach_owner(a):
    """admin:attach-owner : rattache un propriétaire à un espace. Sans --transfer, le serveur refuse (409 owner_exists) si un
    autre propriétaire humain existe : rien n'est muté. ⚠ --transfer RÉTROGRADE l'ancien propriétaire (TransferOwnership)."""
    body = _json_arg(a.data) or {}
    if not isinstance(body, dict):
        die("--data : un objet JSON est attendu.", code=2)
    body.pop("transfer", None)  # le drapeau seul décide : jamais de transfert glissé dans --data
    if a.transfer:
        body["transfer"] = True
        if not a.yes:
            print("DRY-RUN (rien n'est envoyé) : POST /api/veridian/admin/attach-owner")
            print(json.dumps(body, indent=2, ensure_ascii=False))
            print("⚠ --transfer rétrograde l'ancien propriétaire de l'espace. Ajoute --yes pour l'exécuter.", file=sys.stderr)
            return
    st, p = call_hmac(a.env, "POST", "/api/veridian/admin/attach-owner", body)
    if st == 409 and _error_code(p) == "owner_exists":
        die(OWNER_EXISTS_MSG + ". Rien n'a été modifié.", code=2)
    out(st, p)


def cmd_admin_stats(a):
    out(*call_hmac(a.env, "GET", "/api/veridian/admin/test-tenants-stats", None))


def cmd_admin_cold_simulate(a):
    body = {"mode": a.mode, "workspace_id": a.workspace}
    if a.data:
        body.update(_json_arg(a.data))
    out(*call_hmac(a.env, "POST", "/api/veridian/admin/cold-simulate", body))


# ---- generic escape hatch ----
def cmd_api(a):
    rv = a.resource.lstrip("/")
    if rv.startswith("api/"):
        rv = rv[4:]
    method = a.method.upper()
    params = {}
    for kv in (a.param or []):
        k, _, v = kv.partition("=")
        params[k] = v
    body = _json_arg(a.data) if a.data else None
    auth = a.auth or "auto"

    # Tenant/admin/HMAC routes
    route = f"/api/{rv}"
    is_hmac = auth == "hmac" or (auth == "auto" and any(route.startswith(p) for p in HMAC_PREFIXES))
    if is_hmac:
        if method == "GET" and params:
            route = route + "?" + urllib.parse.urlencode(params)
        out(*call_hmac(a.env, method, route, body))
        return

    if auth == "none":
        url = BASES[a.env] + route
        if method == "GET" and params:
            url += "?" + urllib.parse.urlencode(params)
        out(*_request(url, method, {"Content-Type": "application/json"},
                      json.dumps(body) if body is not None else None))
        return

    # JWT app route
    ws = a.workspace or params.get("workspace_id") or (body or {}).get("workspace_id")
    if not ws:
        die("--workspace requis pour une route applicative JWT (sauf --auth none/hmac).")
    prefer_owner = auth == "owner"
    jwt = jwt_for_route(a.env, rv, ws, prefer_owner)
    if method == "GET":
        q = dict(params)
        q.setdefault("workspace_id", ws)
        out(*call_jwt(a.env, "GET", route, jwt, params=q))
    else:
        b = dict(body or {})
        b.setdefault("workspace_id", ws)
        out(*call_jwt(a.env, "POST", route, jwt, body=b))


# ================================================================ COUVERTURE
# TOTALE (mission 2026-10-03) — commandes dédiées pour les routes listées par
# Robert comme utiles à la prospection, puis mécanique générique pour le
# reste du long tail (blog/tasks/setup/user/system settings/veridian admin
# extras/tenants lifecycle...). Cf. EXISTING_COMMAND_ROUTES plus haut pour ce
# qui était déjà couvert avant cette mission.

# ---- contactLists.* (prospection : qui est dans quelle liste, à quel statut)
def cmd_contactlists_get_by_ids(a):
    jwt = apikey_for(a.env, a.workspace)
    params = {"workspace_id": a.workspace, "email": a.email, "list_id": a.id}
    out(*call_jwt(a.env, "GET", "/api/contactLists.getByIDs", jwt, params=params))


def cmd_contactlists_by_list(a):
    jwt = apikey_for(a.env, a.workspace)
    params = {"workspace_id": a.workspace, "list_id": a.id}
    out(*call_jwt(a.env, "GET", "/api/contactLists.getContactsByList", jwt, params=params))


def cmd_contactlists_by_contact(a):
    jwt = apikey_for(a.env, a.workspace)
    params = {"workspace_id": a.workspace, "email": a.email}
    out(*call_jwt(a.env, "GET", "/api/contactLists.getListsByContact", jwt, params=params))


def cmd_contactlists_update_status(a):
    jwt = apikey_for(a.env, a.workspace)
    body = {"workspace_id": a.workspace, "email": a.email, "list_id": a.id, "status": a.status}
    out(*call_jwt(a.env, "POST", "/api/contactLists.updateStatus", jwt, body=body))


def cmd_contactlists_remove(a):
    jwt = apikey_for(a.env, a.workspace)
    body = {"workspace_id": a.workspace, "email": a.email, "list_id": a.id}
    out(*call_jwt(a.env, "POST", "/api/contactLists.removeContact", jwt, body=body))


# ---- automations.nodeExecutions (où est bloqué un contact dans l'automation)
def cmd_automations_node_executions(a):
    jwt = apikey_for(a.env, a.workspace)
    params = {"workspace_id": a.workspace, "automation_id": a.id, "email": a.email}
    out(*call_jwt(a.env, "GET", "/api/automations.nodeExecutions", jwt, params=params))


# ---- queue:entries / queue:cancel (file d'envoi : lister, annuler avec motif et journal)
def cmd_queue_entries(a):
    jwt = apikey_for(a.env, a.workspace)
    params = {"workspace_id": a.workspace, "automation_id": a.automation, "node_id": a.node,
              "profile_id": a.profile, "class": a.klass, "status": a.status, "cursor": a.cursor,
              "limit": str(a.limit)}
    params = {k: v for k, v in params.items() if v not in (None, "")}
    out(*call_jwt(a.env, "GET", "/api/veridian/queue.entries", jwt, params=params))


def cmd_queue_cancel(a):
    if not a.automation and not a.entry:
        die("queue:cancel exige --automation X ou --entry ID (jamais toute la file).")
    if not a.reason or not a.reason.strip():
        die("queue:cancel exige --reason (il entre dans le journal).")
    if not 1 <= a.limit <= 500:
        die("--limit doit être compris entre 1 et 500.")
    body = {"workspace_id": a.workspace, "automation_id": a.automation, "node_id": a.node,
            "profile_id": a.profile, "class": a.klass, "status": a.status, "entry_ids": a.entry or None,
            "reason": a.reason, "limit": a.limit, "dry_run": not a.yes}
    body = {k: v for k, v in body.items() if v is not None}
    jwt = apikey_for(a.env, a.workspace)
    if not a.yes:
        print("DRY-RUN : aucune entrée supprimée (dry_run=true). Relancer avec --yes pour annuler.", file=sys.stderr)
    out(*call_jwt(a.env, "POST", "/api/veridian/queue.cancel", jwt, body=body))


# ---- automations:enrollments (qui est inscrit, statut, noeud courant, prochaine date ; curseur)
def cmd_automations_enrollments(a):
    jwt = apikey_for(a.env, a.workspace)
    params = {"workspace_id": a.workspace, "automation_id": a.id, "limit": str(a.limit)}
    if a.status:
        params["status"] = a.status
    if a.cursor:
        params["cursor"] = a.cursor
    out(*call_jwt(a.env, "GET", "/api/automations.enrollments", jwt, params=params))


# ---- templates.update direct (sans repasser par tout le contenu, cf templates:push)
def cmd_templates_update(a):
    body = _json_arg(a.data) or {}
    garde_phrases_texte(json.dumps(body, ensure_ascii=False), f"le modèle {a.id}")
    body.setdefault("workspace_id", a.workspace)
    body.setdefault("id", a.id)
    out(*app_call(a.env, "templates.update", a.workspace, body=body, method="POST"))


# ---- segments.update / segments.preview
def cmd_segments_update(a):
    body = _json_arg(a.data) or {}
    body.setdefault("workspace_id", a.workspace)
    body.setdefault("id", a.id)
    out(*app_call(a.env, "segments.update", a.workspace, body=body, method="POST"))


def cmd_segments_preview(a):
    body = {"workspace_id": a.workspace, "tree": _json_arg(a.tree)}
    if a.limit:
        body["limit"] = a.limit
    out(*app_call(a.env, "segments.preview", a.workspace, body=body, method="POST"))


# ---- messages.broadcastStats
def cmd_messages_broadcast_stats(a):
    jwt = apikey_for(a.env, a.workspace)
    params = {"workspace_id": a.workspace, "broadcast_id": a.id}
    out(*call_jwt(a.env, "GET", "/api/messages.broadcastStats", jwt, params=params))


# ---- settings.testSmtp (SMTP du WORKSPACE, via la route applicative — distinct
# de system:settings-test-smtp qui teste le SMTP SYSTÈME root, cf plus bas)
def cmd_workspace_test_smtp(a):
    body = {"workspace_id": a.workspace, "integration_id": a.id}
    out(*app_call(a.env, "settings.testSmtp", a.workspace, body=body, method="POST"))


# ---- webhookSubscriptions.update / eventTypes
def cmd_webhooks_update(a):
    body = _json_arg(a.data) or {}
    body["workspace_id"] = a.workspace
    body["id"] = a.id
    if a.name:
        body["name"] = a.name
    if a.url:
        body["url"] = a.url
    if a.events:
        body["event_types"] = [e.strip() for e in a.events.split(",") if e.strip()]
    if a.enabled is not None:
        body["enabled"] = a.enabled
    out(*app_call(a.env, "webhookSubscriptions.update", a.workspace, body=body, method="POST"))


def cmd_webhooks_event_types(a):
    out(*app_call(a.env, "webhookSubscriptions.eventTypes", a.workspace, method="GET"))


# ---- customEvents.import (bulk, --data tableau JSON ou --file)
def cmd_events_import(a):
    events = _json_arg(a.data) if a.data else json.loads(Path(a.file).read_text())
    body = {"workspace_id": a.workspace, "events": events}
    out(*app_call(a.env, "customEvents.import", a.workspace, body=body, method="POST"))


# ---- contacts.getByExternalID
def cmd_contacts_get_by_external_id(a):
    jwt = apikey_for(a.env, a.workspace)
    params = {"workspace_id": a.workspace, "external_id": a.external_id}
    out(*call_jwt(a.env, "GET", "/api/contacts.getByExternalID", jwt, params=params))


# ---- transactional.update / testTemplate
def cmd_transactional_update(a):
    updates = _json_arg(a.data) or {}
    body = {"workspace_id": a.workspace, "id": a.id, "updates": updates}
    out(*app_call(a.env, "transactional.update", a.workspace, body=body, method="POST"))


def cmd_transactional_test_template(a):
    body = {"workspace_id": a.workspace, "template_id": a.template_id,
            "integration_id": a.integration_id, "sender_id": a.sender_id,
            "recipient_email": a.email, "language": a.language or "en"}
    if a.options:
        body["email_options"] = _json_arg(a.options)
    out(*app_call(a.env, "transactional.testTemplate", a.workspace, body=body, method="POST"))


# ================================================================ long tail
# générique : tout le reste des routes resource.verb sans commande dédiée
# (blog*, templateBlocks*, tasks*, workspaces.{list,create,delete,
# deleteInvitation,verifyInvitationToken}, demo.reset,
# llm.chat, webhooks.register/status (inbound provider, DISTINCT de
# webhookSubscriptions), inboundWebhookEvents.list, timeline.list,
# veridian/{workspaces.inviteMember,messages.*,templates.deliverabilityScore,
# emailProfiles.usage}). Flags : --id (mappé au nom de paramètre attendu via
# GENERIC_ID_PARAM), --param k=v (GET), --set k=v (POST simple), --data/--file
# (corps complexe). Auth toujours owner JWT (a tous les droits ; évite les
# 403 d'un apikey sans permission précise — cf apikey_for qui retombe sur
# owner de toute façon en l'absence de NOTIFUSE_API_KEY).
GENERIC_ID_PARAM = {
    "blogPosts.get": "id", "blogPosts.delete": "id", "blogPosts.update": "id",
    "blogPosts.publish": "id", "blogPosts.unpublish": "id",
    "blogCategories.get": "id", "blogCategories.delete": "id", "blogCategories.update": "id",
    "blogThemes.get": "id", "blogThemes.update": "id", "blogThemes.publish": "id",
    "templateBlocks.get": "id", "templateBlocks.delete": "id", "templateBlocks.update": "id",
    "tasks.get": "id", "tasks.delete": "id", "tasks.reset": "id", "tasks.trigger": "id",
    "workspaces.delete": "id", "workspaces.deleteInvitation": "id",
    "broadcasts.refreshGlobalFeed": "broadcast_id", "broadcasts.testRecipientFeed": "broadcast_id",
}

# (resource.verb, méthode HTTP, nom de commande CLI, workspace requis ?)
GENERIC_RESOURCE_ROUTES = [
    ("blogCategories.list", "GET", "blog:categories-list", True),
    ("blogCategories.get", "GET", "blog:categories-get", True),
    ("blogCategories.create", "POST", "blog:categories-create", True),
    ("blogCategories.update", "POST", "blog:categories-update", True),
    ("blogCategories.delete", "POST", "blog:categories-delete", True),
    ("blogPosts.list", "GET", "blog:posts-list", True),
    ("blogPosts.get", "GET", "blog:posts-get", True),
    ("blogPosts.create", "POST", "blog:posts-create", True),
    ("blogPosts.update", "POST", "blog:posts-update", True),
    ("blogPosts.delete", "POST", "blog:posts-delete", True),
    ("blogPosts.publish", "POST", "blog:posts-publish", True),
    ("blogPosts.unpublish", "POST", "blog:posts-unpublish", True),
    ("blogThemes.list", "GET", "blog:themes-list", True),
    ("blogThemes.get", "GET", "blog:themes-get", True),
    ("blogThemes.getPublished", "GET", "blog:themes-get-published", True),
    ("blogThemes.create", "POST", "blog:themes-create", True),
    ("blogThemes.update", "POST", "blog:themes-update", True),
    ("blogThemes.publish", "POST", "blog:themes-publish", True),
    ("templateBlocks.list", "GET", "template-blocks:list", True),
    ("templateBlocks.get", "GET", "template-blocks:get", True),
    ("templateBlocks.create", "POST", "template-blocks:create", True),
    ("templateBlocks.update", "POST", "template-blocks:update", True),
    ("templateBlocks.delete", "POST", "template-blocks:delete", True),
    ("tasks.list", "GET", "tasks:list", True),
    ("tasks.get", "GET", "tasks:get", True),
    ("tasks.create", "POST", "tasks:create", True),
    ("tasks.delete", "POST", "tasks:delete", True),
    ("tasks.reset", "POST", "tasks:reset", True),
    ("tasks.trigger", "POST", "tasks:trigger", True),
    ("broadcasts.update", "POST", "broadcasts:update", True),
    ("broadcasts.getTestResults", "GET", "broadcasts:getTestResults", True),
    ("broadcasts.selectWinner", "POST", "broadcasts:selectWinner", True),
    ("broadcasts.refreshGlobalFeed", "POST", "broadcasts:refreshGlobalFeed", True),
    ("broadcasts.testRecipientFeed", "POST", "broadcasts:testRecipientFeed", True),
    ("workspaces.list", "GET", "workspaces:list", False),
    ("workspaces.create", "POST", "workspaces:create", False),
    ("workspaces.delete", "POST", "workspaces:delete", True),
    ("workspaces.deleteInvitation", "POST", "workspaces:delete-invitation", True),
    ("llm.chat", "POST", "llm:chat", True),
    ("email.testProvider", "POST", "integrations:test-provider", True),
    ("inboundWebhookEvents.list", "GET", "inbound-events:list", True),
    ("timeline.list", "GET", "timeline:list", True),
    ("veridian/messages.engagementByClass", "GET", "veridian:engagement-by-class", True),
    ("veridian/messages.replyStats", "GET", "veridian:reply-stats", True),
    ("automations.exitContact", "POST", "automations:exit-contact", True),
    ("automations.resetContact", "POST", "automations:reset-contact", True),
    ("veridian/messages.reputationStatus", "GET", "veridian:reputation-status", True),
    ("veridian/templates.deliverabilityScore", "GET", "veridian:deliverability-score", True),
    ("veridian/emailProfiles.usage", "GET", "veridian:email-profile-usage", True),
    ("veridian/workspaces.inviteMember", "POST", "veridian:invite-member", True),
]


def cmd_generic_rv(a):
    rv = a._rv
    method = a._method
    ws = a.workspace if getattr(a, "workspace", None) and a.workspace != "-" else None
    route = f"/api/{rv}"
    if method == "GET":
        params = {}
        if ws:
            params["workspace_id"] = ws
        if getattr(a, "id", None):
            params[GENERIC_ID_PARAM.get(rv, "id")] = a.id
        for kv in (getattr(a, "param", None) or []):
            k, _, v = kv.partition("=")
            params[k] = v
        jwt = owner_jwt(a.env, ws) if ws else None
        if jwt:
            out(*call_jwt(a.env, "GET", route, jwt, params=params))
        else:
            out(*call_anon(a.env, "GET", route, params=params))
        return
    body = _json_arg(getattr(a, "data", None)) or {}
    if ws:
        body.setdefault("workspace_id", ws)
    if getattr(a, "id", None):
        body.setdefault(GENERIC_ID_PARAM.get(rv, "id"), a.id)
    for kv in (getattr(a, "set", None) or []):
        k, _, v = kv.partition("=")
        body[k] = v
    jwt = owner_jwt(a.env, ws) if ws else None
    if jwt:
        out(*call_jwt(a.env, "POST", route, jwt, body=body))
    else:
        out(*call_anon(a.env, "POST", route, body=body))


# ---- long tail : routes RAW (chemin direct, pas resource.verb), placeholders
# {id}/{tenantId} substitués depuis --id/--tenant-id. auth: hmac|owner|none.
RAW_ROUTES = [
    # Mission 2026-10-04 (audit CLI, coverage Go=199 vs CLI=195) : cette
    # route de la mission "API & agents" n'avait aucune commande dediee.
    # createAgentInstallToken exige le JWT owner du workspace cible.
    # (agent:exchange-token est a part, bespoke : voir cmd_agent_exchange_token
    # -- reponse text/plain KEY=VALUE, pas JSON, incompatible avec
    # cmd_raw_generic qui json.loads() sans condition.)
    ("agent:install-token", "POST", "/api/workspaces.createAgentInstallToken", "owner", []),
    ("tenants:update-plan", "POST", "/api/tenants/update-plan", "hmac", []),
    ("tenants:suspend", "POST", "/api/tenants/suspend", "hmac", []),
    ("tenants:resume", "POST", "/api/tenants/resume", "hmac", []),
    ("tenants:delete-one", "DELETE", "/api/tenants/{id}", "hmac", ["id"]),
    ("tenants:soft-delete", "POST", "/api/tenants/{id}/soft-delete", "hmac", ["id"]),
    ("tenants:restore", "POST", "/api/tenants/{id}/restore", "hmac", ["id"]),
    ("tenants:purge", "POST", "/api/tenants/{id}/purge", "hmac", ["id"]),
    ("tenants:touch", "POST", "/api/tenants/{id}/touch", "hmac", ["id"]),
    ("tenants:usage-summary", "GET", "/api/tenants/{id}/usage-summary", "hmac", ["id"]),
    ("tenants:limits", "GET", "/api/tenants/{id}/limits", "hmac", ["id"]),
    ("tenants:health", "GET", "/api/tenants/{id}/health", "hmac", ["id"]),
    ("tenants:rotate-api-key", "POST", "/api/tenants/{id}/rotate-api-key", "hmac", ["id"]),
    ("tenants:transfer-owner", "POST", "/api/tenants/{id}/transfer-owner", "hmac", ["id"]),
    ("tenants:sync-member", "POST", "/api/tenants/{id}/sync-member", "hmac", ["id"]),
    ("tenants:remove-member", "POST", "/api/tenants/{id}/remove-member", "hmac", ["id"]),
    ("tenants:restore-member", "POST", "/api/tenants/{id}/restore-member", "hmac", ["id"]),
    ("tenants:attach-member", "POST", "/api/tenants/{tenantId}/attach-member", "hmac", ["tenantId"]),
    ("tenants:freeze-member", "POST", "/api/tenants/{tenantId}/freeze-member", "hmac", ["tenantId"]),
    ("tenants:unfreeze-member", "POST", "/api/tenants/{tenantId}/unfreeze-member", "hmac", ["tenantId"]),
    ("veridian:workspaces-attach-member", "POST",
     "/api/veridian/workspaces/{tenantId}/attach-member", "hmac", ["tenantId"]),
    ("admin:cache-invalidate", "POST", "/api/veridian/admin/cache/invalidate", "hmac", []),
    ("admin:pricing-cache", "GET", "/api/veridian/admin/pricing-cache", "hmac", []),
    # Liste commune des adresses mortes (fiche 124) : --data '{"adresse": "x@y.fr"}' la regarde, "retirer": true la sort de la liste.
    ("admin:adresse-morte", "POST", "/api/veridian/admin/adresses-mortes", "hmac", []),
    ("sso:issue-magic-link", "POST", "/api/sso/issue-magic-link", "hmac", []),
    ("users:by-email", "GET", "/api/users/by-email", "hmac", []),
    ("hub:users", "GET", "/api/hub/users", "hmac", []),
    ("hub:organisation-sync", "POST", "/api/hub/organisations/sync", "hmac", []),
    ("hub:organisation-version", "GET", "/api/hub/organisations/sync", "hmac", []),
    ("hub:abonnement", "POST", "/api/hub/evenements/abonnement", "hmac", []),
    ("hub:tenant-link", "POST", "/api/hub/tenants/link", "hmac", []),
    ("hub:boite-activer", "POST", "/api/hub/emailProfiles.activer", "hmac", []),
    ("hub:ia-fil-get", "GET", "/api/hub/ia/fils/{session}", "hmac", ["session"]),
    ("hub:ia-fil-put", "PUT", "/api/hub/ia/fils/{session}", "hmac", ["session"]),
    ("ia:etat", "GET", "/api/veridian/ia/etat", "owner", []),
    ("organisation:get", "GET", "/api/veridian/organisation", "owner", []),
    ("plan:get", "GET", "/api/veridian/me/workspace-plan", "owner", []),
    ("hub:membres", "GET", "/api/veridian/membres", "hmac", []),
    ("hub:users-sync", "POST", "/api/hub/users/sync", "hmac", []),
    ("hub:users-local-access", "POST", "/api/hub/users/local-access", "hmac", []),
    ("veridian:mode", "GET", "/api/veridian/mode", "none", []),
    ("veridian:hub-discovery-me", "GET", "/api/veridian/hub-discovery/me", "hmac", []),
    ("version", "GET", "/api/version", "none", []),
    ("utils:detect-favicon", "GET", "/api/detect-favicon", "none", []),
    ("workspaces:verify-invitation", "GET", "/api/workspaces.verifyInvitationToken", "none", []),
    ("demo:reset", "POST", "/api/demo.reset", "none", []),
    ("provider-webhooks:register", "POST", "/api/webhooks.register", "owner", []),
    ("provider-webhooks:status", "GET", "/api/webhooks.status", "owner", []),
    ("session:me", "GET", "/api/user.me", "owner", []),
    ("session:logout", "POST", "/api/user.logout", "owner", []),
    ("session:update-language", "POST", "/api/user.updateLanguage", "owner", []),
    ("session:signin", "POST", "/api/user.signin", "none", []),
    ("session:verify", "POST", "/api/user.verify", "none", []),
    ("system:setup-status", "GET", "/api/setup.status", "none", []),
    ("system:setup-initialize", "POST", "/api/setup.initialize", "none", []),
    ("system:setup-test-smtp", "POST", "/api/setup.testSmtp", "none", []),
    # 22/12/2026 (fiche 113 de Mail) : routes du planificateur, scellées par le serveur (X-Veridian-Tache).
    # Seul Notifuse les appelle ; de l'extérieur elles répondent 401. Pour agir sur une tâche : tasks:trigger, tasks:reset.
    ("cron:run", "POST", "/api/cron", "interne", []),
    ("cron:status", "GET", "/api/cron.status", "interne", []),
    ("tasks:execute", "POST", "/api/tasks.execute", "interne", ["id"]),
]


def cmd_raw_generic(a):
    path = a._path
    for ph in a._placeholders:
        val = getattr(a, "placeholder_" + ph, None) or a.id
        path = path.replace("{" + ph + "}", urllib.parse.quote(val, safe=""))
    body = None
    params = None
    if a._method in ("POST", "PUT", "DELETE") and a._method != "GET":
        body = _json_arg(getattr(a, "data", None))
        if body is None and a._method == "POST":
            body = {}
    else:
        params = {}
        for kv in (getattr(a, "param", None) or []):
            k, _, v = kv.partition("=")
            params[k] = v
    if a._auth == "interne":
        die(f"{a._path} est une route interne du planificateur, scellée par le serveur (fiche 113) : "
            f"seul Notifuse l'appelle, de l'extérieur elle répond 401. "
            f"Pour agir sur une tâche : tasks:trigger ou tasks:reset (--workspace).", code=2)
    if a._auth == "hmac":
        # 19/10/2026 : les --param d'une route HMAC en GET étaient lus puis jetés
        # (users:by-email répondait « email is required »). Ils partent en query.
        if a._method == "GET" and params:
            path = path + "?" + urllib.parse.urlencode(params)
        out(*call_hmac(a.env, a._method, path, body))
    elif a._auth == "none":
        out(*call_anon(a.env, a._method, path, body=body, params=params))
    else:  # owner — nécessite un --workspace de référence pour obtenir un JWT
        if not getattr(a, "workspace", None):
            die(f"{a._path} (auth owner) exige --workspace <tenant_id de référence> "
                f"pour obtenir un JWT.")
        jwt = owner_jwt(a.env, a.workspace)
        if a._method == "GET":
            out(*call_jwt(a.env, "GET", path, jwt, params=params))
        else:
            out(*call_jwt(a.env, "POST", path, jwt, body=body or {}))


def cmd_agent_exchange_token(a):
    """agent:exchange-token -- POST /api/agent.exchangeToken, PUBLIC (le
    jeton EST le secret). Reponse reelle text/plain KEY=VALUE (PAS JSON :
    install.sh la parse avec `read`/IFS sans dependance jq, cf
    agent_handler.go handleExchangeToken) -- traitee ici a part de
    cmd_raw_generic qui suppose du JSON partout.
    Mission 2026-10-04 (audit CLI, coverage Go=199 vs CLI=195)."""
    token = _json_arg(a.data).get("token") if a.data else None
    if not token:
        die("--data '{\"token\":\"<jeton>\"}' requis.")
    url = BASES[a.env] + "/api/agent.exchangeToken"
    req = urllib.request.Request(
        url, data=json.dumps({"token": token}).encode(), method="POST",
        headers={"Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(req, timeout=40) as r:
            raw = r.read().decode()
            status = r.status
    except urllib.error.HTTPError as e:
        raw = e.read().decode()
        status = e.code
    except Exception as e:
        die(f"Erreur réseau ({url}) : {e}")
        return
    parsed = {}
    for line in raw.splitlines():
        k, _, v = line.partition("=")
        if k:
            parsed[k] = v
    out(status, parsed or {"raw": raw})


# ================================================================ config
# `notifuse config <ws>` — mission Robert 03/10 : "voir la configuration d'un
# workspace en une commande, ça doit être pixel". Port Python FIDÈLE des
# cascades Go réelles (payload > intégration > workspace), lues directement
# dans les fichiers du fork :
#   - internal/service/queue/veridian_per_sender_cap.go  (per-sender)
#   - internal/service/queue/veridian_daily_cap.go       (per-recipient + classe + warmup)
#   - internal/domain/veridian_warmup.go                 (VeridianWarmupCapForDay)
#   - internal/service/queue/veridian_sending_window_gate.go (fenêtre, jour Go Sunday=0)
PROD_DB_HOST = "prod"
# Mission 2026-10-04 : le nom du conteneur DB prod change a CHAQUE redeploy
# Dokploy (suffixe = hash du projet compose, regenere) -- un nom en dur
# devient faux silencieusement (mesure : "No such container" en prod,
# _queue_staleness jamais mesure sans que personne ne le voie). Resolu
# dynamiquement via `docker ps` plutot que mis a jour a la main.
_PROD_DB_CONTAINER_CACHE = {}


def _prod_db_container():
    if "name" in _PROD_DB_CONTAINER_CACHE:
        return _PROD_DB_CONTAINER_CACHE["name"]
    # 23/12/2026 : la base de Notifuse vit dans pg-saas ; plus de conteneur notifuse-db a retrouver par `docker ps`.
    name = "pg-saas"
    _PROD_DB_CONTAINER_CACHE["name"] = name
    return name


def _mask_secret(v):
    if not v:
        return v
    return "••••••••" if v else v


def _resolve_scalar_cap(provider, ws_settings, key):
    """Cascade PROVIDER > WORKSPACE pour un cap scalaire (int). Miroir de
    veridianResolvePerSenderCap / la branche per-recipient de
    veridianResolveDailyCaps (le payload, 3e niveau, n'existe qu'au message
    enqueued — hors scope d'une vue 'config', cf vérif file plus bas)."""
    pv = (provider or {}).get(key)
    if isinstance(pv, (int, float)) and pv > 0:
        return pv, "intégration"
    wv = (ws_settings or {}).get(key)
    if isinstance(wv, (int, float)) and wv > 0:
        return wv, "workspace (fallback — invisible depuis l'écran intégration)"
    return 0, "aucun (illimité)"


def _resolve_class_caps(provider, ws_settings):
    pv = (provider or {}).get("veridian_provider_class_daily_cap") or {}
    if pv:
        return pv, "intégration"
    wv = (ws_settings or {}).get("veridian_provider_class_daily_cap") or {}
    if wv:
        return wv, "workspace (fallback)"
    return {}, "aucun"


def _warmup_cap_for_day(started_at_iso, schedule, step_days, now):
    """Port fidèle de domain.VeridianWarmupCapForDay (veridian_warmup.go:56)."""
    if not started_at_iso or not schedule:
        return 0
    try:
        start = datetime.fromisoformat(started_at_iso.replace("Z", "+00:00"))
    except Exception:
        return 0
    if start.tzinfo is None:
        start = start.replace(tzinfo=timezone.utc)
    step_days = step_days if (step_days and step_days > 0) else 1
    elapsed_days = int((now - start).total_seconds() // 86400)
    if elapsed_days < 0:
        elapsed_days = 0
    idx = elapsed_days // step_days
    if idx >= len(schedule):
        idx = len(schedule) - 1
    cap = schedule[idx]
    return cap if cap and cap >= 0 else 0


def _sending_window_open(window, now_utc):
    """Port de VeridianSendingWindow.IsWithinWindow. Jour Go: Sunday=0..Saturday=6
    (time.Weekday) -> converti depuis Python isoweekday (Monday=1..Sunday=7) par
    `% 7` (Sunday 7%7=0, Monday 1%7=1, ... Saturday 6%7=6 : alignement exact)."""
    if not window:
        return True, "aucune fenêtre configurée — envoi 24/7 (non-régression upstream)"
    tzname = window.get("timezone") or "UTC"
    try:
        if ZoneInfo is None:
            raise RuntimeError("zoneinfo indisponible")
        tz = ZoneInfo(tzname)
    except Exception:
        tz = timezone.utc
        tzname = "UTC (zoneinfo indisponible)"
    local = now_utc.astimezone(tz)
    go_weekday = local.isoweekday() % 7
    days = window.get("days") or []
    in_day = go_weekday in days
    start_h = window.get("start_hour", 0)
    end_h = window.get("end_hour", 24)
    in_hours = start_h <= local.hour < end_h
    open_now = in_day and in_hours
    note = (f"{local.strftime('%A %d/%m %H:%M')} {tzname} — jour "
            f"{'ouvert' if in_day else 'FERMÉ'}, heure {'ouverte' if in_hours else 'FERMÉE'} "
            f"(fenêtre {start_h}h-{end_h}h, jours Go {days})")
    return open_now, note


def _effective_caps_for_integration(ws_settings, integ, now):
    prov = integ.get("email_provider") or integ.get("provider") or {}
    if (prov.get("kind") or "") != "smtp":
        return None  # seules les infras d'envoi SMTP portent des plafonds cold
    per_recip, per_recip_src = _resolve_scalar_cap(prov, ws_settings, "veridian_per_recipient_daily_cap")
    per_sender, per_sender_src = _resolve_scalar_cap(prov, ws_settings, "veridian_per_sender_daily_cap")
    class_caps, class_src = _resolve_class_caps(prov, ws_settings)
    warm_active = bool(prov.get("veridian_warmup_started_at") and prov.get("veridian_warmup_schedule"))
    warm_cap = _warmup_cap_for_day(prov.get("veridian_warmup_started_at"),
                                    prov.get("veridian_warmup_schedule"),
                                    prov.get("veridian_warmup_step_days"), now) if warm_active else 0
    window = prov.get("veridian_sending_window") or ws_settings.get("veridian_sending_window")
    window_open, window_note = _sending_window_open(window, now)
    if warm_active and warm_cap > 0:
        gate, val = "warmup (PRIME sur le cap-classe statique, le court-circuite)", warm_cap
    elif class_caps:
        min_class = min(class_caps.values())
        gate, val = ("classe la plus basse" if (not per_sender or min_class <= per_sender)
                     else "per-sender"), (min_class if (not per_sender or min_class <= per_sender) else per_sender)
    elif per_sender:
        gate, val = "per-sender", per_sender
    else:
        gate, val = "aucun", 0
    return {
        "integration_id": integ.get("id"), "name": integ.get("name"),
        "per_recipient_daily_cap": {"value": per_recip, "source": per_recip_src},
        "per_sender_daily_cap": {"value": per_sender, "source": per_sender_src},
        "bounce_freeze_threshold": ({"value": prov["veridian_hard_bounce_freeze_threshold"], "source": "intégration"}
                                    if prov.get("veridian_hard_bounce_freeze_threshold") else
                                    {"value": 0.03, "source": "défaut fork"}),
        "provider_class_daily_cap": {"value": class_caps, "source": class_src},
        "warmup": {"active": warm_active, "cap_today": warm_cap,
                   "started_at": prov.get("veridian_warmup_started_at"),
                   "schedule": prov.get("veridian_warmup_schedule"),
                   "step_days": prov.get("veridian_warmup_step_days")},
        "sending_window": {"open_now": window_open, "note": window_note},
        "plafond_limitant_aujourdhui": {"gate": gate, "valeur": val},
    }


def _ssh(host, remote_cmd, timeout=20):
    try:
        r = subprocess.run(["ssh", host, remote_cmd], capture_output=True, text=True, timeout=timeout)
        return r.returncode, r.stdout.strip(), r.stderr.strip()
    except Exception as e:
        return 2, "", str(e)


def _queue_staleness(env, workspace, integrations):
    """Compte, PAR LECTURE SEULE (psql -tAc, pas d'écriture), les messages en
    file dont le payload fige un plafond DIFFÉRENT du plafond résolu live
    aujourd'hui (mission : staleness des caps figés à l'enqueue). PROD only
    (le conteneur DB staging n'est pas le même nom) ; voir --no-queue-check."""
    if env != "prod":
        return {"mesuré": False, "raison": "queue-check implémenté PROD seulement (--no-queue-check pour staging)"}
    # 04/10 (audit) : workspace etait interpole tel quel dans une commande shell
    # distante sur l hote DB prod -> injection. Les ids Notifuse sont alphanumeriques.
    if not re.fullmatch(r"[A-Za-z0-9_]{1,64}", workspace or ""):
        return {"mesuré": False, "raison": "id de workspace invalide (alphanumerique attendu), contrôle de file non lancé"}
    # 23/12/2026 : plus de `docker ps` / `docker exec` sur un conteneur notifuse-db (la base vit dans pg-saas) : la fonction commune pgsaas-sql.sh suit la table
    # base -> grappe (CNPG ou ancienne), vrai login du role notifuse, et refuse une base figee (jamais une file perimee prise pour la verite).
    db = f"notifuse_ws_{workspace}"
    _sql = ("SELECT integration_id, payload->>'veridian_per_sender_daily_cap' AS sc, "
            "payload->>'veridian_per_recipient_daily_cap' AS rc, "
            "payload->>'veridian_provider_class_daily_cap' AS cc, count(*) "
            "FROM email_queue WHERE status='pending' GROUP BY 1,2,3,4;")
    import subprocess as _sp, os as _os
    _p = _sp.run([_os.path.expanduser("~/nomad-veridian/scripts/pgsaas-sql.sh"), "notifuse", "notifuse", db, _sql], capture_output=True, text=True, timeout=60)
    rc, out_, err = _p.returncode, _p.stdout, _p.stderr
    if rc != 0:
        return {"mesuré": False, "raison": f"ssh/psql échoué (rc={rc}): {err[:300]}"}
    by_integration = {}
    total_pending = 0
    total_stale = 0
    live_by_integ = {i["integration_id"]: i for i in integrations if i}
    for line in out_.splitlines():
        if not line.strip():
            continue
        parts = line.split("|")
        if len(parts) < 5:
            continue
        integ_id, sc, rc_, cc, cnt = parts[0], parts[1], parts[2], parts[3], parts[4]
        try:
            cnt = int(cnt)
        except ValueError:
            continue
        total_pending += cnt
        live = live_by_integ.get(integ_id)
        stale = False
        if live:
            if sc and str(live["per_sender_daily_cap"]["value"]) != sc:
                stale = True
            if rc_ and str(live["per_recipient_daily_cap"]["value"]) != rc_:
                stale = True
            if cc and json.loads(cc) != live["provider_class_daily_cap"]["value"]:
                stale = True
        entry = by_integration.setdefault(integ_id, {"pending": 0, "stale": 0})
        entry["pending"] += cnt
        if stale:
            entry["stale"] += cnt
            total_stale += cnt
    return {"mesuré": True, "pending_total": total_pending, "stale_total": total_stale,
            "par_integration": by_integration,
            "note": "'stale' = le payload fige un plafond différent de la valeur résolue live aujourd'hui "
                    "(payload gelé à l'enqueue, cf veridianResolve*Cap)."}


def cmd_config(a):
    ws, jwt = _fetch_workspace(a.env, a.workspace)
    settings = ws.get("settings") or {}
    integrations = ws.get("integrations") or []
    now = datetime.now(timezone.utc)

    # En mode scopé (CLI `notifuse`), pas de secret HMAC : le plan tenant
    # (admin cross-workspace) n'est ni demandé ni affiché. `notifuse-admin
    # config`/`status` le donnent (mode admin, inchangé).
    if _SCOPED_MODE:
        tenant = {"mesuré": False, "raison": "plan tenant = information admin, "
                  "indisponible en mode utilisateur (voir notifuse-admin status/config)"}
    else:
        _, tenant = call_hmac(a.env, "GET", f"/api/tenants/{urllib.parse.quote(a.workspace)}/status", None)
    _, cc = call_jwt(a.env, "GET", "/api/contacts.count", jwt, params={"workspace_id": a.workspace})
    _, lists = call_jwt(a.env, "GET", "/api/lists.list", jwt, params={"workspace_id": a.workspace})
    lists_view = []
    for L in (lists.get("lists") or lists if isinstance(lists, list) else lists.get("lists") or []):
        if not isinstance(L, dict):
            continue
        _, st = call_jwt(a.env, "GET", "/api/lists.stats", jwt, params={"workspace_id": a.workspace, "list_id": L.get("id")})
        lists_view.append({"id": L.get("id"), "name": L.get("name"), "stats": st})
    _, segments = call_jwt(a.env, "GET", "/api/segments.list", jwt, params={"workspace_id": a.workspace})
    _, templates = call_jwt(a.env, "GET", "/api/templates.list", jwt, params={"workspace_id": a.workspace})
    templates_view = [{"id": t.get("id"), "name": t.get("name"), "subject": t.get("subject") or t.get("email", {}).get("subject")}
                       for t in (templates.get("templates") or []) if isinstance(t, dict)]
    _, automations = call_jwt(a.env, "GET", "/api/automations.list", jwt, params={"workspace_id": a.workspace})
    automations_view = []
    for auto in (automations.get("automations") or []):
        if not isinstance(auto, dict):
            continue
        automations_view.append({"id": auto.get("id"), "name": auto.get("name"), "status": auto.get("status"),
                                 "nodes": len((auto.get("tree") or {}).get("children", []) or []) or None})
    _, webhooks = call_jwt(a.env, "GET", "/api/webhookSubscriptions.list", jwt, params={"workspace_id": a.workspace})
    _, members = call_jwt(a.env, "GET", "/api/workspaces.members", jwt, params={"id": a.workspace})
    _, breakdown = call_jwt(a.env, "GET", "/api/veridian/contacts.providerBreakdown", jwt, params={"workspace_id": a.workspace})

    caps = [c for c in (_effective_caps_for_integration(settings, i, now) for i in integrations) if c]
    if _SCOPED_MODE:
        # SSH vers le prod DB = capacité OPÉRATEUR (bastion), pas une route API
        # du workspace : jamais en mode scopé, même avec --no-queue-check absent.
        queue = {"mesuré": False, "raison": "contrôle opérateur (SSH prod DB), réservé à notifuse-admin"}
    elif a.no_queue_check:
        queue = {"mesuré": False, "raison": "sauté (--no-queue-check)"}
    else:
        queue = _queue_staleness(a.env, a.workspace, caps)

    # Etat LIVE du fusible de reputation par couple (domaine emetteur, classe
    # destinataire) : meme calcul que le gate d'envoi (route reputationStatus).
    rep_code, reputation = call_jwt(a.env, "GET", "/api/veridian/messages.reputationStatus", jwt, params={"workspace_id": a.workspace})
    if rep_code != 200 or not isinstance(reputation, dict):
        reputation = {"mesuré": False, "raison": f"reputationStatus HTTP {rep_code}"}

    # Lot 2 (08/10) : la VÉRITÉ des plafonds est celle du serveur (même fonction que
    # le worker). `plafonds_effectifs` ci-dessous est l'ancien port Python, gardé pour
    # `_queue_staleness` seulement : en cas d'écart, le serveur a raison.
    ov_code, ov = call_jwt(a.env, "GET", "/api/veridian/emailProfiles.overview", jwt, params={"workspace_id": a.workspace})
    if ov_code != 200 or not isinstance(ov, dict):
        ov = {"mesuré": False, "raison": f"emailProfiles.overview HTTP {ov_code}"}

    veridian_keys = {k: v for k, v in settings.items() if k.startswith("veridian_")}
    safe_integrations = []
    for i in integrations:
        prov = dict(i.get("email_provider") or i.get("provider") or {})
        smtp = dict(prov.get("smtp") or {})
        if smtp.get("has_password") or "password" in smtp:
            smtp["password"] = _mask_secret("x")
        imap = dict(i.get("imap_settings") or {})
        if imap.get("has_password") or "password" in imap:
            imap["password"] = _mask_secret("x")
        safe_integrations.append({
            "id": i.get("id"), "name": i.get("name"), "type": i.get("type"),
            "kind": prov.get("kind"), "host": (smtp or imap).get("host"),
            "senders": [s.get("email") for s in (prov.get("senders") or [])],
            "smtp": smtp or None, "imap": imap or None,
            "veridian_cold_settings": {k: v for k, v in prov.items() if k.startswith("veridian_")},
        })

    result = {
        "workspace": a.workspace, "env": a.env, "mesuré_le": now.isoformat(),
        "plan_tenant": tenant,
        "workspace_settings": {"name": ws.get("name"), "timezone": settings.get("timezone"),
                               "default_language": settings.get("default_language"),
                               "languages": settings.get("languages"), "veridian": veridian_keys},
        "integrations": safe_integrations,
        "profils_verite_serveur": ov,
        "plafonds_effectifs": caps,
        "file_attente": queue,
        "reputation_par_couple": reputation,
        "listes": lists_view,
        "segments": segments.get("segments") if isinstance(segments, dict) else segments,
        "templates": templates_view,
        "automations": automations_view,
        "webhooks": webhooks.get("webhooks") if isinstance(webhooks, dict) else webhooks,
        "membres": members.get("members") if isinstance(members, dict) else members,
        "contacts_total": cc.get("total_contacts") if isinstance(cc, dict) else cc,
        "contacts_par_classe": breakdown,
    }

    if a.json:
        print(json.dumps(result, indent=2, ensure_ascii=False))
        return

    print(f"=== notifuse config {a.workspace} ({a.env}) — mesuré {now.strftime('%Y-%m-%d %H:%M')}Z ===\n")
    print(f"PLAN/TENANT : {json.dumps(tenant, ensure_ascii=False)}")
    print(f"Contacts : {result['contacts_total']}  |  par classe : {breakdown.get('breakdown') if isinstance(breakdown, dict) else breakdown}\n")
    print(f"Workspace : {ws.get('name')}  tz={settings.get('timezone')}  langue={settings.get('default_language')}")
    for k, v in veridian_keys.items():
        print(f"  {k} = {json.dumps(v, ensure_ascii=False)}")
    print(f"\nIntégrations ({len(safe_integrations)}) :")
    for i in safe_integrations:
        print(f"  [{i['id'][:8]}] {i['name']}  type={i['type']} kind={i['kind']} host={i.get('host')}")
        if i["veridian_cold_settings"]:
            print(f"      cold: {json.dumps(i['veridian_cold_settings'], ensure_ascii=False)}")
    print("\n### PLAFONDS EFFECTIFS (résolution live, cascade intégration > workspace) ###")
    if not caps:
        print("  aucune infra SMTP cold configurée.")
    for c in caps:
        print(f"\n  Intégration {c['name']} [{c['integration_id'][:8]}]")
        print(f"    per_recipient_daily_cap = {c['per_recipient_daily_cap']['value']}  (source: {c['per_recipient_daily_cap']['source']})")
        print(f"    per_sender_daily_cap    = {c['per_sender_daily_cap']['value']}  (source: {c['per_sender_daily_cap']['source']})")
        print(f"    fusible réputation (ralentissement ÷2 dès ce taux, ÷4 dès 2x, par couple domaine x classe, sur rejets durs OU refus politique 7j) = {c['bounce_freeze_threshold']['value']}  (source: {c['bounce_freeze_threshold']['source']}) ; plainte = domaine ralenti ÷4, jamais gelé")
        print(f"    provider_class_daily_cap (source: {c['provider_class_daily_cap']['source']}) = "
              f"{json.dumps(c['provider_class_daily_cap']['value'], ensure_ascii=False)}")
        print(f"    warmup actif={c['warmup']['active']}  cap_du_jour={c['warmup']['cap_today']} "
              f"(démarré {c['warmup']['started_at']}, palier {c['warmup']['schedule']}, step={c['warmup']['step_days']}j)")
        print(f"    fenêtre d'envoi : {c['sending_window']['note']}")
        print(f"    >>> PLAFOND LIMITANT AUJOURD'HUI : {c['plafond_limitant_aujourdhui']['gate']} "
              f"= {c['plafond_limitant_aujourdhui']['valeur']}")
        if c['per_sender_daily_cap']['source'].startswith("workspace"):
            print("    ⚠️  le per-sender vient du WORKSPACE (invisible sur l'écran intégration) : "
                  "un changement ici impacte TOUTES les infras qui n'ont pas leur propre override.")
    print("\n### FUSIBLE RÉPUTATION PAR COUPLE (domaine émetteur x classe destinataire, 7 j glissants) ###")
    print("  Ralentissement progressif (débit de la classe ÷2 puis ÷4), jamais d'arrêt du domaine ; arrêt d'un couple seulement si le fournisseur refuse en bloc (>50 % de 5.7.x sur les 20 derniers envois).")
    if reputation.get("mesuré") is False:
        print(f"  non mesuré : {reputation.get('raison')}")
    for r in (reputation.get("integrations") or []):
        alerte = f" ; ALERTE plainte ({r.get('complaints_7d')}) : domaine ralenti ÷{r.get('domain_slowdown_factor')}" if r.get("alert") else ""
        print(f"\n  {r.get('integration_name')} [{str(r.get('integration_id'))[:8]}] {r.get('sender_domain')} : "
              f"envoyés 7j={r.get('sent_7d')} ; seuil={r.get('hard_bounce_rate_threshold')} "
              f"(réaction dès {r.get('min_sent_for_reaction')} envois par couple){alerte}")
        for c in (r.get("classes") or []):
            if c.get("stopped"):
                etat = f"ARRÊTÉ ({c.get('reason')}, {c.get('recent_policy_refusals')}/{c.get('recent_sent')} derniers en 5.7.x)"
            elif (c.get("slowdown_factor") or 1) > 1:
                etat = f"débit ÷{c.get('slowdown_factor')} ({c.get('reason')})"
            else:
                etat = "normal"
            print(f"      {str(c.get('class')):<20} envoyés={c.get('sent_7d'):<5} "
                  f"durs={c.get('hard_bounce_rate', 0) * 100:5.1f}% politique={c.get('policy_refusal_rate', 0) * 100:5.1f}% -> {etat}")
    print(f"\n### FILE D'ATTENTE (plafonds figés au moment de l'enqueue) ###")
    if queue.get("mesuré"):
        print(f"  {queue['pending_total']} messages en attente, {queue['stale_total']} avec un plafond figé "
              f"DIFFÉRENT du plafond résolu live aujourd'hui.")
        for iid, st in queue.get("par_integration", {}).items():
            print(f"    [{iid[:8]}] pending={st['pending']} stale={st['stale']}")
    else:
        print(f"  non mesuré : {queue.get('raison')}")
    print(f"\nListes ({len(lists_view)}) :")
    for L in lists_view:
        print(f"  {L['name']} [{L['id']}] : {json.dumps(L['stats'], ensure_ascii=False)}")
    print(f"\nSegments : {len(result['segments'] or [])}  |  Templates : {len(templates_view)}  |  "
          f"Automations : {len(automations_view)}  |  Webhooks : {len(result['webhooks'] or [])}  |  "
          f"Membres : {len(result['membres'] or [])}")
    for auto in automations_view:
        print(f"    automation {auto['name']} [{auto['id'][:8]}] status={auto['status']}")


def cmd_env(a):
    """`notifuse env <ws>` : exports shell pour scripts bulk. LECTURE SEULE par
    défaut — utilise exactement le mécanisme existant du CLI (apikey_for) :
    NOTIFUSE_API_KEY de ~/credentials/.all-creds.env si présente, SINON le JWT
    owner (idempotent, zéro mutation, dérivé via provision/auto-login — le
    même chemin que `status`/`settings:get`/`integrations:list`). Mint une
    VRAIE nouvelle clé (workspaces.createAPIKey, mutation réelle : +1 membre
    api_key sur le workspace) UNIQUEMENT avec --mint-new-key explicite."""
    if a.mint_new_key:
        jwt = owner_jwt(a.env, a.workspace)
        body = {"workspace_id": a.workspace, "email_prefix": a.api_key_prefix}
        st, p = call_jwt(a.env, "POST", "/api/workspaces.createAPIKey", jwt, body=body)
        if st not in (200, 201) or not p.get("token"):
            die(f"émission api_key échouée (HTTP {st}) : {p}")
        k = p["token"]
        print(f"# ⚠ api_key FRAÎCHEMENT ÉMISE ({p.get('email')}) — mutation réelle du "
              f"workspace (+1 membre api_key). PAS persistée ici : ajoute-la à "
              f"~/credentials/.all-creds.env si tu veux la réutiliser, sinon "
              f"`notifuse members:remove {a.workspace} --user-id <id>` pour la retirer.",
              file=sys.stderr)
    else:
        k = apikey_for(a.env, a.workspace)  # NOTIFUSE_API_KEY, sinon JWT owner — ZÉRO mutation
    print(f"export NOTIFUSE_API_URL={BASES[a.env]}")
    print(f"export NOTIFUSE_API_KEY={k}")
    print(f"export NOTIFUSE_WORKSPACE={a.workspace}")


# ================================================================ argparse
def _registre(sub):
    """Registre des commandes pour la doc générée (docs/API.md du dépôt) : nom, aide, mode, routes.
    mode = client si la commande est ouverte par `notifuse` (WORKSPACE_COMMANDS), sinon admin (`notifuse-admin` seul)."""
    aides = {a.dest: (a.help or "") for a in sub._choices_actions}
    out = []
    for nom in sorted(sub.choices):
        if nom.startswith("__"):
            continue
        out.append({"nom": nom, "aide": aides.get(nom, "").strip(),
                    "mode": "client" if nom in WORKSPACE_COMMANDS else "admin",
                    "routes": sorted(set(COMMAND_ROUTES.get(nom, [])))})
    return out


def build_parser(extra=None):
    p = argparse.ArgumentParser(
        prog=os.path.basename(sys.argv[0]),
        description="CLI unifié Notifuse Veridian (provision + cold + tout par API).",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog="Détail : ~/.claude/skills/notifuse-cli/SKILL.md",
    )
    p.add_argument("--env", choices=["prod", "staging"], default="prod",
                   help="cible (défaut: prod)")
    p.add_argument("--key", help="(CLI `notifuse` scopé) clé API à utiliser à la place de "
                   "NOTIFUSE_API_KEY — jamais lue depuis ~/credentials/.all-creds.env")
    sub = p.add_subparsers(dest="cmd", required=True)
    # Shim transparent : enregistre chaque nom de commande au moment de sa
    # création, SANS toucher aux ~90 appels existants. C'est ce qui rend le
    # check de couverture auto-cohérent (voir fin de build_parser).
    _orig_add_parser = sub.add_parser
    def _tracking_add_parser(name, *a, **kw):
        _REGISTERED_COMMANDS.add(name)
        return _orig_add_parser(name, *a, **kw)
    sub.add_parser = _tracking_add_parser

    sp = sub.add_parser("campaign:audit",
        help="VERDICT AVANT ENVOI : authentification des domaines, reverse DNS,\n"
             "plafonds, recouvrement de contenu, vivier. Sort en 2 si BLOQUANT.")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_campaign_audit)

    # ---- rôle d'espace « admin » (HMAC Hub, notifuse-admin seul) ----
    for _n, _f, _h in (("grant", cmd_workspace_admins_grant, "donne le rôle admin d'un espace à une personne du Hub"),
                       ("revoke", cmd_workspace_admins_revoke, "retire le rôle admin d'un espace à une personne du Hub")):
        sp = sub.add_parser(f"workspace-admins:{_n}", help=_h + " (HMAC Hub ; sans --yes : simulation)")
        sp.add_argument("workspace", nargs="?", default=None)
        sp.add_argument("--hub-user-id", dest="hub_user_id", required=True, help="UUID de la personne du Hub (jamais une adresse)")
        sp.add_argument("--reason", required=True)
        sp.add_argument("--actor-hub-user-id", dest="actor_hub_user_id", required=True, help="UUID de la personne du Hub qui agit")
        if _n == "grant":
            sp.add_argument("--reinstate", action="store_true", help="rétablit un admin dont le rôle avait été retiré")
        sp.add_argument("--yes", action="store_true", help="exécute (sinon : affiche le corps et ne fait rien)")
        sp.set_defaults(func=_f, _routes=[WORKSPACE_ADMINS_ROUTE])
    sp = sub.add_parser("workspace-admins:list", help="rôles des membres d'un espace : owner|admin|member, admin_granted, admin_withdrawn (HMAC Hub)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_workspace_admins_list, _routes=[WORKSPACE_ADMINS_ROUTE])

    sp = sub.add_parser("admin:attach-owner",
        help="/api/veridian/admin/attach-owner (POST, HMAC) ; sans --transfer, refus si un autre propriétaire humain existe ; "
             "⚠ --transfer rétrograde l'ancien propriétaire")
    sp.add_argument("--data", help="body JSON (ou @file) : tenant_id, owner_email, hub_user_id")
    sp.add_argument("--transfer", action="store_true", help="⚠ retire la propriété à l'autre propriétaire humain (envoie transfer:true)")
    sp.add_argument("--yes", action="store_true", help="avec --transfer : exécute (sinon simulation)")
    sp.set_defaults(func=cmd_admin_attach_owner, _routes=["/api/veridian/admin/attach-owner"])

    sp = sub.add_parser("doctor", help="self-test health + HMAC + cold-simulate")
    sp.set_defaults(func=cmd_doctor)

    sp = sub.add_parser("provision", help="provisionne un tenant (HMAC)")
    sp.add_argument("tenant_id")
    sp.add_argument("--email", required=True, help="owner email")
    sp.add_argument("--owner-hub-user-id", dest="owner_hub_user_id",
                    help="UUID de la personne du Hub (obligatoire en prod ; staging : uuid5 de l'adresse à défaut)")
    sp.add_argument("--name", help="workspace name (défaut = tenant_id)")
    sp.add_argument("--plan", help="plan initial (défaut free)")
    sp.set_defaults(func=cmd_provision)

    sp = sub.add_parser("wipe", help="wipe tenant(s) de test (HMAC)")
    sp.add_argument("--prefix")
    sp.add_argument("--ids", help="tenant_ids séparés par virgule")
    sp.set_defaults(func=cmd_wipe)

    for name in ("verify", "dry-run"):
        sp = sub.add_parser(name, help="DRY-RUN cold : gates bloqueraient-ils ? ZÉRO mail (staging)")
        sp.add_argument("workspace", nargs="?", default=None)
        sp.add_argument("--cap", type=int, help="cap testé (défaut 1)")
        sp.add_argument("--contact", help="adresse destinataire testée (daily_cap)")
        sp.add_argument("--cls", help="classe testée (class_cap, défaut google)")
        sp.add_argument("--sender", help="sender testé (per_sender_cap)")
        sp.add_argument("--sender-domain", dest="sender_domain", help="domaine émetteur (warmup)")
        sp.add_argument("--tz", help="fallback timezone (sending_window)")
        sp.set_defaults(func=cmd_verify)

    sp = sub.add_parser("status", help="état consolidé d'un workspace")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_status)

    sp = sub.add_parser("breakdown", help="contacts par classe de provider")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--list", help="filtre liste")
    sp.set_defaults(func=cmd_breakdown)

    sp = sub.add_parser("keys:list", help="membres/api_keys du workspace (owner)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_keys_list)

    sp = sub.add_parser("relay:info", help="paramètres SMTP du relais de soumission d'un workspace (hôte, port, TLS, utilisateur ; jamais la clé)")
    sp.add_argument("workspace")
    sp.set_defaults(func=cmd_relay_info)

    sp = sub.add_parser("keys:provision", help="émet une api_key (owner)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--prefix", help="email_prefix de l'api_key (défaut cli) → <prefix>@api.<ws>")
    sp.set_defaults(func=cmd_keys_provision)

    sp = sub.add_parser("keys:mint", help="(ADMIN) mint une clé SCOPÉE à un workspace, pour un client")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--role", default="member", choices=["member", "readonly"],
                     help="member (défaut, complet sur ce workspace) | readonly")
    sp.add_argument("--name", help="base de l'email_prefix (slug auto)")
    sp.add_argument("--store", action="store_true",
                     help="range la clé dans ~/credentials/.all-creds.env (NOTIFUSE_API_KEY_<WS>)")
    sp.add_argument("--print-secret", dest="print_secret", action="store_true",
                     help="imprime la clé en clair, SEULEMENT si la sortie est un terminal (sinon : fichier 0600)")
    sp.set_defaults(func=cmd_keys_mint)

    sp = sub.add_parser("keys:revoke", help="(ADMIN) révoque une clé API (removeMember, supprime le user api_key)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--user-id", dest="user_id")
    sp.add_argument("--email", help="alternative à --user-id : résolu via workspaces.members")
    sp.set_defaults(func=cmd_keys_revoke)

    # integrations
    sp = sub.add_parser("integrations:list", help="intégrations + config cold par infra")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_integrations_list)

    sp = sub.add_parser("integrations:plan", help="IAC cold : diff déclaré↔réel")
    sp.add_argument("--manifest")
    sp.set_defaults(func=cmd_integrations_plan)

    sp = sub.add_parser("integrations:apply", help="IAC cold : converge")
    sp.add_argument("--manifest")
    sp.add_argument("--yes", action="store_true")
    sp.set_defaults(func=cmd_integrations_apply)

    sp = sub.add_parser("integrations:cold", help="pose rates/caps/exclusion/tracking/pixel/redirection des réponses sur une infra (clé en écriture sur le workspace)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--id", required=True, help="integration id")
    sp.add_argument("--rates", help='JSON map classe→emails/min, ex \'{"google":0.5}\'')
    sp.add_argument("--daily-cap", dest="daily_cap", help='JSON map classe→envois/jour')
    sp.add_argument("--per-recipient-cap", dest="per_recipient_cap", type=int)
    sp.add_argument("--exclude", help="classes exclues séparées par virgule")
    sp.add_argument("--tracking-domain", dest="tracking_domain")
    sp.add_argument("--pixel", help='JSON map classe→bool')
    sp.add_argument("--bounce-freeze-threshold", dest="bounce_freeze_threshold", type=float,
                    help="seuil du fusible de réputation (proportion de bounces durs sur 7 j, 0.01-0.15, ex 0.08). 0 = défaut 0.03. Une plainte ne gèle pas : elle ralentit le domaine ÷4 pendant 7 jours, sans arrêt.")
    sp.add_argument("--warmup-schedule", dest="warmup_schedule", help="chauffe : liste JSON des plafonds TOTAUX par jour, ex '[20,35,50,100]' (le dernier tient ensuite)")
    sp.add_argument("--warmup-step-days", dest="warmup_step_days", type=int, help="jours par palier (defaut 1, jours CIVILS : le week-end avance l'index)")
    sp.add_argument("--warmup-start", dest="warmup_start", help="debut de la chauffe, ISO UTC (defaut : maintenant)")
    sp.add_argument("--warmup-off", dest="warmup_off", action="store_true", help="retire la chauffe de l'infra")
    sp.add_argument("--reply-forward-to", dest="reply_forward_to",
                    help="redirige une COPIE des réponses humaines des prospects vers ces adresses (virgules, 5 max), par le SMTP du profil, Reply-To = le prospect. Ex a@b.fr,c@d.fr")
    sp.add_argument("--reply-forward-off", dest="reply_forward_off", action="store_true",
                    help="retire la redirection des réponses (retour au comportement par défaut : rien n'est transféré)")
    sp.add_argument("--reply-forward-daily-cap", dest="reply_forward_daily_cap", type=int,
                    help="plafond de copies de réponses par 24 h glissantes et par profil (1 à 5000, défaut 500, 0 = défaut). Fusible anti-boucle : au-delà, les copies sont GARDÉES (reportées) et partent dès qu'une place se libère, jamais perdues")
    sp.add_argument("--reply-forward-transport", dest="reply_forward_transport", choices=["profile", "system"],
                    help="par quoi partent les copies de réponses : system = l'adresse de service de Notifuse (hors spam, 60 copies/24 h au plus), profile = le SMTP du profil (défaut)")
    sp.set_defaults(func=cmd_integrations_cold)

    # profils d'envoi : vérité, lien IMAP, pause (lot 2, 08/10/2026)
    sp = sub.add_parser("profiles:overview",
                        help="vérité des profils d'envoi : plafond du jour et porte limitante, reste, fusible, fenêtre, pause, IMAP lié")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--json", action="store_true", help="sortie JSON brute (contrat de l'API)")
    sp.set_defaults(func=cmd_profiles_overview, _routes=["/api/veridian/emailProfiles.overview"])

    sp = sub.add_parser("profiles:gaps",
                        help="effectif vs théorique par profil et par classe de messagerie : capacité utile, classes qui manquent, contacts à inscrire")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--json", action="store_true", help="sortie JSON")
    sp.set_defaults(func=cmd_profiles_gaps, _routes=["/api/veridian/emailProfiles.overview"])

    sp = sub.add_parser("profiles:link-imap", help="lie un profil d'envoi à sa boîte IMAP de retour (owner)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--id", required=True, help="id du profil d'envoi")
    sp.add_argument("--imap", help="id de l'intégration IMAP à lier")
    sp.add_argument("--none", action="store_true", help="retire le lien")
    sp.add_argument("--scope", choices=["all", "replies"],
                    help="portée de la boîte : all (tout le courrier, défaut) | replies (seulement les réponses et rejets de NOS envois, reliés par Message-ID ; "
                         "pour une boîte humaine qui reçoit aussi le courrier courant : celui-ci n'est ni stocké ni affiché)")
    sp.set_defaults(func=cmd_profiles_link_imap, _routes=["/api/workspaces.updateIntegration"])

    sp = sub.add_parser("profiles:set-usage",
                        help="usage exclusif d'un profil : commercial (rotation) | transactional (profil réservé) | unassigned (hors service)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--id", required=True, help="id du profil d'envoi")
    sp.add_argument("--usage", required=True, choices=["commercial", "transactional", "unassigned"])
    sp.add_argument("--remplacer-transactionnel", dest="remplacer_transactionnel", action="store_true",
                    help="confirme le déplacement du rôle transactionnel tenu par un autre profil (qui passe hors service)")
    sp.add_argument("--remplacer-defaut", dest="remplacer_defaut", action="store_true",
                    help="confirme le passage du profil marketing par défaut à un autre membre de la rotation")
    sp.add_argument("--jour-et-nuit", dest="jour_et_nuit", action="store_true",
                    help="commercial sans heures d'envoi, voulu. Sinon une boîte qui n'en a aucune reçoit : lundi à vendredi, 9 h à 18 h")
    sp.add_argument("--reprendre", action="store_true",
                    help="confirme la levée de la pause d'un profil qui devient transactionnel (sinon refusé)")
    sp.set_defaults(func=cmd_profiles_set_usage, _routes=["/api/veridian/emailProfiles.setUsage"])

    sp = sub.add_parser(
        "profiles:create",
        help="crée un profil d'envoi (SMTP + IMAP de retour, ou Gmail avec mot de passe d'application), atomique (owner)",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        description=(
            "Crée un profil d'envoi. Il naît HORS rotation et non vérifié : "
            "profiles:set-usage l'y fait entrer après vérification.\n"
            "Le secret (mot de passe SMTP, ou mot de passe d'application Gmail) se lit sur stdin ou dans un "
            "fichier, jamais en argument, et n'est ni affiché ni loggé."),
        epilog=(
            "Gmail : générez le mot de passe d'application (16 caractères) sur " + GMAIL_APP_PASSWORD_URL + "\n"
            "  (validation en deux étapes requise sur le compte ; Gmail impose smtp.gmail.com:587 et imap.gmail.com:993).\n\n"
            "Exemples :\n"
            "  printf '%s' \"$MOT_DE_PASSE\" | notifuse profiles:create ws --type smtp --name relais-1 --from-email hello@x.fr "
            "--host smtp.x.fr --port 587 --user hello@x.fr --secret-stdin --imap-host imap.x.fr\n"
            "  notifuse profiles:create ws --type gmail-app-password --name gmail-1 --from-email moi@gmail.com "
            "--secret-file ~/.secrets/gmail-1 --daily-cap 30"))
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--type", required=True, choices=["smtp", "gmail-app-password"])
    sp.add_argument("--name", required=True, help="nom du profil")
    sp.add_argument("--from-email", required=True, help="adresse d'expédition")
    sp.add_argument("--from-name", help="nom d'expéditeur (défaut : l'adresse)")
    sp.add_argument("--secret-stdin", action="store_true", help="lit le secret sur stdin (masqué sur un terminal)")
    sp.add_argument("--secret-file", help="lit le secret dans ce fichier (chmod 600)")
    sp.add_argument("--host", help="smtp : hôte SMTP")
    sp.add_argument("--port", type=int, help="smtp : port SMTP (défaut 587)")
    sp.add_argument("--user", help="smtp : identifiant SMTP")
    sp.add_argument("--no-tls", action="store_true", help="smtp : sans TLS")
    sp.add_argument("--imap-host", help="smtp : crée aussi la boîte IMAP de retour liée (même identifiant et même secret par défaut)")
    sp.add_argument("--imap-port", type=int, help="imap : port (défaut 993)")
    sp.add_argument("--imap-user", help="imap : identifiant si différent du SMTP")
    sp.add_argument("--imap-folder", help="imap : dossier (défaut INBOX)")
    sp.add_argument("--imap-secret-file", help="imap : secret différent de celui du SMTP, dans ce fichier")
    sp.add_argument("--account-type", choices=["personal", "workspace"], help="gmail : compte personnel (défaut) ou Workspace")
    sp.add_argument("--daily-cap", type=int, help="gmail : plafond journalier du profil (défaut serveur 30)")
    sp.add_argument("--dry-run", action="store_true", help="affiche le corps de la requête, secrets masqués, sans rien envoyer")
    sp.set_defaults(func=cmd_profiles_create, _routes=["/api/veridian/emailProfiles.create"])

    sp = sub.add_parser("profiles:gmail-accounts",
                        help="Gmail reliés au Hub par « Connecter Gmail » : adresse, type, à reconnecter, plafond, limite du plan, profil lié (fiche 112)")
    sp.add_argument("workspace")
    sp.set_defaults(func=cmd_profiles_gmail_accounts, _routes=["/api/veridian/emailProfiles.gmailAccounts"])

    sp = sub.add_parser("profiles:use-sending-password",
                        help="lit une boîte de retour refusée avec le mot de passe d'envoi du même compte (essayé une fois, owner)")
    sp.add_argument("workspace")
    sp.add_argument("--imap", required=True, help="id de l'intégration IMAP (la boîte)")
    sp.set_defaults(func=cmd_profiles_use_sending_password, _routes=["/api/veridian/emailProfiles.useSendingPassword"])

    sp = sub.add_parser("profiles:read-gmail",
                        help="lit aussi les réponses dans un Gmail relié au Hub, sur le même profil : mot de passe d'application essayé une fois ; sans secret, rattache la boîte déjà lue (owner, fiche 112)")
    sp.add_argument("workspace")
    sp.add_argument("--id", required=True, help="id du profil Gmail (integration_id)")
    sp.add_argument("--secret-stdin", action="store_true", help="lit le mot de passe d'application sur stdin (masqué sur un terminal)")
    sp.add_argument("--secret-file", help="lit le mot de passe d'application dans ce fichier (chmod 600)")
    sp.set_defaults(func=cmd_profiles_read_gmail, _routes=["/api/veridian/emailProfiles.readGmail"])

    sp = sub.add_parser("profiles:disconnect-gmail",
                        help="révoque au Hub le jeton Google d'un profil Gmail (Hub), seule la personne qui l'a relié ; le profil se supprime ensuite")
    sp.add_argument("workspace")
    sp.add_argument("--id", required=True, help="id du profil (integration_id)")
    sp.set_defaults(func=cmd_profiles_disconnect_gmail, _routes=["/api/veridian/emailProfiles.disconnectGmail"])

    sp = sub.add_parser("appliquer",
        help="espace as code : applique un fichier YAML ou JSON (listes, modèles, profils d'envoi), rejouable, "
             "ne crée que ce qui manque ; --a-blanc : le plan seul (fiche 111)")
    sp.add_argument("fichier", help="fichier .yaml/.yml ou .json (espace, listes, modeles, profils)")
    sp.add_argument("--a-blanc", dest="a_blanc", action="store_true", help="n'écrit rien : dit ce qui est fait, déjà là ou à faire")
    sp.set_defaults(func=cmd_appliquer, valider=_appliquer_valider, _routes=["/api/workspaces.get", "/api/lists.get", "/api/lists.create",
                                                 "/api/templates.list", "/api/templates.create",
                                                 "/api/veridian/emailProfiles.create"])

    sp = sub.add_parser("prospection:stats",
                        help="agrégats du tableau de bord de prospection : réponses par séquence et par liste, avancement des séquences, stock")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--start", help="début de fenêtre AAAA-MM-JJ (défaut : tout l'historique)")
    sp.add_argument("--end", help="fin de fenêtre AAAA-MM-JJ, jour inclus")
    sp.set_defaults(func=cmd_prospection_stats, _routes=["/api/veridian/prospection.stats"])

    # ---- L3 (29/10/2026) : politique d'envoi et stock ----
    sp = sub.add_parser("policy:show",
                        help="règles d'envoi par classe de fournisseur destinataire (plafond, cadence, chauffe, seuil de ralentissement, réponses observées), avec leur origine ; --explain pour les phrases")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--class", dest="klass", help="une seule classe (ovh, google...) : explication complète")
    sp.add_argument("--explain", action="store_true", help="une explication en français sous chaque classe")
    sp.add_argument("--json", action="store_true", help="sortie JSON brute (contrat de l'API)")
    sp.set_defaults(func=cmd_policy_show, _routes=["/api/veridian/policy.get"])

    sp = sub.add_parser("policy:set",
                        help="surcharge une règle d'une classe pour ce workspace (les règles par défaut restent pour les autres)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--class", dest="klass", required=True, help="classe du fournisseur destinataire")
    sp.add_argument("--cap", type=int, help="plafond : mails par jour et par domaine d'envoi")
    sp.add_argument("--rate", type=float, help="cadence : mails par minute (0.1 = 1 mail toutes les 10 min)")
    sp.add_argument("--warmup-share", dest="warmup_share", type=float, help="part (0 à 1) du plafond de chauffe du domaine que la classe peut absorber")
    sp.add_argument("--threshold", type=float, help="taux de rebonds (0.01 à 0.15) qui divise le débit par 2 (par 4 au double)")
    sp.add_argument("--reason", help="pourquoi (300 caractères max), conservé avec la surcharge")
    sp.set_defaults(func=cmd_policy_set, _routes=["/api/veridian/policy.set"])

    sp = sub.add_parser("policy:reset",
                        help="retire les surcharges d'une classe : elle retrouve les règles par défaut")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--class", dest="klass", required=True)
    sp.add_argument("--rule", action="append", help="une règle seulement (daily_cap, rate_per_min, warmup_share, slowdown_threshold) ; répétable. Sans : toutes")
    sp.set_defaults(func=cmd_policy_reset, _routes=["/api/veridian/policy.reset"])

    sp = sub.add_parser("mx:pause-list",
                        help="hébergeurs destinataires en pause dans ce workspace (suffixes de MX), avec la raison")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_mx_pause_list, _routes=["/api/veridian/mxPause.list"])

    sp = sub.add_parser("mx:pause-set",
                        help="met en pause les envois commerciaux (séquences, campagnes) vers un hébergeur, par le suffixe de ses MX : les mails attendent, rien n'est supprimé")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--suffix", required=True, help="suffixe des MX de l'hébergeur (ex. serviciodecorreo.es)")
    sp.add_argument("--reason", help="pourquoi (300 caractères max)")
    sp.set_defaults(func=cmd_mx_pause_set, _routes=["/api/veridian/mxPause.set"])

    sp = sub.add_parser("mx:pause-delete",
                        help="lève la pause d'un hébergeur : les mails en attente repartent seuls")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--suffix", required=True)
    sp.set_defaults(func=cmd_mx_pause_delete, _routes=["/api/veridian/mxPause.delete"])

    sp = sub.add_parser("automation:daily-cap", help="plafond d'envois par jour d'une séquence, et s'il s'applique (plan gratuit seulement)")
    sp.add_argument("workspace")
    sp.add_argument("id", help="id de la séquence")
    sp.set_defaults(func=cmd_automation_daily_cap, _routes=["/api/veridian/automations.dailyCap"])

    sp = sub.add_parser("automation:set-daily-cap", help="pose le plafond d'envois par jour d'une séquence (1 à 200, 0 le retire) ; sans effet hors du plan gratuit")
    sp.add_argument("workspace")
    sp.add_argument("id", help="id de la séquence")
    sp.add_argument("--cap", type=int, required=True)
    sp.set_defaults(func=cmd_automation_set_daily_cap, _routes=["/api/veridian/automations.setDailyCap"])

    sp = sub.add_parser("policy:priority",
                        help="priorité d'envoi d'une campagne ou automation (2 à 9, défaut 5, 1 réservé au transactionnel). Sans option : liste. --set N / --clear sur --broadcast ID ou --automation ID")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--broadcast", help="id de la campagne")
    sp.add_argument("--automation", help="id de l'automation")
    sp.add_argument("--set", type=int, help="pose la priorité (2 = passe avant 5) ; réécrit celle des mails déjà en file")
    sp.add_argument("--clear", action="store_true", help="retire la priorité posée (retour à 5)")
    sp.add_argument("--json", action="store_true", help="sortie JSON brute")
    sp.set_defaults(func=cmd_policy_priority, _routes=["/api/veridian/policy.priority.list", "/api/veridian/policy.priority.set", "/api/veridian/policy.priority.clear"])

    sp = sub.add_parser("stock:overview",
                        help="stock par classe de fournisseur destinataire : inscrits, réserve, plafond du jour, jours de couverture (le tableau de stock-par-classe.py), jamais contactés, besoin de réapprovisionnement")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--days", type=int, help="couverture visée en jours (défaut : celle de stock:config, sinon 3)")
    sp.add_argument("--enrolled-list", dest="enrolled_list", help="liste des inscrits (sinon stock:config, sinon listes des automations actives)")
    sp.add_argument("--reserve-list", dest="reserve_list", help="liste de réserve (contacts pas encore inscrits)")
    sp.add_argument("--exclude-email-regex", dest="exclude_email_regex", help="adresses écartées (expression régulière PostgreSQL, insensible à la casse)")
    sp.add_argument("--class-field", dest="class_field", help="colonne qui porte la classe (défaut custom_string_5)")
    sp.add_argument("--require", action="append", help="colonne qui doit être renseignée (ex. custom_string_1) ; répétable")
    sp.add_argument("--exclude-prefix", dest="exclude_prefix", action="append", help="colonne:préfixe qui écarte le contact (ex. custom_string_1:cart_) ; répétable")
    sp.add_argument("--json", action="store_true", help="sortie JSON brute (contrat de l'API)")
    sp.set_defaults(func=cmd_stock_overview, _routes=["/api/veridian/stock.overview"])

    sp = sub.add_parser("stock:config",
                        help="définition du stock (listes d'inscrits et de réserve, filtres, couverture visée) ; avec des options : l'enregistre (les autres valeurs sont conservées)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--enrolled-list", dest="enrolled_list")
    sp.add_argument("--reserve-list", dest="reserve_list")
    sp.add_argument("--enroll-automation", dest="enroll_automation", help="automation dans laquelle on inscrit")
    sp.add_argument("--exclude-email-regex", dest="exclude_email_regex")
    sp.add_argument("--class-field", dest="class_field")
    sp.add_argument("--require", action="append")
    sp.add_argument("--exclude-prefix", dest="exclude_prefix", action="append")
    sp.add_argument("--target-days", dest="target_days", type=int, help="couverture visée en jours (1 à 60)")
    sp.set_defaults(func=cmd_stock_config, _routes=["/api/veridian/stock.config", "/api/veridian/stock.config.set"])

    sp = sub.add_parser("contacts:intake", help="import en masse dédoublonné (email, SIREN, domaine), sans désinscrits, rebonds ni plaintes")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--file", required=True, help="CSV avec en-tête 'email', ou tableau JSON ; lots de 1000")
    sp.add_argument("--lists", help="listes, séparées par des virgules")
    sp.add_argument("--dedupe", help="email, siren, domain (défaut : les trois)")
    sp.add_argument("--existing", choices=["attach", "update", "skip"], help="adresse déjà présente (défaut attach : fiche intacte, ajoutée aux listes)")
    sp.add_argument("--dry-run", dest="dry_run", action="store_true", help="simulation, rien n'est écrit")
    sp.add_argument("--allow-triggers", dest="allow_triggers", action="store_true", help="accepter qu'une séquence active démarre (ENVOIE)")
    sp.set_defaults(func=cmd_contacts_intake, _routes=["/api/veridian/contacts.intake"])

    sp = sub.add_parser("reservoir:status", help="état des listes : activables, et pourquoi pas les autres")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--lists", help="listes, séparées par des virgules (défaut : toutes)")
    sp.add_argument("--automation", help="séquence visée")
    sp.set_defaults(func=cmd_reservoir_status, _routes=["/api/veridian/reservoir.summary"])

    sp = sub.add_parser("contacts:state", help="état de 1 à 50 contacts : listes, désinscrit ou rebond, séquences en cours, dernier envoi")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--emails", required=True, help="adresses, séparées par des virgules")
    sp.set_defaults(func=cmd_contacts_state, _routes=["/api/veridian/contacts.state"])

    sp = sub.add_parser("reservoir:lists", help="listes où verser un lot, et celles qui démarrent une séquence active (lists:read)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_reservoir_lists, _routes=["/api/veridian/reservoir.lists"])

    sp = sub.add_parser("liens:rapport", help="clics par lien d'un envoi : clics totaux et cliqueurs uniques par URL (messages:read)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--broadcast", required=True, help="identifiant de l'envoi (campagne)")
    sp.set_defaults(func=cmd_liens_rapport, _routes=["/api/veridian/liens.rapport"])

    sp = sub.add_parser("reservoir:activate", help="fait entrer un lot de contacts dans une séquence active (ENVOIE, dans les plafonds)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--automation", required=True)
    sp.add_argument("--list"); sp.add_argument("--segment"); sp.add_argument("--emails", help="adresses séparées par des virgules")
    sp.add_argument("--limit", type=int, help="taille du lot (défaut 100, max 1000)")
    sp.add_argument("--include-contacted", dest="include_contacted", action="store_true")
    sp.add_argument("--batch-id", dest="batch_id", help="nom du lot : le rejouer ne fait entrer personne de plus")
    sp.add_argument("--dry-run", dest="dry_run", action="store_true")
    sp.set_defaults(func=cmd_reservoir_activate, _routes=["/api/veridian/reservoir.activate"])

    sp = sub.add_parser("policy:suggest-enrollment",
                        help="combien de contacts de la réserve inscrire, par classe, pour tenir N jours de couverture sans dépasser les plafonds, et combien aller chercher ; n'inscrit personne")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--days", type=int, help="jours d'envoi à couvrir (défaut : stock:config, sinon 3)")
    sp.add_argument("--emails", action="store_true", help="donne aussi les adresses à inscrire (priorité puis score) et les commandes pour le faire")
    sp.add_argument("--limit", type=int, help="adresses au plus par classe avec --emails (défaut 200, max 2000)")
    sp.add_argument("--enrolled-list", dest="enrolled_list")
    sp.add_argument("--reserve-list", dest="reserve_list")
    sp.add_argument("--enroll-automation", dest="enroll_automation", help="automation dans laquelle on inscrit")
    sp.add_argument("--exclude-email-regex", dest="exclude_email_regex")
    sp.add_argument("--class-field", dest="class_field")
    sp.add_argument("--require", action="append")
    sp.add_argument("--exclude-prefix", dest="exclude_prefix", action="append")
    sp.add_argument("--json", action="store_true", help="sortie JSON brute (contrat de l'API)")
    sp.set_defaults(func=cmd_policy_suggest, _routes=["/api/veridian/policy.suggest-enrollment"])

    sp = sub.add_parser("reconcile:run",
                        help="recoupe statuts, compteurs, classes et stock avec la réalité ; écarts expliqués en français avec réparation proposée (exit 0 concorde, 1 écarts, 2 non abouti)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--check", action="append", help="limite à un contrôle (code ou numéro : statut_coherent|3, compteurs|4, classes|6, stock|7) ; répétable")
    sp.add_argument("--json", action="store_true", help="sortie JSON brute")
    sp.set_defaults(func=cmd_reconcile_run, _routes=["/api/veridian/reconcile.run"])

    sp = sub.add_parser("reconcile:report", help="écarts ouverts du réconciliateur, sans rien exécuter")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--check", help="un seul contrôle (code ou numéro)")
    sp.add_argument("--all", action="store_true", help="inclut les écarts résolus")
    sp.add_argument("--json", action="store_true", help="sortie JSON brute")
    sp.set_defaults(func=cmd_reconcile_report, _routes=["/api/veridian/reconcile.report"])

    sp = sub.add_parser("reconcile:resolve", help="applique (--yes), simule (--dry-run) ou écarte (--dismiss) la réparation proposée d'un écart")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--id", dest="finding_id", required=True, help="identifiant de l'écart (reconcile:report)")
    sp.add_argument("--dry-run", action="store_true", help="simulation côté serveur : rien n'est modifié")
    sp.add_argument("--dismiss", action="store_true", help="écarte l'écart 7 jours (cas voulu)")
    sp.add_argument("--note", help="note jointe à --dismiss")
    sp.add_argument("--yes", action="store_true", help="exécute pour de vrai la réparation")
    sp.set_defaults(func=cmd_reconcile_resolve, _routes=["/api/veridian/reconcile.resolve"])

    import notifuse_mail  # L1 : boîte unifiée (module séparé)
    notifuse_mail.register(sub)

    sp = sub.add_parser("queue:explain",
                        help="pourquoi les mails sont en file : groupes par automation, nœud, raison, profil ; --entry ID pour une entrée et sa dernière décision gate par gate")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--group-by", help="liste séparée par des virgules parmi automation,node,reason,profile,class (défaut serveur : automation,node,reason,profile)")
    sp.add_argument("--automation", help="filtre : id d'automation")
    sp.add_argument("--node", help="filtre : id de nœud")
    sp.add_argument("--reason", help="filtre : code de raison (window_closed, capacity, class_rate, not_examined…)")
    sp.add_argument("--profile", help="filtre : id de profil d'envoi")
    sp.add_argument("--class", dest="klass", help="filtre : classe du fournisseur destinataire (ovh, google…)")
    sp.add_argument("--status", help="filtre : statut de l'entrée")
    sp.add_argument("--entry", help="détail d'UNE entrée et sa dernière décision, gate par gate")
    sp.add_argument("--json", action="store_true", help="sortie JSON brute")
    sp.set_defaults(func=cmd_queue_explain, _routes=["/api/veridian/queue.explain", "/api/veridian/decisions.list"])

    # ---- L2 : dossiers natifs (V65) ----
    def _pos_args(sp):
        sp.add_argument("--position", type=int, help="rang parmi les frères (0 = en tête) ; sans option : en queue")
        sp.add_argument("--before", help="id d'un frère : se placer juste avant lui")

    sp = sub.add_parser("folders:list", help="arbre des dossiers d'un genre (dossiers, compteurs, objets) ; range d'après leur nom les objets créés à l'ancienne")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--kind", required=True, choices=_FOLDER_KINDS)
    sp.add_argument("--json", action="store_true", help="sortie JSON brute")
    sp.set_defaults(func=cmd_folders_list, _routes=["/api/veridian/folders.list"])

    sp = sub.add_parser("folders:create", help="crée un dossier, ou tout un chemin avec --path \"A / B / C\" (idempotent)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--kind", required=True, choices=_FOLDER_KINDS)
    sp.add_argument("--name", help="nom du dossier (sans « / » entouré d'espaces)")
    sp.add_argument("--parent", help="id du dossier parent (défaut : racine)")
    sp.add_argument("--path", help="chemin complet, niveaux manquants créés")
    _pos_args(sp)
    sp.set_defaults(func=cmd_folders_create, _routes=["/api/veridian/folders.create"])

    sp = sub.add_parser("folders:rename", help="renomme un dossier ; le nom « chemin complet » de chaque objet dessous suit")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--id", required=True)
    sp.add_argument("--name", required=True)
    sp.set_defaults(func=cmd_folders_rename, _routes=["/api/veridian/folders.rename"])

    sp = sub.add_parser("folders:move", help="déplace un dossier et son contenu (--parent root pour la racine)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--id", required=True)
    sp.add_argument("--parent", help="id du dossier destination, ou root")
    _pos_args(sp)
    sp.set_defaults(func=cmd_folders_move, _routes=["/api/veridian/folders.move"])

    sp = sub.add_parser("folders:delete", help="supprime un dossier (refusé s'il n'est pas vide, sauf --to-parent) ; ne supprime jamais un objet")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--id", required=True)
    sp.add_argument("--to-parent", action="store_true", help="remonte le contenu d'un cran avant de supprimer")
    sp.set_defaults(func=cmd_folders_delete, _routes=["/api/veridian/folders.delete"])

    sp = sub.add_parser("folders:reorder", help="fixe l'ordre des enfants d'un dossier : ceux listés passent en tête, dans l'ordre donné")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--kind", required=True, choices=_FOLDER_KINDS)
    sp.add_argument("--parent", help="id du dossier (défaut : racine)")
    sp.add_argument("--folders", help="ids de sous-dossiers séparés par des virgules")
    sp.add_argument("--items", help="ids d'objets séparés par des virgules")
    sp.set_defaults(func=cmd_folders_reorder, _routes=["/api/veridian/folders.reorder"])

    for _kind in _FOLDER_KINDS:
        sp = sub.add_parser(f"{_kind}:move", help=f"range des {_kind} dans un dossier (le nom « A / B / C » stocké suit)")
        sp.add_argument("workspace", nargs="?", default=None)
        sp.add_argument("--id", action="append", help="id de l'objet (répétable)")
        sp.add_argument("--folder", help="id du dossier destination")
        sp.add_argument("--path", help="chemin destination « A / B » (créé au besoin)")
        sp.add_argument("--root", action="store_true", help="sortir de tout dossier")
        sp.add_argument("--name", help="nouveau libellé court (un seul objet)")
        _pos_args(sp)
        sp.set_defaults(func=_cmd_items_move(_kind), _routes=[f"/api/veridian/{_kind}.move"])

    sp = sub.add_parser("logs:decisions",
                        help="journal des décisions du worker (envoyé, reporté, échoué, écarté, sorti, recalculé) ; --trace pour les portes")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--email", help="filtre : e-mail du contact")
    sp.add_argument("--automation", help="filtre : id d'automation")
    sp.add_argument("--node", help="filtre : id de nœud")
    sp.add_argument("--entry", help="filtre : id d'entrée de file")
    sp.add_argument("--reason", help="filtre : code de raison")
    sp.add_argument("--outcome", choices=list(_OUTCOMES), help="filtre : issue de la décision")
    sp.add_argument("--since", help="durée (30m, 2h, 7d) ou date RFC3339")
    sp.add_argument("--limit", type=int, help="nombre de décisions par page (défaut serveur 50, max 200)")
    sp.add_argument("--trace", action="store_true", help="inclut la trace gate par gate")
    sp.add_argument("--all", action="store_true", help="suit next_cursor jusqu'à 5 pages")
    sp.add_argument("--json", action="store_true", help="sortie JSON brute")
    sp.set_defaults(func=cmd_logs_decisions, _routes=["/api/veridian/decisions.list"])

    sp = sub.add_parser("logs:alternance",
                        help="alternance des éditeurs de passerelle sur les envois partis : plus longue série d'un même éditeur (1 attendu)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--since", required=True, help="durée (30m, 2h, 7d) ou date RFC3339")
    sp.add_argument("--until", help="date RFC3339 exclue (défaut : maintenant)")
    sp.add_argument("--json", action="store_true", help="sortie JSON")
    sp.set_defaults(func=cmd_logs_alternance, _routes=["/api/veridian/decisions.list"])

    sp = sub.add_parser("queue:recompute",
                        help="remet des entrées en file au recalcul (next_retry_at et raison effacés) ; sans --yes : affiche et ne fait rien")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--automation", help="id d'automation (obligatoire sauf si --entry)")
    sp.add_argument("--node", help="filtre : id de nœud")
    sp.add_argument("--reason", help="filtre : code de raison")
    sp.add_argument("--profile", help="filtre : id de profil d'envoi")
    sp.add_argument("--entry", action="append", help="id d'entrée (répétable)")
    sp.add_argument("--limit", type=int, required=True, help="nombre maximal d'entrées touchées (1..5000)")
    sp.add_argument("--yes", action="store_true", help="exécute réellement (sans lui : dry-run)")
    sp.set_defaults(func=cmd_queue_recompute, _routes=["/api/veridian/queue.recompute"])

    sp = sub.add_parser("profiles:pause", help="met un profil commercial en pause : le worker bascule sur le reste du pool (refusé sur un transactionnel)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--id", required=True, help="id du profil d'envoi")
    sp.set_defaults(func=cmd_profiles_pause, _routes=["/api/veridian/emailProfiles.pause"])

    sp = sub.add_parser("profiles:resume", help="relance un profil en pause")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--id", required=True, help="id du profil d'envoi")
    sp.set_defaults(func=cmd_profiles_resume, _routes=["/api/veridian/emailProfiles.resume"])

    sp = sub.add_parser("integrations:create-smtp", help="crée une intégration SMTP d'envoi (clé en écriture sur le workspace)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--name", required=True)
    sp.add_argument("--host", required=True)
    sp.add_argument("--port", type=int, required=True)
    sp.add_argument("--user", required=True)
    password = sp.add_mutually_exclusive_group(required=True)
    password.add_argument("--password", help="secret littéral (déconseillé : visible dans argv)")
    password.add_argument("--password-env", dest="password_env",
                          help="nom de variable dans ~/credentials/.all-creds.env (recommandé)")
    sp.add_argument("--from-email", dest="from_email", required=True)
    sp.add_argument("--from-name", dest="from_name")
    sp.add_argument("--rate", type=int, help="rate_limit_per_minute (défaut 60)")
    sp.add_argument("--no-tls", dest="no_tls", action="store_true")
    sp.set_defaults(func=cmd_integrations_create_smtp)

    sp = sub.add_parser("integrations:create-imap", help="crée une boîte IMAP de retour (clé en écriture sur le workspace)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--name", required=True)
    sp.add_argument("--host", required=True)
    sp.add_argument("--port", type=int, required=True)
    sp.add_argument("--user", required=True)
    password = sp.add_mutually_exclusive_group(required=True)
    password.add_argument("--password", help="secret littéral (déconseillé : visible dans argv)")
    password.add_argument("--password-env", dest="password_env",
                          help="nom de variable dans ~/credentials/.all-creds.env (recommandé)")
    sp.add_argument("--folder")
    sp.add_argument("--interval", type=int)
    sp.add_argument("--no-tls", dest="no_tls", action="store_true")
    sp.add_argument("--tls-server-name", dest="tls_server_name",
                    help="nom du certificat à vérifier quand --host est une IP privée (Tailscale)")
    sp.set_defaults(func=cmd_integrations_create_imap)

    sp = sub.add_parser("integrations:create-supabase",
                        help="crée une intégration Supabase (auth hooks, owner)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--name", required=True)
    sp.add_argument("--email-hook-key", dest="email_hook_key",
                    help="signature_key du Send Email Hook (chiffrée)")
    sp.add_argument("--user-hook-key", dest="user_hook_key",
                    help="signature_key du Before User Created Hook (chiffrée)")
    sp.add_argument("--add-to-lists", dest="add_to_lists",
                    help="list_ids (virgule) où ajouter les users créés")
    sp.add_argument("--custom-json-field", dest="custom_json_field",
                    help="custom_json_1..5 pour user_metadata")
    sp.add_argument("--reject-disposable", dest="reject_disposable", action="store_true")
    sp.set_defaults(func=cmd_integrations_create_supabase)

    sp = sub.add_parser("integrations:create-firecrawl",
                        help="crée une intégration Firecrawl (owner)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--name", required=True)
    sp.add_argument("--api-key", dest="api_key", required=True)
    sp.add_argument("--base-url", dest="base_url", help="endpoint self-hosted (optionnel)")
    sp.set_defaults(func=cmd_integrations_create_firecrawl)

    sp = sub.add_parser("integrations:create-llm",
                        help="crée une intégration LLM anthropic|openai (owner)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--name", required=True)
    sp.add_argument("--provider", required=True, choices=["anthropic", "openai"])
    sp.add_argument("--api-key", dest="api_key", required=True)
    sp.add_argument("--model", help="modèle (REQUIS par l'API ; défaut par provider)")
    sp.add_argument("--base-url", dest="base_url", help="endpoint OpenAI-compatible (openai)")
    sp.set_defaults(func=cmd_integrations_create_llm)

    sp = sub.add_parser("integrations:get", help="détail d'une intégration")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_integrations_get)

    sp = sub.add_parser("integrations:delete", help="supprime une intégration (owner)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_integrations_delete)

    sp = sub.add_parser("integrations:verify",
                        help="vérifie un profil d'envoi par un VRAI envoi vers --to (HMAC admin, notifuse-admin seulement)")
    sp.add_argument("workspace"); sp.add_argument("--id", required=True)
    sp.add_argument("--to", required=True, help="destinataire du mail de test (envoi réel !)")
    sp.set_defaults(func=cmd_integrations_verify)

    sp = sub.add_parser("integrations:export",
                        help="exporte les identifiants SMTP/IMAP d'un workspace (HMAC admin, notifuse-admin seulement)")
    sp.add_argument("workspace")
    sp.add_argument("--id", help="une seule intégration (sinon toutes les SMTP/IMAP)")
    sp.add_argument("--out", help="fichier de sortie, créé en 0600 (refusé s'il existe déjà)")
    sp.add_argument("--stdout", action="store_true", help="écrit sur stdout : le secret sort en clair (explicite)")
    sp.add_argument("--format", choices=["json", "env"], default="json", help="json (défaut) ou env (NOM_TYPE_CHAMP='valeur')")
    sp.set_defaults(func=cmd_integrations_export)

    sp = sub.add_parser("integrations:update",
                        help="update générique d'une intégration par type (owner, préserve secrets)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.add_argument("--name", help="renomme (sinon name actuel préservé)")
    sp.add_argument("--settings", help="bloc type-spécifique brut JSON (ou @file) — échappatoire")
    sp.add_argument("--api-key", dest="api_key", help="firecrawl/llm : nouvelle clé")
    sp.add_argument("--model", help="llm : nouveau modèle")
    sp.add_argument("--provider", choices=["anthropic", "openai"], help="llm : kind")
    sp.add_argument("--base-url", dest="base_url")
    sp.add_argument("--email-hook-key", dest="email_hook_key", help="supabase")
    sp.add_argument("--user-hook-key", dest="user_hook_key", help="supabase")
    sp.set_defaults(func=cmd_integrations_update)

    # settings
    sp = sub.add_parser("settings:get", help="dump des settings du workspace (owner)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--key", help="ne sortir qu'une clé")
    sp.set_defaults(func=cmd_settings_get)

    sp = sub.add_parser("settings:set", help="patche UNE clé de settings (merge+update, owner)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("key", help="clé éditable (voir settings:keys via --help)")
    sp.add_argument("value", help="valeur (JSON pour objets/listes ; true/false ; nombre ; texte)")
    sp.set_defaults(func=cmd_settings_set)

    sp = sub.add_parser("settings:update",
                        help="merge un objet settings (--file/--data) sur l'existant (owner)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--file", help="fichier JSON de settings (patch partiel)")
    sp.add_argument("--data", help="JSON inline de settings (patch partiel)")
    sp.add_argument("--force", action="store_true",
                    help="ignore l'avertissement sur les clés non persistées")
    sp.set_defaults(func=cmd_settings_update)

    # broadcasts
    sp = sub.add_parser("broadcasts:list", help="liste les broadcasts")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--param", action="append", help="filtre k=v (status, limit…)")
    sp.set_defaults(func=cmd_list, resource="broadcasts")

    sp = sub.add_parser("broadcasts:get", help="détail d'un broadcast")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_get, resource="broadcasts")

    sp = sub.add_parser("broadcasts:create", help="crée un broadcast (--data @file.json)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--data", required=True)
    sp.set_defaults(func=cmd_broadcasts_create)

    for act in ("cancel", "pause", "resume", "delete"):
        sp = sub.add_parser(f"broadcasts:{act}", help=f"{act} un broadcast")
        sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
        sp.set_defaults(func=cmd_broadcasts_action, action=act)

    sp = sub.add_parser("broadcasts:schedule", help="planifie un broadcast")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.add_argument("--at", help="ISO datetime ; absent = send_now")
    sp.set_defaults(func=cmd_broadcasts_schedule)

    sp = sub.add_parser("broadcasts:send-test", help="envoi de test (VRAI mail, --real-send)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.add_argument("--email", required=True)
    sp.add_argument("--real-send", dest="real_send", action="store_true")
    sp.set_defaults(func=cmd_broadcasts_send_test)

    # templates
    sp = sub.add_parser("templates:list", help="liste les templates")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--param", action="append", help="filtre k=v")
    sp.set_defaults(func=cmd_list, resource="templates")

    sp = sub.add_parser("templates:get", help="détail d'un template")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_get, resource="templates")

    sp = sub.add_parser("templates:create", help="crée un template (--data @file.json)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--data", required=True)
    sp.set_defaults(func=cmd_templates_create)

    sp = sub.add_parser("templates:delete", help="supprime un template")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_delete, resource="templates")

    sp = sub.add_parser("templates:compile", help="compile un MJML tree → HTML (preview, zéro envoi)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--id", help="template_id (récupère son visual_editor_tree)")
    sp.add_argument("--tree", help="visual_editor_tree MJML inline JSON ou @file")
    sp.add_argument("--data", help="test_data Liquid JSON (ou @file)")
    sp.add_argument("--body", help="champs body additionnels JSON (ou @file)")
    sp.set_defaults(func=cmd_templates_compile)

    sp = sub.add_parser("templates:push",
                        help="create/update depuis un fichier texte brut, MJML ou HTML")
    sp.add_argument("workspace", nargs="?", default=None)
    source = sp.add_mutually_exclusive_group(required=True)
    source.add_argument("--file", help="fichier .mjml ou .html (contenu réel)")
    source.add_argument("--plain-text-file", dest="plain_text_file",
                        help="fichier .txt envoyé en MIME text/plain pur")
    sp.add_argument("--name", required=True, help="nom du template (≤32)")
    sp.add_argument("--id", help="template_id cible (sinon résolu par name, sinon slug)")
    sp.add_argument("--subject", help="sujet email (défaut = name)")
    sp.add_argument("--subject-preview", dest="subject_preview",
                    help="aperçu de boîte mail explicite ; omettre pour ne rien afficher")
    sp.add_argument("--category", help="catégorie (défaut marketing, ≤20)")
    sp.add_argument("--sender-id", dest="sender_id")
    sp.add_argument("--reply-to", dest="reply_to")
    sp.add_argument("--test-data", dest="test_data", help="test_data Liquid JSON (ou @file)")
    sp.add_argument("--as-html", dest="as_html", action="store_true",
                    help="force le wrap HTML→mj-raw même sans extension .html")
    sp.add_argument("--no-validate", dest="no_validate", action="store_true",
                    help="saute la compilation de validation")
    sp.add_argument("--real-send", dest="real_send", action="store_true",
                    help="(garde-fou) envoi de test réel — voir transactional:send")
    sp.add_argument("--to", help="destinataire pour --real-send")
    sp.set_defaults(func=cmd_templates_push)

    # contacts
    sp = sub.add_parser("contacts:list", help="liste les contacts")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--param", action="append", help="filtre k=v (limit…)")
    sp.set_defaults(func=cmd_list, resource="contacts")

    sp = sub.add_parser("contacts:count", help="nombre de contacts")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_contacts_count)

    sp = sub.add_parser("contacts:get", help="contact par email")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--email", required=True)
    sp.set_defaults(func=cmd_contacts_get)

    sp = sub.add_parser("contacts:upsert", help="upsert un contact")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--email"); sp.add_argument("--data", help="objet contact JSON (ou @file)")
    sp.set_defaults(func=cmd_contacts_upsert)

    sp = sub.add_parser("contacts:import", help="import batch (--data tableau JSON, ou --file CSV)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--data", help="tableau JSON de contacts (ou @file.json) -- exclusif avec --file")
    sp.add_argument("--file", help="CSV avec en-tete 'email' (+ colonnes libres) -- exclusif avec --data, importe par lots de %d" % _CONTACTS_IMPORT_BATCH_SIZE)
    sp.add_argument("--lists", help="list_ids séparés par virgule à abonner (subscribe_to_lists)")
    sp.set_defaults(func=cmd_contacts_import)

    sp = sub.add_parser("corbeille:list", help="contacts ou campagnes supprimés, restaurables 30 jours au moins")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--genre", choices=("contact", "campagne"), required=True)
    sp.add_argument("--recherche", help="adresse, nom ou identifiant")
    sp.set_defaults(func=cmd_corbeille_list)

    sp = sub.add_parser("corbeille:restaurer", help="restaure une entrée de la corbeille (rien ne part)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_corbeille_restaurer)

    sp = sub.add_parser("corbeille:vider", help="efface pour de bon une entrée de la corbeille")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.add_argument("--confirme", action="store_true", help="exigé par le serveur : aucune restauration ensuite")
    sp.set_defaults(func=cmd_corbeille_vider)

    sp = sub.add_parser("contacts:delete", help="supprime un contact (restaurable : corbeille:list)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--email", required=True)
    sp.set_defaults(func=cmd_contacts_delete)

    sp = sub.add_parser("lists:subscribe", help="abonne un contact à des listes")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--email", required=True)
    sp.add_argument("--lists", required=True, help="list_ids séparés par virgule")
    sp.add_argument("--data", help="champs contact supplémentaires JSON")
    sp.set_defaults(func=cmd_lists_subscribe)

    sp = sub.add_parser("lists:list", help="liste les listes de contacts")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--param", action="append", help="filtre k=v")
    sp.set_defaults(func=cmd_list, resource="lists")

    sp = sub.add_parser("lists:get", help="détail d'une liste")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_get, resource="lists")

    sp = sub.add_parser("lists:create", help="crée une liste")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--id", help="id de la liste")
    sp.add_argument("--name", help="nom de la liste")
    sp.add_argument("--description")
    sp.add_argument("--double-optin", dest="double_optin", action="store_true")
    sp.add_argument("--public", action="store_true")
    sp.add_argument("--data", help="objet liste complet JSON (échappatoire)")
    sp.set_defaults(func=cmd_lists_create)

    sp = sub.add_parser("lists:update", help="met à jour une liste")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.add_argument("--name")
    sp.add_argument("--data", help="objet liste JSON (échappatoire)")
    sp.set_defaults(func=cmd_lists_update)

    sp = sub.add_parser("lists:delete", help="supprime une liste")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_delete, resource="lists")

    sp = sub.add_parser("lists:stats", help="stats d'abonnement d'une liste")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_lists_stats)

    # segments
    sp = sub.add_parser("segments:list", help="liste les segments")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--param", action="append", help="filtre k=v")
    sp.set_defaults(func=cmd_list, resource="segments")

    sp = sub.add_parser("segments:get", help="détail d'un segment")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_get, resource="segments")

    sp = sub.add_parser("segments:create", help="crée un segment (--data @file : id,name,color,tree,timezone)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--data", required=True)
    sp.set_defaults(func=cmd_segments_create)

    sp = sub.add_parser("segments:delete", help="supprime un segment")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_delete, resource="segments")

    sp = sub.add_parser("segments:contacts", help="contacts d'un segment")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_segments_contacts)

    sp = sub.add_parser("segments:rebuild", help="recalcule un segment")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_segments_rebuild)

    # members / team
    sp = sub.add_parser("members:list", help="humains membres (hub_user_id, adresse, rôle, espace) ; permissions : members:get-permissions")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_members_list)

    sp = sub.add_parser("members:get-permissions",
                        help="affiche les permissions d'un membre — read-only (owner)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--user-id", dest="user_id", help="user_id précis (défaut: tous les membres)")
    sp.add_argument("--email", help="filtre par email au lieu du user_id")
    sp.set_defaults(func=cmd_members_get_permissions)

    # Note: par DÉFAUT un membre invité reçoit les PLEINS DROITS (10 ressources
    # read+write). --read-only ou --resources pour restreindre. Sans ça, la route
    # serveur crée un membre SANS permission → dashboard cassé ("insufficient perms").
    sp = sub.add_parser("members:invite",
                        help="invite un membre PAR LE HUB (owner) ; pleins droits, à restreindre ensuite par members:permissions")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--email", required=True)
    sp.add_argument("--read-only", dest="read_only", action="store_true",
                    help="refusé : restreindre après acceptation (members:permissions)")
    sp.add_argument("--resources", help="refusé : restreindre après acceptation (members:permissions)")
    sp.add_argument("--permissions", help="refusé : restreindre après acceptation (members:permissions)")
    sp.set_defaults(func=cmd_members_invite)

    sp = sub.add_parser("members:remove", help="retire un membre (owner)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--user-id", dest="user_id", required=True)
    sp.set_defaults(func=cmd_members_remove)

    sp = sub.add_parser("members:permissions",
                        help="(re)définit les permissions d'un membre — PLEINS DROITS par défaut (owner)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--user-id", dest="user_id", required=True)
    sp.add_argument("--read-only", dest="read_only", action="store_true",
                    help="droits en lecture seule sur les 10 ressources")
    sp.add_argument("--resources", help="restreint aux ressources CSV (ex: contacts,lists,broadcasts)")
    sp.add_argument("--permissions", help="objet UserPermissions JSON brut (ou @file) — override total")
    sp.set_defaults(func=cmd_members_permissions)

    sp = sub.add_parser("magic-link", help="lien de connexion auto-login (route SSO HMAC du Hub)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--email", help="email cible (défaut owner)")
    sp.add_argument("--hub-user-id", dest="hub_user_id", default=None,
                    help="identifiant Hub (sinon résolu par `hub tenant <email>`)")
    sp.set_defaults(func=cmd_magic_link)

    # customEvents
    sp = sub.add_parser("events:list", help="liste les custom events")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--param", action="append", help="filtre k=v")
    sp.set_defaults(func=cmd_list, resource="customEvents")

    sp = sub.add_parser("events:get", help="détail d'un custom event")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_get, resource="customEvents")

    sp = sub.add_parser("events:upsert", help="upsert un custom event (--data @file)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--data", required=True)
    sp.set_defaults(func=cmd_events_upsert)

    # analytics / messages
    sp = sub.add_parser("analytics:query", help="exécute une requête analytics (--query @file)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--query", required=True,
                    help="objet Query JSON (ou @file)")
    sp.set_defaults(func=cmd_analytics_query)

    sp = sub.add_parser("analytics:schemas", help="schémas analytics disponibles")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_analytics_schemas)

    sp = sub.add_parser("messages:list", help="historique des messages envoyés")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--param", action="append", help="filtre k=v (limit, channel…)")
    sp.set_defaults(func=cmd_messages_list)

    # automations
    sp = sub.add_parser("automations:list", help="liste les automations")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--param", action="append", help="filtre k=v (status, list_id…)")
    sp.set_defaults(func=cmd_list, resource="automations")

    sp = sub.add_parser("automations:get", help="détail d'une automation")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_get, resource="automations")

    sp = sub.add_parser("automations:create", help="crée une automation (--data @file)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--data", required=True)
    sp.set_defaults(func=cmd_automations_create)

    for act in ("activate", "pause", "delete"):
        sp = sub.add_parser(f"automations:{act}", help=f"{act} une automation")
        sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
        sp.set_defaults(func=cmd_automations_action, action=act)

    sp = sub.add_parser("automations:update", help="met à jour une automation (--data @file)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True); sp.add_argument("--data", required=True)
    sp.set_defaults(func=cmd_automations_update)

    sp = sub.add_parser("automations:enroll", help="enrôle des contacts dans une automation live")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.add_argument("--emails", required=True, help="emails séparés par virgule")
    sp.set_defaults(func=cmd_automations_enroll)

    # transactional
    sp = sub.add_parser("transactional:list", help="liste les transactional notifications")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_list, resource="transactional")

    sp = sub.add_parser("transactional:get", help="détail d'une notification")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_get, resource="transactional")

    sp = sub.add_parser("transactional:create", help="crée une notification (--data @file)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--data", required=True)
    sp.set_defaults(func=cmd_transactional_create)

    sp = sub.add_parser("transactional:delete", help="supprime une notification")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_delete, resource="transactional")

    sp = sub.add_parser("transactional:send", help="envoie un mail transactionnel (VRAI mail, --real-send)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True, help="notification id")
    sp.add_argument("--email", required=True)
    sp.add_argument("--data", help="variables Liquid JSON")
    sp.add_argument("--real-send", dest="real_send", action="store_true")
    sp.set_defaults(func=cmd_transactional_send)

    # webhooks
    sp = sub.add_parser("webhooks:list", help="liste les webhook subscriptions")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_list, resource="webhookSubscriptions")

    sp = sub.add_parser("webhooks:get", help="détail d'un webhook")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_get, resource="webhookSubscriptions")

    sp = sub.add_parser("webhooks:create", help="crée un webhook subscription")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--name", required=True)
    sp.add_argument("--url", required=True)
    sp.add_argument("--events", required=True, help="event_types séparés par virgule")
    sp.set_defaults(func=cmd_webhooks_create)

    for act in ("delete", "test", "toggle", "regenerateSecret"):
        sp = sub.add_parser(f"webhooks:{act}", help=f"{act} un webhook")
        sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
        sp.set_defaults(func=cmd_webhooks_action, action=act)

    sp = sub.add_parser("webhooks:deliveries", help="livraisons d'un webhook")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.set_defaults(func=cmd_webhooks_deliveries)

    # admin
    sp = sub.add_parser("admin:tenants", help="listing admin des tenants (HMAC)")
    sp.add_argument("--prefix"); sp.add_argument("--orphans", action="store_true")
    sp.add_argument("--limit", type=int)
    sp.set_defaults(func=cmd_admin_tenants)

    sp = sub.add_parser("admin:grant-unlimited", help="tenant → enterprise illimité (HMAC)")
    sp.add_argument("tenant_id"); sp.add_argument("--reason")
    sp.set_defaults(func=cmd_admin_grant)

    sp = sub.add_parser("admin:gc-orphans", help="GC bases workspace orphelines (HMAC, staging)")
    sp.add_argument("--dry-run", dest="dry_run", action="store_true")
    sp.add_argument("--cap", type=int)
    sp.add_argument("--include-clients", dest="include_clients", action="store_true",
                    help="DANGER: inclut les non-test (défaut: exclus)")
    sp.set_defaults(func=cmd_admin_gc)

    sp = sub.add_parser("admin:stats", help="stats cron cleanup (HMAC, staging)")
    sp.set_defaults(func=cmd_admin_stats)

    sp = sub.add_parser("admin:cold-simulate", help="frappe un prédicat de gate cold (HMAC, staging)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--mode", required=True,
                    help="inbound_reply|seed_sent|daily_cap_decision|class_cap_decision|"
                         "per_sender_cap_decision|warmup_cap_decision|sending_window_decision")
    sp.add_argument("--data", help="champs additionnels JSON (contact_email, cap…)")
    sp.set_defaults(func=cmd_admin_cold_simulate)

    # ============================================================ couverture
    # totale (mission 2026-10-03) — priorité prospection, puis long tail.
    sp = sub.add_parser("contactLists:getByIDs", help="statut d'un contact dans une liste précise")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--email", required=True); sp.add_argument("--id", required=True, help="list_id")
    sp.set_defaults(func=cmd_contactlists_get_by_ids, _routes=["/api/contactLists.getByIDs"])

    sp = sub.add_parser("contactLists:getContactsByList", help="contacts d'une liste (avec statut)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True, help="list_id")
    sp.set_defaults(func=cmd_contactlists_by_list, _routes=["/api/contactLists.getContactsByList"])

    sp = sub.add_parser("contactLists:getListsByContact", help="listes d'un contact (avec statut)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--email", required=True)
    sp.set_defaults(func=cmd_contactlists_by_contact, _routes=["/api/contactLists.getListsByContact"])

    sp = sub.add_parser("contactLists:updateStatus", help="change le statut d'un contact sur une liste")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--email", required=True)
    sp.add_argument("--id", required=True, help="list_id")
    sp.add_argument("--status", required=True, help="active|unsubscribed|bounced|complained...")
    sp.set_defaults(func=cmd_contactlists_update_status, _routes=["/api/contactLists.updateStatus"])

    sp = sub.add_parser("contactLists:removeContact", help="retire un contact d'une liste")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--email", required=True)
    sp.add_argument("--id", required=True, help="list_id")
    sp.set_defaults(func=cmd_contactlists_remove, _routes=["/api/contactLists.removeContact"])

    sp = sub.add_parser("automations:nodeExecutions", help="où un contact est bloqué dans l'automation (par nœud)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True, help="automation_id")
    sp.add_argument("--email", required=True)
    sp.set_defaults(func=cmd_automations_node_executions, _routes=["/api/automations.nodeExecutions"])

    sp = sub.add_parser("automations:enrollments", help="contacts inscrits à une automation (statut, nœud courant, prochaine date) ; pagination par curseur")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True, help="automation_id")
    sp.add_argument("--status", choices=["active", "completed", "exited", "failed"], help="active = en cours (active + sending)")
    sp.add_argument("--limit", type=int, default=50, help="taille de page (1 à 500, défaut 50)")
    sp.add_argument("--cursor", help="next_cursor de la page précédente (vide = première page)")
    sp.set_defaults(func=cmd_automations_enrollments, _routes=["/api/automations.enrollments"])

    sp = sub.add_parser("queue:entries", help="entrées de file d'une automation (statut, classe, profil, nœud) ; curseur")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--automation", required=True, help="automation_id")
    sp.add_argument("--node", help="filtre : id de nœud")
    sp.add_argument("--profile", help="filtre : id de profil d'envoi")
    sp.add_argument("--class", dest="klass", help="filtre : classe du fournisseur destinataire (google, microsoft...)")
    sp.add_argument("--status", choices=["pending", "processing", "failed", "paused"])
    sp.add_argument("--cursor", help="next_cursor de la page précédente")
    sp.add_argument("--limit", type=int, default=50, help="taille de page (1 à 500)")
    sp.set_defaults(func=cmd_queue_entries, _routes=["/api/veridian/queue.entries"])

    sp = sub.add_parser("queue:cancel", help="annule des entrées de file (motif obligatoire, journalisé ; ne sort PAS le contact de son automation, cf automations:exit-contact) ; sans --yes : dry-run")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--automation", help="périmètre : id d'automation (obligatoire sauf si --entry)")
    sp.add_argument("--entry", action="append", help="id d'entrée (répétable)")
    sp.add_argument("--node", help="filtre : id de nœud")
    sp.add_argument("--profile", help="filtre : id de profil d'envoi")
    sp.add_argument("--class", dest="klass", help="filtre : classe du fournisseur destinataire")
    sp.add_argument("--status", choices=["pending", "failed", "paused"], help="filtre : statut (processing n'est jamais annulé)")
    sp.add_argument("--reason", required=True, help="motif (entre dans le journal, 120 caractères max)")
    sp.add_argument("--limit", type=int, default=100, help="nombre maximal d'entrées (1 à 500)")
    sp.add_argument("--yes", action="store_true", help="exécute l'annulation ; sans ce drapeau, dry-run")
    sp.set_defaults(func=cmd_queue_cancel, _routes=["/api/veridian/queue.cancel"])

    sp = sub.add_parser("templates:update", help="patch direct d'un template (--data @file, sans repasser par templates:push)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.add_argument("--data", required=True, help="champs à modifier JSON (ou @file)")
    sp.set_defaults(func=cmd_templates_update, _routes=["/api/templates.update"])

    sp = sub.add_parser("segments:update", help="met à jour un segment (--data @file : name/color/tree/timezone)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.add_argument("--data", required=True)
    sp.set_defaults(func=cmd_segments_update, _routes=["/api/segments.update"])

    sp = sub.add_parser("segments:preview", help="prévisualise un arbre de segment SANS le créer (--tree @file)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--tree", required=True, help="TreeNode JSON (ou @file)")
    sp.add_argument("--limit", type=int)
    sp.set_defaults(func=cmd_segments_preview, _routes=["/api/segments.preview"])

    sp = sub.add_parser("messages:broadcastStats", help="stats d'envoi d'un broadcast précis")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True, help="broadcast_id")
    sp.set_defaults(func=cmd_messages_broadcast_stats, _routes=["/api/messages.broadcastStats"])

    sp = sub.add_parser("integrations:test-smtp", help="teste le SMTP d'une intégration du WORKSPACE (settings.testSmtp)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True, help="integration_id")
    sp.set_defaults(func=cmd_workspace_test_smtp, _routes=["/api/settings.testSmtp"])

    sp = sub.add_parser("webhooks:update", help="met à jour un webhook subscription")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.add_argument("--name"); sp.add_argument("--url")
    sp.add_argument("--events", help="event_types CSV")
    sp.add_argument("--enabled", type=lambda v: v.lower() in ("1", "true", "yes"))
    sp.add_argument("--data", help="objet additionnel JSON (ex custom_event_filters)")
    sp.set_defaults(func=cmd_webhooks_update, _routes=["/api/webhookSubscriptions.update"])

    sp = sub.add_parser("webhooks:eventTypes", help="liste les event_types disponibles pour un webhook")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.set_defaults(func=cmd_webhooks_event_types, _routes=["/api/webhookSubscriptions.eventTypes"])

    sp = sub.add_parser("events:import", help="import batch de custom events (--data tableau JSON ou --file)")
    sp.add_argument("workspace", nargs="?", default=None)
    grp = sp.add_mutually_exclusive_group(required=True)
    grp.add_argument("--data"); grp.add_argument("--file")
    sp.set_defaults(func=cmd_events_import, _routes=["/api/customEvents.import"])

    sp = sub.add_parser("contacts:get-by-external-id", help="contact par external_id")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--external-id", dest="external_id", required=True)
    sp.set_defaults(func=cmd_contacts_get_by_external_id, _routes=["/api/contacts.getByExternalID"])

    sp = sub.add_parser("transactional:update", help="met à jour une notification transactionnelle (--data champs à changer)")
    sp.add_argument("workspace", nargs="?", default=None); sp.add_argument("--id", required=True)
    sp.add_argument("--data", required=True, help="objet 'updates' JSON (ou @file)")
    sp.set_defaults(func=cmd_transactional_update, _routes=["/api/transactional.update"])

    sp = sub.add_parser("transactional:testTemplate", help="envoie un test de template transactional (VRAI mail)")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--template-id", dest="template_id", required=True)
    sp.add_argument("--integration-id", dest="integration_id", required=True)
    sp.add_argument("--sender-id", dest="sender_id", required=True)
    sp.add_argument("--email", required=True, help="destinataire du test")
    sp.add_argument("--language", default="en")
    sp.add_argument("--options", help="EmailOptions JSON additionnel (ou @file)")
    sp.set_defaults(func=cmd_transactional_test_template, _routes=["/api/transactional.testTemplate"])

    # ---- long tail générique (resource.verb) ----
    for rv, method, name, needs_ws in GENERIC_RESOURCE_ROUTES:
        sp = sub.add_parser(name, help=f"{rv} ({method}, générique couverture totale)")
        if needs_ws:
            sp.add_argument("workspace", nargs="?", default=None)
        else:
            sp.add_argument("--workspace", help="workspace de référence (JWT owner) si la route en a besoin")
        sp.add_argument("--id", help="id de la ressource visée (si applicable)")
        sp.add_argument("--param", action="append", help="query param k=v (GET)")
        sp.add_argument("--set", action="append", help="champ body k=v simple (POST)")
        sp.add_argument("--data", help="body JSON complet (ou @file) — prioritaire sur --set")
        sp.set_defaults(func=cmd_generic_rv, _rv=rv, _method=method, _routes=[f"/api/{rv}"])

    # ---- agent.exchangeToken : bespoke (reponse text/plain, pas JSON) ----
    sp = sub.add_parser("agent:exchange-token",
        help="/api/agent.exchangeToken (POST, PUBLIC -- le jeton EST le secret)")
    sp.add_argument("--data", required=True, help="""body JSON '{"token":"<jeton>"}' """)
    sp.set_defaults(func=cmd_agent_exchange_token, _routes=["/api/agent.exchangeToken"])

    # ---- long tail générique (chemin brut, placeholders {id}/{tenantId}) ----
    for name, method, path, auth, placeholders in RAW_ROUTES:
        sp = sub.add_parser(name, help=f"{path} ({method}, générique couverture totale, auth={auth})")
        if auth == "owner":
            sp.add_argument("--workspace", help="tenant de référence pour obtenir un JWT owner")
        if placeholders:
            sp.add_argument("--id", required=True, help="substitue {" + placeholders[0] + "}")
        sp.add_argument("--param", action="append", help="query param k=v (GET)")
        sp.add_argument("--data", help="body JSON (ou @file)")
        sp.set_defaults(func=cmd_raw_generic, _path=path, _method=method, _auth=auth,
                        _placeholders=placeholders, _routes=[path])

    # ---- notifuse config <workspace> : config complète pixel ----
    sp = sub.add_parser("config", help="configuration COMPLÈTE d'un workspace, lisible (+ --json), avec PLAFONDS EFFECTIFS")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--json", action="store_true", help="sortie JSON brute au lieu du texte lisible")
    sp.add_argument("--no-queue-check", dest="no_queue_check", action="store_true",
                    help="saute le comptage des messages en file aux plafonds figés (psql, lecture seule)")
    sp.set_defaults(func=cmd_config)

    # ---- notifuse env <workspace> : exports shell pour scripts bulk ----
    sp = sub.add_parser("env", help="imprime des 'export NOTIFUSE_...' pour scripter en bulk (eval \"$(notifuse env ws)\")")
    sp.add_argument("workspace", nargs="?", default=None)
    sp.add_argument("--mint-new-key", dest="mint_new_key", action="store_true",
                    help="⚠ MUTATION réelle : émet une VRAIE nouvelle api_key (+1 membre). "
                         "Sans ce flag : lecture seule (NOTIFUSE_API_KEY existante, sinon JWT owner).")
    sp.add_argument("--api-key-prefix", dest="api_key_prefix", default="bulk",
                    help="préfixe de la nouvelle clé si --mint-new-key (défaut: bulk)")
    sp.set_defaults(func=cmd_env)

    # ---- commandes internes (coverage) ----
    sp = sub.add_parser("__routes", help="(interne) dump JSON des routes couvertes par une commande dédiée")
    sp.set_defaults(func=lambda a: print(json.dumps(sorted({r for rs in COMMAND_ROUTES.values() for r in rs}))))

    sp = sub.add_parser("__commands", help="(interne) dump JSON des noms de commandes réellement enregistrés")
    sp.set_defaults(func=lambda a: print(json.dumps(sorted(_REGISTERED_COMMANDS))))

    sp = sub.add_parser("__workspace-commands",
        help="(interne) dump JSON de WORKSPACE_COMMANDS (ce que `notifuse` user expose)")
    sp.set_defaults(func=lambda a: print(json.dumps(sorted(WORKSPACE_COMMANDS))))

    sp = sub.add_parser("__admin-only-route-markers",
        help="(interne) dump JSON de ADMIN_ONLY_ROUTE_MARKERS")
    sp.set_defaults(func=lambda a: print(json.dumps(list(ADMIN_ONLY_ROUTE_MARKERS))))

    sp = sub.add_parser("__admin-mode-only-routes",
        help="(interne) dump JSON {commande: [routes]} employées seulement en mode admin/opérateur")
    sp.set_defaults(func=lambda a: print(json.dumps({k: list(v) for k, v in ADMIN_MODE_ONLY_ROUTES.items()})))

    sp = sub.add_parser("__command-routes",
        help="(interne) dump JSON {commande: [routes]} (COMMAND_ROUTES complet)")
    sp.set_defaults(func=lambda a: print(json.dumps(COMMAND_ROUTES)))

    sp = sub.add_parser("__route-methods",
        help="(interne) dump JSON {route: [méthodes]} des routes multi-méthodes connues de la CLI")
    sp.set_defaults(func=lambda a: print(json.dumps({k: list(v) for k, v in ROUTE_METHODS.items()})))

    sp = sub.add_parser("__registre",
        help="(interne) dump JSON du registre : nom, aide, mode (admin|client), routes ; source de docs/API.md")
    sp.set_defaults(func=lambda a: print(json.dumps(_registre(sub), ensure_ascii=False)))

    # ---- fusion + auto-vérification anti-dérive (cf en-tête du fichier) ----
    for _name, _routes in EXISTING_COMMAND_ROUTES.items():
        if _name not in _REGISTERED_COMMANDS:
            die(f"BUG couverture : EXISTING_COMMAND_ROUTES référence la commande "
                f"'{_name}' qui n'est pas enregistrée dans argparse (renommée/retirée ?).")
        COMMAND_ROUTES.setdefault(_name, []).extend(_routes)
    # Les sp.set_defaults(_routes=[...]) ci-dessus posent une valeur par défaut
    # sur le NAMESPACE au parsing, pas dans COMMAND_ROUTES directement : on les
    # récupère ici en relisant les defaults de chaque sous-parser.
    for _name, _sp in sub.choices.items():
        _r = _sp.get_default("_routes")
        if _r:
            COMMAND_ROUTES.setdefault(_name, []).extend(_r)

    # escape hatch
    sp = sub.add_parser("api", help="tape n'importe quelle route (auth auto)")
    sp.add_argument("method")
    sp.add_argument("resource", help="resource.verb (ex contacts.count) ou path /api/...")
    sp.add_argument("--workspace")
    sp.add_argument("--param", action="append", help="query param k=v (GET)")
    sp.add_argument("--data", help="body JSON inline ou @file")
    sp.add_argument("--auth", choices=["auto", "hmac", "owner", "apikey", "none"],
                    help="forcer l'auth (défaut auto)")
    sp.set_defaults(func=cmd_api)

    if extra is not None:
        extra(sub)  # commandes réservées à notifuse-admin (notifuse_root.py, non distribué)
    return p


def _setup_scoped_mode(args):
    """Appelé uniquement par le point d'entrée `notifuse` (user). Résout la
    clé scopée (--key > NOTIFUSE_API_KEY du PROCESS ENV, jamais la clé admin
    éventuellement présente dans ~/credentials/.all-creds.env), bascule
    owner_jwt()/apikey_for() en mode scopé, et refuse côté client tout
    --workspace différent de celui connu pour cette clé (NOTIFUSE_WORKSPACE —
    le JWT api_key Notifuse ne porte PAS de claim workspace, cf auth_service.go
    UserClaims : {user_id, email, type}, donc pas de lecture possible dans le
    jeton — on documente ce choix plutôt que de prétendre le contraire)."""
    global _SCOPED_MODE, _SCOPED_JWT
    _SCOPED_MODE = True
    _SCOPED_JWT = getattr(args, "key", None) or os.environ.get(APIKEY_VAR)

    home_ws = os.environ.get("NOTIFUSE_WORKSPACE")
    requested_ws = getattr(args, "workspace", None)
    if home_ws and requested_ws and requested_ws != home_ws:
        die(f"refusé côté client : clé scopée pour le workspace '{home_ws}', "
            f"commande demandée sur '{requested_ws}'. Mint une clé pour ce "
            f"workspace avec `notifuse-admin keys:mint {requested_ws}`.")
    # === Patch 2026-10-04 (audit skill distribué) ===
    # Le positional `workspace` est desormais optionnel (nargs="?") sur toutes
    # les WORKSPACE_COMMANDS : un client dont la cle est scopee a UN seul
    # workspace (le cas normal, `NOTIFUSE_WORKSPACE` ecrit par install.sh) n'a
    # pas a le retaper a chaque commande. `notifuse lists:list` marche
    # desormais aussitot apres l'install, sans positional -- c'etait
    # l'exemple meme du skill AGENTS.md distribue (rc=2 avant ce correctif).
    if requested_ws in (None, "") and hasattr(args, "workspace"):
        if home_ws:
            args.workspace = home_ws
        else:
            die("workspace manquant : passe-le en argument, ou exporte "
                "NOTIFUSE_WORKSPACE (ecrit automatiquement par install.sh).")


def _masquer_secrets_dans_erreurs_argparse():
    """argparse recopie les arguments qu'il ne reconnaît pas (« unrecognized arguments:
    --key <valeur> ») : le 27/11, deux agents ASD ont ainsi versé la clé Notifuse dans leur
    transcription. Toute erreur d'analyse passe ici : la valeur suivant --key/--password/
    --token/--secret (ou après « = ») et les clés des variables d'environnement connues sont
    remplacées par ••• avant affichage. Couvre aussi les sous-parseurs (méthode de classe)."""
    secrets = set()
    argv = sys.argv[1:]
    for i, a in enumerate(argv):
        nom, egal, val = a.partition("=")
        if re.match(r"^--?(key|api-key|password|pwd|token|secret)$", nom, re.I):
            if egal and val:
                secrets.add(val)
            elif i + 1 < len(argv):
                secrets.add(argv[i + 1])
    for nom, val in os.environ.items():
        if val and len(val) >= 12 and re.search(r"(KEY|TOKEN|SECRET|PASSWORD)", nom):
            secrets.add(val)
    secrets = sorted((s for s in secrets if len(s) >= 6), key=len, reverse=True)
    origine = argparse.ArgumentParser.error
    if getattr(origine, "_masque", False):
        return

    def error(self, message):
        for s in secrets:
            message = message.replace(s, "•••")
        return origine(self, message)

    error._masque = True
    argparse.ArgumentParser.error = error


def _sous_jeton_de_service(args):
    """notifuse-admin en prod se relance sous le compte de service « opérateur bastion » (VER-283, contrat CLI §6.5) :
    `hub compte-service run` pose VERIDIAN_JETON dans le processus (jamais affiché), call_hmac l'envoie en Bearer.
    Déjà sous jeton, en staging, ou sans `hub` : rien (la signature reste jusqu'à la rotation du secret)."""
    if str(getattr(args, "cmd", "") or "").startswith("__"):
        return  # commandes internes (__routes, contrôles du MANIFEST) : aucun appel réseau, jamais de relance
    if getattr(args, "env", "prod") != "prod" or os.environ.get("VERIDIAN_JETON") or not shutil.which("hub"):
        return
    # Par l'interpréteur : le point d'entrée peut être un .py non exécutable (copie embarquée, contrôles).
    os.execvp("hub", ["hub", "compte-service", "run", "--variable", "OPERATEUR_BASTION", "--audience", "notifuse",
                      "--", sys.executable, os.path.realpath(sys.argv[0]), *sys.argv[1:]])


def main(mode="admin", extra=None):
    """mode='admin' -> notifuse-admin (superset historique, super clé).
    mode='user'    -> notifuse (scopé à un seul workspace, sa propre api_key)."""
    _masquer_secrets_dans_erreurs_argparse()
    args = build_parser(extra).parse_args()

    # Validation hors réseau (ex. `appliquer` : un fichier faux est refusé AVANT le moindre appel, jeton du Hub compris).
    if getattr(args, "valider", None):
        args.valider(args)
    if mode == "admin":
        _sous_jeton_de_service(args)
    if mode == "user":
        if args.cmd not in WORKSPACE_COMMANDS:
            die(f"commande '{args.cmd}' refusée par `notifuse` (CLI utilisateur scopé) : "
                f"admin, HMAC ou cross-workspace. Utilise `notifuse-admin {args.cmd}`.")
        _setup_scoped_mode(args)
    elif getattr(args, "workspace", None) in (None, ""):
        # Mode admin (super clé) : AUCUN fallback implicite sur NOTIFUSE_WORKSPACE
        # -- une super clé agit cross-workspace, deviner la cible serait
        # dangereux. Le positional reste donc strictement requis ici (c'est
        # le mode user, scopé a UN SEUL workspace par construction, qui
        # beneficie du fallback -- cf. _setup_scoped_mode).
        if hasattr(args, "workspace"):
            die(f"commande '{args.cmd}' : workspace requis en argument "
                f"(pas de fallback implicite en mode admin/super-clé).")

    try:
        garde_sequence(args)
        args.func(args)
    except SystemExit:
        raise
    except json.JSONDecodeError as e:
        die(f"JSON invalide en entrée : {e}")
    except KeyboardInterrupt:
        die("interrompu", code=130)
    except Exception as e:
        # Erreur LISIBLE, jamais de stacktrace Python brute (contrainte IA-first).
        die(f"{type(e).__name__}: {e}")


if __name__ == "__main__":
    main(mode="admin")

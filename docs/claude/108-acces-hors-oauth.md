# 108 — Les accès à Notifuse qui ne passent pas par l'OAuth du Hub (inventaire du 11/12/2026)

Ordre de Robert relayé par la parente le 11/12 au soir : « pourquoi on a un putain de script de merde bizarre sur notifuse
tout devrais passer par 0auth ». Cible : plus aucun accès par un script maison (super-clé HMAC, clés posées à la main,
rebonds signés) ; tout passe par l'OAuth du Hub (émetteur `https://app.veridian.site/oidc`, discovery en prod le 11/12 :
`authorization_code` + `refresh_token`, PKCE S256 ; device flow et `veridian login` : VER-282, à venir côté Hub).

Chaque ligne : le chemin, qui l'utilise (mesuré par lecture du code et `rg` sur le bastion le 11/12), son remplaçant, son état.

## Humains (connexion à la console)

| Chemin | Code | Qui | Remplaçant | État |
|---|---|---|---|---|
| Rebond HMAC : `POST /api/sso/issue-magic-link` (Hub, HMAC) puis `GET /veridian/auto-login?token=` (jeton HMAC 60 s) | `veridian_sso_handler.go`, `veridian_autologin_handler.go` | le Hub à chaque ouverture de Mail ; la CLI admin pour se fabriquer un JWT de propriétaire | OIDC du Hub, bouton unique « Se connecter », `prompt=none` | à faire (VER-275) |
| Code par mail (`user.signin` / `user.verify`) | upstream + `internal/veridian/hubsignin` | fermé (403 `connexion_par_le_hub`) pour un compte relié ; ouvert aux comptes non reliés | OIDC ; la porte locale ne reste qu'au compte non prouvé (contrat §6bis.8.0.1) | à fermer avec l'OIDC |
| `user.rootSignin` (signature HMAC de l'upstream, `SECRET_KEY`) | `user_handler.go` | `notifuse_root.py` (CLI) | aucun : à fermer (403) | à faire |

## CLI et agents

| Chemin | Qui | Remplaçant | État |
|---|---|---|---|
| Super-clé `NOTIFUSE_HUB_API_SECRET` (HMAC Hub) dans `notifuse-admin` : routes `/api/tenants/*`, `/api/veridian/admin/*`, ET fabrication d'un JWT de propriétaire par `issue-magic-link` (emprunt d'identité par script) | agents du bastion (skill `notifuse-cli`), `hub-admin/scripts/orphelins-e2e.sh`, `nomad-veridian/tests/notifuse.sh` | jeton d'accès du Hub (device flow, VER-282) accepté par l'API ; un admin plateforme du Hub garde les routes d'admin | à faire après VER-282 |
| Repli opérateur de `notifuse` (`NOTIFUSE_OPERATOR=1`) sur la super-clé | bastion | même remplaçant | à retirer avec la super-clé |
| Clés API (`workspaces.createAPIKey`, `keys:mint`), JWT longs | `all-cron/animal-services-distribution/relance-panier-abandonne.sh` (`NOTIFUSE_API_KEY`), job `tunnel-bridge` (`NOTIFUSE_API_KEY_TUNNEL`), CLI distribuée `/agent/notifuse` | humain : jeton du Hub ; machine : client OAuth du Hub (`client_credentials`), non offert aujourd'hui | à arbitrer avec le Hub |
| Mesure maison `scripts/veridian/mesure-alternance.py` (super-clé + `dig MX` côté client) | ma session, le 11/12 | `notifuse logs:alternance` (éditeur porté par `trace.editor`) | script supprimé le 11/12 |

### Inventaire commande par commande de `notifuse-admin` (11/12, `rg` sur le bastion)

Consommateurs trouvés : `~/all-cron` aucun ; `~/bin` seulement des liens vers la skill ; `~/.claude/skills` (hub-admin, crm-agences,
odh-recherche, postfix, email-marketing, notifuse-cli) ; `~/nomad-veridian` (runbook relais SMTP, lot-d-skills.tsv, coffre-liste-blanche.tsv).
« Prêt » = la route est dans `RegisterRoutes` (AdminOrHMAC accepte un JWT d'admin) ou c'est une route de personne ; rien n'est prouvé en prod.

| Commande | Route | Consommateur | Remplaçant | État |
|---|---|---|---|---|
| `magic-link` | `/api/sso/issue-magic-link` | `notifuse-admin` (emprunt) | aucun : retiré de la CLI | retiré (CLI, à déployer) |
| `owner` (JWT propriétaire, toute commande espace) | `issue-magic-link` puis `auto-login` | toutes les commandes espace de `notifuse-admin` | JWT d'app de la personne (`veridian login`, RFC 8693) | retiré (CLI, à déployer) |
| `users:by-email` | `POST /api/users/by-email` (HMAC) | hub-admin `hub-client` l.83 | JWT d'admin plateforme (route dans RegisterRoutes) | prêt, non prouvé |
| `api POST /api/tenants/provision` | `/api/tenants/provision` (HMAC) | hub-admin `hub-client` l.97 | JWT d'admin plateforme | prêt, non prouvé |
| `admin:tenants --prefix --orphans` | `/api/veridian/admin/tenants` (HMAC) | hub-admin `orphelins-e2e.sh` l.19 | JWT d'admin plateforme | prêt, non prouvé ; le script reste HMAC |
| `status`, `admin:stats`, `admin:gc-orphans` | `/api/tenants/{id}/status`, `/api/veridian/admin/*` (HMAC) | email-marketing, GC staging | JWT d'admin plateforme pour les routes RegisterRoutes ; GC staging à arbitrer | prêt pour les routes listées |
| `verify` (email-integration) | `/api/veridian/admin/email-integration.verify` (HMAC) | email-marketing `cli-workflow` | JWT d'admin plateforme | prêt, non prouvé |
| `hub:membres`, `tenants:sync-member`, `hub:organisation-version` | `/api/veridian/membres`, `/api/tenants/{id}/sync-member`, route organisation (HMAC) | hub-admin `hub-client` l.150-177, `relier-mail.py` l.22,45 | aucun pour l'instant : hors RegisterRoutes ou HMAC propre ; à basculer route par route | à faire |
| `api POST /api/hub/tenants/link --auth hmac` | `/api/hub/tenants/link` (HMAC propre, tenantlink) | hub-admin `relier-mail.py` l.42 | aucun ; sens Hub vers Mail (contrat §6.2) | dépend du Hub |
| `admin:attach-owner --transfer` | route à identifier | hub-admin `hub-client` l.102 (message d'aide) | aucun | à vérifier |
| `contacts:list`, `lists:stats`, `contacts:import` | routes espace (JWT propriétaire, obtenu par l'emprunt) | odh-recherche `vers_notifuse.py` l.120,136,254 | `notifuse` + JWT de la personne | prêt après déploiement de la CLI |
| `campaign:audit` | route espace | postfix `SKILL.md` l.123 | `notifuse` + JWT de la personne | prêt après déploiement |
| `notifuse-admin` (appels dynamiques, 2 + l. 28) | espace | crm-agences `crm_sync.py` | `notifuse` + JWT de la personne ; arguments à détailler | à détailler |
| `integrations:list`, `settings:get`, `breakdown` | routes espace | email-marketing `cli-workflow` | `notifuse` + JWT de la personne | prêt après déploiement |
| `system:settings-update` | système | nomad `runbooks/relais-smtp-operateur.md` l.11 | route admin à vérifier dans RegisterRoutes | à vérifier |

Repli local : `hubapi` tient pour administrateur plateforme un JWT qui porte `veridian_role = admin_plateforme` OU dont le `sub` figure
dans la liste locale (PLATFORM_ADMINS du Hub). **Liste locale à retirer quand le Hub aura montré le claim dans un JWT réel** (le Hub
enverra deux JWT décodés, un admin et un ordinaire, dès que VER-282 et VER-283 seront servis).

Comptes de service (contrat §6.2) : refusés en 403 `compte de service non servi par cette application` tant que le Hub ne sert pas
`client_credentials`. Ils remplaceront les routes HMAC **route par route**, dès que le Hub les servira.

## Entre apps

| Chemin | Sens | Remplaçant | État |
|---|---|---|---|
| HMAC Hub vers Notifuse (provision, `/api/hub/*`, `/api/sso/*`, organisations, admins d'espace) | Hub → Mail | jeton `client_credentials` du Hub (aud = Mail) | dépend du Hub : grant non publié |
| HMAC Notifuse vers Hub (`/api/users/by-email`, activité Mail §5.25, événements) | Mail → Hub | idem, sens inverse | dépend du Hub |
| GC des espaces de test (`all-cron/veridian-infra/notifuse-staging-gc.sh`, secret HMAC staging lu dans Nomad) | cron → Mail staging | tâche du Hub ou de Mail, sans secret sur le bastion | à arbitrer |
| MCP : JWT ES256 du Hub vérifié sur le JWKS (fiche `83`) | Hub → Mail | déjà OAuth | rien |

## Ordre de fermeture

1. Mesure maison remplacée par une commande de la CLI (aucune dépendance).
2. OIDC humain : client inscrit au Hub, bouton unique, back-channel ; puis le Hub ouvre Mail par l'OIDC et le rebond se coupe (403 vu).
3. API : jeton d'accès du Hub accepté (vérifié sur le JWKS, `aud` de l'API), CLI qui le lit ; branchée sur `veridian login` dès VER-282.
4. Super-clé retirée de la CLI et du coffre du bastion, secret HMAC tourné avec le Hub : l'ancien vu refusé (401).
5. Entre apps : dès que le Hub publie `client_credentials`, une route après l'autre.

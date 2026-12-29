# 108 — Les accès à Notifuse qui ne passent pas par l'OAuth du Hub (inventaire du 11/12/2026)

Ordre de Robert relayé par la parente le 11/12 au soir : « pourquoi on a un putain de script de merde bizarre sur notifuse
tout devrais passer par 0auth ». Cible : plus aucun accès par un script maison (super-clé HMAC, clés posées à la main,
rebonds signés) ; tout passe par l'OAuth du Hub (émetteur `https://app.veridian.site/oidc`, discovery en prod le 11/12 :
`authorization_code` + `refresh_token`, PKCE S256 ; device flow et `veridian login` : VER-282, à venir côté Hub).

Chaque ligne : le chemin, qui l'utilise (mesuré par lecture du code et `rg` sur le bastion le 11/12), son remplaçant, son état.

## Humains (connexion à la console)

| Chemin | Code | Qui | Remplaçant | État |
|---|---|---|---|---|
| Rebond HMAC : `POST /api/sso/issue-magic-link` (Hub, HMAC) puis `GET /veridian/auto-login?token=` (jeton HMAC 60 s) | `veridian_sso_handler.go`, `veridian_autologin_handler.go` | le Hub à chaque ouverture de Mail ; la CLI admin pour se fabriquer un JWT de propriétaire | OIDC du Hub, bouton unique « Se connecter », `prompt=none` (fiche 109) | **coupé le 12/12** : corps signé sans `emprunt` → 410 `rebond_coupe` (`internal/veridian/rebond`). L'emprunt (`hub open`, §6bis.8.3) entre encore, journalisé (`sso.emprunt`, puis `sso.emprunt.entree` et `emprunt.session` : qui, chez qui, session, jusqu'à quand) ; session bornée à `expire_le` en base ET dans le JWT (`CreateAutoLoginSessionUntil`, fin signée dans le lien) ; non attachée aux écritures (`emprunt_journalise` non renvoyé). Vu en prod le 12/12 : 410, 400 `emprunt_expire`, `notifuse-admin --auth owner` 410 |
| Code par mail (`user.signin` / `user.verify`) | upstream + `internal/veridian/hubsignin` | fermé (403 `connexion_par_le_hub`) pour un compte relié ; ouvert aux comptes non reliés | OIDC ; la porte locale ne reste qu'au compte non prouvé (contrat §6bis.8.0.1) | à fermer avec l'OIDC |
| `user.rootSignin` (signature HMAC de l'upstream, `SECRET_KEY`) | `user_handler.go` | `notifuse_root.py` (CLI) | aucun : à fermer (403) | à faire |

## CLI et agents

| Chemin | Qui | Remplaçant | État |
|---|---|---|---|
| Super-clé `NOTIFUSE_HUB_API_SECRET` (HMAC Hub) dans `notifuse-admin` : routes `/api/tenants/*`, `/api/veridian/admin/*`, ET fabrication d'un JWT de propriétaire par `issue-magic-link` (emprunt d'identité par script) | agents du bastion (skill `notifuse-cli`), `hub-admin/scripts/orphelins-e2e.sh`, `nomad-veridian/tests/notifuse.sh` | jeton d'accès du Hub (device flow, VER-282) accepté par l'API ; un admin plateforme du Hub garde les routes d'admin | à faire après VER-282 |
| Repli opérateur de `notifuse` (`NOTIFUSE_OPERATOR=1`) sur la super-clé | bastion | JWT du Hub de la personne | retiré dans `notifuse` (phase 1, à déployer) ; sans jeton ni clé scopée, la CLI s'arrête |
| Clés API (`workspaces.createAPIKey`, `keys:mint`), JWT longs ; `expires_in_days` (1 à 3 650, 29/12) signe une fin dans la clé, la réponse porte alors `expires_at` : à demander pour tout travail borné | `all-cron/animal-services-distribution/relance-panier-abandonne.sh` (`NOTIFUSE_API_KEY`), job `tunnel-bridge` (`NOTIFUSE_API_KEY_TUNNEL`), CLI distribuée `/agent/notifuse` | humain : jeton du Hub ; machine : client OAuth du Hub (`client_credentials`), non offert aujourd'hui | à arbitrer avec le Hub |
| Mesure maison `scripts/veridian/mesure-alternance.py` (super-clé + `dig MX` côté client) | ma session, le 11/12 | `notifuse logs:alternance` (éditeur porté par `trace.editor`) | script supprimé le 11/12 |

### Inventaire commande par commande de `notifuse-admin` (11/12, `rg` sur le bastion)

Consommateurs trouvés : `~/all-cron` aucun ; `~/bin` seulement des liens vers la skill ; `~/.claude/skills` (hub-admin, crm-agences,
odh-recherche, postfix, email-marketing, notifuse-cli) ; `~/nomad-veridian` (runbook relais SMTP, lot-d-skills.tsv, coffre-liste-blanche.tsv).
« Prêt » = la route est dans `RegisterRoutes` (AdminOrHMAC accepte un JWT d'admin) ou c'est une route de personne ; rien n'est prouvé en prod.

| Commande | Route | Consommateur | Remplaçant | État |
|---|---|---|---|---|
| `magic-link` | `/api/sso/issue-magic-link` | `notifuse-admin` (emprunt) | `hub open` (emprunt journalisé, borné) | **retiré le 12/12** dans les deux CLI (phase 2 appliquée), et 410 côté serveur |
| `owner` (JWT propriétaire, toute commande espace) | `issue-magic-link` puis `auto-login` | toutes les commandes espace de `notifuse-admin` | JWT d'app de la personne (`veridian login`, RFC 8693) | `notifuse` : jeton du Hub seul (phase 1). `notifuse-admin` : jeton du Hub prioritaire, emprunt gardé tant que le Hub ne sert pas RFC 8693 |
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

### Retrait en deux temps (état au 11/12)

- **Le jeton du Hub est accepté au niveau du mux** (fiche 110) : un JWT d'app ES256 est traduit en jeton natif avant tout routage, donc
  toutes les routes upstream (contacts, broadcasts, templates, analytics…) l'acceptent, pas seulement les routes Veridian. Les routes
  HMAC-seules (hors `RegisterRoutes`, ex. `/api/veridian/membres`) restent à basculer route par route.

- **Phase 1 (à déployer)** : `notifuse` (CLI utilisateur, distribuée) n'a plus ni repli opérateur, ni emprunt `issue-magic-link`, ni
  super-clé. Son chemin d'accès est le jeton du Hub (`credentials.json` de `veridian login`, ou `VERIDIAN_HUB_TOKEN`), échangé en RFC 8693
  avec `audience=notifuse`. Sans jeton ni clé scopée : arrêt net, prouvé par `tests/test_hub_token.py` (14 tests, dont le refus).
  `notifuse-admin` : le jeton du Hub passe en premier s'il existe ; sans jeton, son chemin historique reste (HMAC + emprunt), car le Hub
  ne sert pas encore l'échange (VER-282) et retirer maintenant couperait les commandes réservées au propriétaire.
- **Phase 2 (appliquée le 12/12, emprunt seulement)** : `owner_login_url` retiré, `--auth owner` = jeton du Hub ou arrêt net (code 2), `magic-link` refusé. La super-clé HMAC des routes d'administration RESTE jusqu'à `client_credentials` (VER-283). Ancien texte : Patch prêt :
  `scripts/veridian/cli108/patch_retrait_admin.py`, ses tests `test_patch_retrait_admin.py`. Condition : le Hub sert l'échange en prod, et une
  commande admin passe en vrai avec son jeton (preuve à joindre ici). Les routes HMAC hors `RegisterRoutes` n'acceptent pas encore le Bearer :
  elles seront basculées route par route avant ce retrait.
- **Clés API** : non mesurées. Aucune route admin ne les liste par espace (`workspaces.listAPIKeys` existe pour un propriétaire, donc
  à interroger espace par espace avec un jeton de propriétaire, pas en masse). Une clé est une ligne `users` de type `api_key` ; son créateur
  n'est pas stocké (seul le workspace et le préfixe d'email l'indiquent). Aucun identifiant de lecture de la base Notifuse de prod n'est
  présent dans `~/credentials` sous un nom reconnu : pas de mesure directe.
- **Liste locale d'admins plateforme** : repli de `hubapi`, à retirer quand le Hub aura montré le claim dans un JWT réel (deux JWT décodés).

Comptes de service (contrat §6.2) : refusés en 403 `compte de service non servi par cette application` tant que le Hub ne sert pas
`client_credentials`. Ils remplaceront les routes HMAC **route par route**, dès que le Hub les servira.

## Entre apps

| Chemin | Sens | Remplaçant | État |
|---|---|---|---|
| HMAC Hub vers Notifuse (provision, `/api/hub/*`, `/api/sso/*`, organisations, admins d'espace) | Hub → Mail | jeton `client_credentials` du Hub (aud = Mail) | dépend du Hub : grant non publié |
| HMAC Notifuse vers Hub (`/api/users/by-email`, activité Mail §5.25, événements) | Mail → Hub | idem, sens inverse | dépend du Hub |
| GC des espaces de test (`all-cron/veridian-infra/notifuse-staging-gc.sh`, secret HMAC staging lu dans Nomad) | cron → Mail staging | tâche du Hub ou de Mail, sans secret sur le bastion | à arbitrer |
| MCP : JWT ES256 du Hub vérifié sur le JWKS (fiche `83`) | Hub → Mail | déjà OAuth | rien |

Depuis la coupure, `notifuse-admin owner` et les scripts `scripts/e2e/*.py` (console_espace, csp-parcours-prod, role-admin,
membres-au-hub, retrait-boite, personne-du-hub), qui se fabriquaient un JWT par `issue-magic-link`, reçoivent 410 : c'est voulu.
Leur remplaçant est le jeton du Hub (`token-exchange` servi par le Hub depuis le 12/12) ou un vrai navigateur par l'OIDC.

## Compte de service et rotation du secret (12/12, VER-283)

- **Compte de service « opérateur bastion »** (`hub compte-service run --variable OPERATEUR_BASTION --audience notifuse`) :
  routes d'administration seulement (AdminOrHMAC, `/api/hub/*`, `/api/veridian/membres`), jamais les données d'un espace (403) ;
  l'écriture inclut la lecture ; journal `hubapi: compte de service compte=… jti=… route=…`. `notifuse-admin` en prod se relance seul
  sous ce compte. `issue-magic-link` n'accepte plus que la signature du Hub (un JWT y forgeait un emprunt).
- **Rotation du secret Hub ↔ Mail** : a (neuf généré en mémoire, écrit dans les deux Variables, empreintes égales), b (Hub signe au
  neuf), c (Mail : `HUB_API_SECRET_COURANT` au chemin de la tâche, préféré par `config.veridianHubAPISecret`), ancien vu en 401 le
  12/12 à 11:22. d (retrait de `_SECOND`, super-clé hors de `~/credentials`) : au Hub.
- **E2E prod et monitoring synthétique sans secret HMAC (13/12)** : compte de service plateforme « e2e prod de Mail »
  (`4a02acbc…`, secrets GitHub `NOTIFUSE_E2E_PROD_CLIENT_ID/_SECRET`, coffre `NOTIFUSE_E2E_PROD_CLIENT_*`) ;
  `tests/e2e-veridian/hub-signature.ts` passe en mode jeton dès que `NOTIFUSE_E2E_CLIENT_ID/_SECRET` sont posés (client_credentials
  → échange RFC 8693 `audience=notifuse` → JWT 15 min en cache, User-Agent nommé, Cloudflare refuse les anonymes). Les surcharges
  adverses (`secret`, `timestamp`, `v1`) signent toujours en HMAC. `prod-safe.spec.ts` prouve admin 200, données 403, jeton
  altéré 401. `NOTIFUSE_HUB_API_SECRET_PROD` retiré de GitHub le 13/12 après l'e2e prod vert sur ce chemin (run 49171388511,
  26 tests). En prod, Playwright ne charge que les specs @prod-safe (`prod-safe-fichiers.ts`) ; collecte contrôlée au pre-push.
- **Staging sans secret HMAC (14/12)** : compte « e2e staging de Mail » (`11357ec7…`) du Hub de STAGING (iss et JWKS de
  staging, `HUB_OAUTH_TOKEN_URL`), secrets GitHub `NOTIFUSE_E2E_STAGING_CLIENT_*`. Suite Playwright, e2e console, nettoyage
  post-déploiement et `scripts/e2e/hub_session.py` au jeton (`scripts/e2e/jeton_service.py`, réessai Sablier : le Hub et le
  Mail de staging dorment, premier appel en 307). `sso-issue-magic-link.spec.ts` se saute sans le vrai secret (route à
  signature du Hub seule : tests Go et e2e du Hub ; refus d'un jeton prouvé dans prod-safe). Le nettoyage signait en v1,
  refusée depuis le 29/11 : 401 muets pendant deux semaines, il rougit maintenant sur tout code autre que 200.
  `NOTIFUSE_HUB_API_SECRET_STAGING` retiré de GitHub le 14/12 après l'e2e staging vert sur ce chemin (run 49197846578) :
  plus aucun secret HMAC du Hub dans GitHub. La bascule a fait sortir trois défauts, corrigés : l'alias
  `/api/veridian/workspaces/{id}/attach-member` manquait aux `adminPrefixes` du mux (403 au jeton ; test qui lit les sources :
  toute route AdminOrHMAC échappe au mux), le rate-limit n'exemptait que l'HMAC (429 au jeton ; `PlatformService`, fiche 44),
  le wipe rendait 500 sur un préfixe trop court (400 désormais).
  Le gabarit prod ne pose plus `HUB_API_SECRET` (adeff5f58, 14/12) : seul `HUB_API_SECRET_COURANT` porte le secret du Hub,
  `/api/veridian/mode` reste `veridian-managed`.
- **15/12, l'ancien secret n'existe plus nulle part** (empreinte 5112da7e, le vivant est 2b52b9ef). L'import « clés seulement
  sur mail » du 14/12 l'avait remis dans `~/credentials/.all-creds.env` ; il est retiré du coffre, de la liste
  `all-cron/security/creds-mail-cles.txt` (sinon il revenait, 9a48269), de la station mail et de `nomad/jobs/notifuse`
  (jeu `notifuse` ajouté à `nomad-v`, 97413344 : `nomad-v acl mint var-notifuse`). Le `doctor` de la CLI éprouve désormais
  le compte de service (prod) ou la Variable (staging) au lieu de la présence de la clé, qui le rendait faussement vert.
  Le détecteur `security/racines-en-clair` ne voit pas ce genre de clé (il ne suit que les racines).
- **Piège payé** : choisir le secret dans le gabarit Nomad avec des variables imbriquées l'a rendu VIDE en prod (d4f68c3d2, annulé
  par l'e2e prod). Le choix vit dans le code ; le gabarit ne pose que des clés, motif simple.

## Ordre de fermeture

1. Mesure maison remplacée par une commande de la CLI (aucune dépendance).
2. OIDC humain : client inscrit au Hub, bouton unique, back-channel ; puis le Hub ouvre Mail par l'OIDC et le rebond se coupe (403 vu).
3. API : jeton d'accès du Hub accepté (vérifié sur le JWKS, `aud` de l'API), CLI qui le lit ; branchée sur `veridian login` dès VER-282.
4. Super-clé retirée de la CLI et du coffre du bastion, secret HMAC tourné avec le Hub : l'ancien vu refusé (401).
5. Entre apps : dès que le Hub publie `client_credentials`, une route après l'autre.

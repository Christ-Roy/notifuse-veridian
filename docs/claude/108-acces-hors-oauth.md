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

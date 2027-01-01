# 110 — Le jeton d'app du Hub accepté au niveau du mux (contrat CLI, 11/12/2026)

Contrat : `veridian-hub/docs/CONTRAT-CLI.md` (figé le 11/12). Code : `internal/veridian/hubapi/` (garde), vérificateur partagé
`internal/veridian/mcp` (`VerifyApp`, `NewHubVerifier`), branchement `internal/app/veridian_wiring.go` (`veridianWrapHandler`).

## Ce que fait Mail

- **Où** : le garde `hubapi.Gate.Mux` enveloppe TOUT le routage, au niveau du mux, comme wrapper le plus externe (après le
  journal d'accès, donc le journal voit le jeton natif). Il ne touche qu'aux chemins `/api/*`, hors `/api/mcp` (porte MCP,
  son propre vérificateur) et hors routes d'administration.
- **Un Bearer ES256 valide** (contrat §1, §4, §5) : signature (JWKS), `iss`, `aud` = `notifuse`, `exp` (+60 s), sujet
  `veridian_sujet = personne`, email prouvé, portée `apps:lecture:notifuse` (lecture) ou `apps:ecriture:notifuse` (écriture).
- **Puis** : utilisateur retrouvé par `hub_user_id`, session courte ouverte (`user_sessions`), et **en-tête `Authorization`
  remplacé** par le jeton natif de Mail pour cette session (`AuthService.GenerateUserAuthToken`, le même mécanisme que le
  rejeu du serveur MCP). Les routes, upstream compris, appliquent alors leurs droits réels sans être touchées. Session fermée
  à la fin de la requête.
- **Refus** : 401 (jeton invalide, sujet inconnu, email non prouvé, utilisateur inconnu) ou 403 (portée, compte de service).
  Un refus est dit au garde, jamais repassé à l'authentification de l'application.
- **Sans Bearer ES256** (HS256 de l'app, `alg none`, rien) : requête inchangée. Un HS256 ne devient jamais une identité du Hub.
- **Routes admin** (`/api/veridian/admin/*`, `/api/tenants/*`, `/api/users/by-email`, `/api/sso/issue-magic-link`) : ne passent pas
  par le mux ; elles gardent `AdminOrHMAC` (signature HMAC, ou JWT d'un administrateur plateforme).

## Admin plateforme

Un JWT est administrateur plateforme s'il porte `veridian_role = admin_plateforme` **ou** si son `sub` figure dans la liste
locale (PLATFORM_ADMINS du Hub, `VERIDIAN_PLATFORM_ADMIN_HUB_USER_IDS`). **Liste locale à retirer quand le Hub aura montré le claim
dans un JWT réel** (deux JWT décodés, un admin et un ordinaire, dès que VER-282 et VER-283 seront servis). Un compte ordinaire sans
claim ni liste reste refusé sur les routes admin (test).

## Preuves

- Unitaires (`hubapi_test.go`) : jeton valide remplacé et session fermée ; refus (signature, aud, exp, sujet, email, portée, sub
  inconnu) ; tolérance 60 s ; HS256 et `alg none` non réécrits ; MCP et hors `/api/` non gardés ; admin (claim, liste, ordinaire).
- Bout en bout (`e2e_test.go`) : le VRAI `ContactHandler` upstream (`contacts.list`, son `RequireAuth` d'origine) derrière le garde,
  service de contacts mocké. Un JWT valide atteint la route avec l'utilisateur local ; les JWT refusés n'y arrivent jamais.
  Rouge : sans le garde dans la chaîne, la même requête échoue à l'authentification upstream.

## Limites et questions au Hub

- Le Hub ne sert pas encore l'échange RFC 8693 en prod (VER-282) : aucun JWT réel ne traverse encore ce chemin.
- Question au Hub : le claim `veridian_role` figure-t-il dans les JWT d'app émis (deux JWT décodés, un admin, un ordinaire) ?
- Comptes de service : refusés 403 tant que le Hub ne sert pas `client_credentials` (contrat §6.2).

## Une porte qui vérifie son propre jeton échappe au mux (01/01/2027)

Un jeton signé pour l'adresse d'une route (`aud` = son URL) n'est jamais pour `notifuse` : le mux le refusait avant que la route ne
le lise. Du 11/12 au 01/01, toutes les actions demandées par le CRM et Prospection ont pris 401 « jeton du Hub refusé ».
- **Règle** : une telle porte s'inscrit dans `ownGatePrefixes` (`/api/mcp`, `/api/veridian/actions/`), jamais dans `adminPrefixes`,
  qui exempte aussi du rate-limit (`PlatformService`).
- **Gardes** : `TestToutePorteAvecSaPropreAudienceEchappeAuMux` lit les audiences dans les sources ; `actions/chaine_test.go` joue
  l'action à travers le mux, comme en production. Une route à jeton se teste derrière le garde, jamais sur un mux nu.

# Identité : le Hub est la source des utilisateurs (Robert, 06/11/2026)

Un utilisateur ne se crée, ne se modifie et ne se supprime qu'au Hub. Ici, `users` est une copie
alimentée par le Hub, jointe par `users.hub_user_id` = `hub_app.users.supabase_user_id` (UUID v4,
jamais `users.id`). Contrat : `veridian-hub/docs/CONTRAT-HUB.md` §3.7 et §6bis.8.

## Règles de `POST /api/sso/issue-magic-link`

1. `hub_user_id` d'abord (l'email local peut différer de celui du Hub), email ensuite.
2. Compte trouvé par email déjà lié à un AUTRE `hub_user_id` : 400 `hub_user_id_mismatch`, aucun
   lien (`ErrHubUserIDConflict`). Le Hub lit ce 400 comme un échec, pas comme `user_not_in_app`.
3. Compte sans lien : le repli par email connecte, mais `hub_user_id` n'est écrit que si le body
   porte `email_proven: true`. Le Hub l'envoie depuis `hub:v0.5.45` (06/11, 22:30 UTC).
3bis. `email_proven` est envoyé par le Hub (v0.5.45, CONTRAT-HUB §3.8) sur issue-magic-link ET provision.
   `provision` : owner créé par l'appel = lié d'office ; compte existant trouvé par email = lié seulement
   si `email_proven`. Sans le champ l'appel réussit quand même (auto_login_url compris), sans lien.
4. La session se retrouve par l'email LOCAL du compte, pas celui du body.

## Lien auto-login (`/veridian/auto-login`)

Usage unique : `ConsumeOnce` sur `veridian_idempotency_keys` (clé = sha256 de la partie signée).
Un même `$n` SQL ne doit jamais servir à deux colonnes de types différents (key VARCHAR,
request_hash CHAR) : Postgres refuse, sqlmock ne le voit pas (E2E staging rouge le 06/11).
Arrivée directe dans `/console/workspace/<id>`, jamais sur « Select workspace ».

## Schéma

Index unique partiel `idx_users_hub_user_id_unique` (V70), aussi dans
`internal/database/schema/system_tables.go` pour les installations neuves.

## Routes d'identité du Hub (CONTRAT-HUB §3.8, 07/11/2026)

Module `internal/veridian/hubusers/`, sous HMAC Hub (sans signature valide : 401), câblé par
`internal/app/veridian_mod_hubusers.go`. CLI : `hub:users`, `hub:users-sync`.
- `GET /api/hub/users` : `{users:[{hub_user_id,email,name}]}`, humains seulement (`type='user'`),
  `hub_user_id` null pour un compte non relié, `users.id` jamais exposé. Alimente `hub reconcile`.
- `POST /api/hub/users/sync` `{hub_user_id,name?,email?,deleted?}` : compte retrouvé par `hub_user_id`
  SEUL (jamais par email), seuls les champs présents sont appliqués. 404 `user_not_in_app`, 409
  `email_conflict`, 400 si uuid ou email invalide.
- `deleted:true` : sessions coupées (`user_sessions`) et `users.hub_deleted_at` posé (V71) ; aucune
  donnée supprimée. `issue-magic-link` ne délivre plus de lien à ce compte (`user_not_in_app`).
  Limite connue : l'écran natif de connexion par code email reste ouvert, §3.8 interdit les écrans natifs.

## Appartenance : `GET /api/veridian/membres` (24/11/2026, INTEGRATIONS-NATIVES §2.7)

Lecture signée par le Hub pour `hub reconcile --appartenance` (`hubusers/members.go`, CLI `hub:membres` et `members:list`) :
`{members:[{workspace_id,hub_tenant_id,hub_user_id,email,role}]}`, rien d'autre. Humains seulement (les clés API sont exclues),
espaces vivants seulement (`veridian_plan.deleted_at` nul). `hub_tenant_id` null = espace que le Hub n'a pas relié ; `hub_user_id`
null = compte non relié. Un compte supprimé au Hub mais encore membre SORT : c'est un écart à voir. Un membre gelé (V47) est
encore membre. `?workspace_id=` inconnu ou supprimé = 404 `workspace_not_found`, jamais une liste vide.
CLI opérateur : `members:list` lit par cette route (avant, il provisionnait et 18 espaces sur 24 étaient illisibles) ; obtenir un
jeton owner vérifie d'abord que l'espace existe (`/api/tenants/{id}/status`), car la provision le créait.

## Connexion automatique par rebond (CONTRAT-HUB §6bis.8.0, 07/11/2026)

Console (`console/src/lib/veridian_auto_bounce.ts`, branché dans `RootLayout`) : une visite SANS session
sur une page protégée, en navigation complète et hors iframe, repart vers
`<hub>/api/auth/bounce/prepare?next=<page demandée>&auto=1`. Deux repères locaux (cookies de l'hôte de
l'app, jamais sur `.veridian.site`) : `veridian-auto-bounce` (5 min, un seul essai, au retour on montre la
connexion) et `veridian-logout` (posé par la page de déconnexion, plus aucun rebond silencieux). Les deux
sont levés par `/veridian/auto-login` (connexion réussie). Le bouton « Continuer avec mon compte Veridian »
de la page de connexion rappelle le rebond sans `auto`.
- `issue-magic-link` accepte `next` : suivi seulement s'il est sur l'origine de l'app
  (`domain.ConsoleNextPath`), ajouté au lien en `&next=<chemin>`. `/veridian/auto-login` le revalide
  (chemin `/console...` seul, jamais `/console/signin|logout|setup`) avant de rediriger, sinon workspace du lien.
- `POST /api/hub/users/sync` `revoke_sessions:true` : coupe les sessions du compte sans le toucher
  (`updated:true` s'il y en avait).

## Tests qui tiennent §6bis.8.0 en CI (vus échouer par mutation)
| Point du contrat | Test |
|---|---|
| Visite sans session -> `prepare?next=<page encodée>&auto=1`, un seul essai | `console/src/layouts/RootLayout.veridian_bounce.test.tsx`, `console/src/lib/veridian_auto_bounce.test.ts` |
| Route d'API sans session -> 401, jamais de rebond | `internal/http/middleware/auth_test.go` (401 sans jeton / jeton invalide) |
| Après `/console/logout` : connexion, jamais de retour vers le Hub | `console/src/pages/LogoutPage.veridian_bounce.test.tsx` + cas « déconnexion explicite » du RootLayout |
| Cookie d'essai présent au retour : connexion, pas de second départ | `RootLayout.veridian_bounce.test.tsx` (« au retour du Hub sans session ») |
| Iframe : jamais de rebond (POST : le rebond n'existe que dans la SPA en navigation GET, le Hub répond 204 hors navigation) | `RootLayout.veridian_bounce.test.tsx` (« dans une iframe »), `veridian_auto_bounce.test.ts` |
| `issue-magic-link` avec `next` d'une autre origine : ignoré | `internal/domain/veridian_test.go` `TestConsoleNextPath`, `internal/service` `TestIssueMagicLinkForHub_NextOnlyOnAppOrigin`, `internal/http` `TestVeridianAutoLogin_Next` |
| `revoke_sessions` : jeton déjà en `localStorage` -> 401 | `internal/veridian/hubusers` `TestSync_RevokeSessions_CoupeSansToucherAuCompte` + `TestSQLStore_RevokeSessions_NeTouchePasLeCompte` (suppression des `user_sessions`) et `internal/service/auth_service_test.go` (session absente -> `ErrSessionExpired`, donc 401 à la requête suivante) |

## Connexion par le Hub seul (CONTRAT-HUB §6bis.8.0.1, 29/11/2026)
- `internal/veridian/hubsignin` : `POST /api/user.signin` et `/api/user.verify` répondent 403 `connexion_par_le_hub` à un compte
  relié, avant le handler d'origine (aucun code lu ni envoyé). Non relié : inchangé. Base illisible : 503. `VERIDIAN_HUB_ONLY_SIGNIN=off`.
- `POST /api/hub/users/local-access {email, enabled, reason}` (HMAC, CLI `hub:users-local-access`) : ferme ou rouvre un compte
  NON relié, trouvé par adresse (relié : 409, passer par sync). Fermer = sessions coupées + `hub_deleted_at`, rien d'effacé ; motif
  obligatoire, une ligne d'audit `audit=acces_local` par appel.
- Pas de rebond silencieux maison : Robert a décidé le 29/11 que le Hub devient fournisseur OIDC (`prompt=none` avec go-oidc, après
  Analytics) ; la page finira avec un seul bouton « Se connecter ».

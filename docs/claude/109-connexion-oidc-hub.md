# 109 — Connexion par le Hub, OIDC (VER-275, 11/12/2026)

Ordre de Robert (11/12) : tout accès humain à Mail passe par l'OIDC du Hub, plus de rebond HMAC. Fiche 108, ligne « Humains ».

## Code
- `internal/veridian/huboidc/` : client OIDC (code + PKCE S256, state et nonce, cookie d'état scellé par HMAC, id_token ES256
  vérifié sur le JWKS du Hub, logout token back-channel). Contrat du fournisseur : `veridian-hub/docs/OIDC-FOURNISSEUR.md`.
- Câblage : `internal/app/veridian_mod_huboidc.go` (import vide), `Host.UserService()` dans `veridian_wiring.go`.
- Routes (hors `/api/*`) : `GET /veridian/oidc/start` (`?prompt=none`, `?next=` chemin console, `?login_hint=`),
  `GET /veridian/oidc/callback`, `POST /veridian/oidc/backchannel-logout`.
- Utilisateur : retrouvé par `sub` = `hub_user_id` (fiche 89). Sans lien : relié seulement si le Hub atteste l'adresse
  (`email_verified`) et que le compte n'est relié à personne. Jamais de création. `veridian_orgs` n'est pas lu à la
  connexion : une organisation sans `role` (simple membre, Hub ab211c7) passe sans erreur ni rôle déduit
  (`TestCallbackTolereUneOrganisationSansRole`) ; les rôles d'espace viennent du Hub par sa poussée (fiches 88, 95).
- Session : `UserService.CreateAutoLoginSession` (même chemin que le rebond), jeton posé dans `localStorage`, puis `/console?rebond=1`.

## Inactif tant que
`VERIDIAN_OIDC_CLIENT_ID` et `VERIDIAN_OIDC_CLIENT_SECRET` sont absents. Variables lues depuis le chemin Nomad
`nomad/jobs/notifuse/stack/notifuse` (`deploy/notifuse.nomad.hcl`). Le staging n'a pas d'émetteur : inactif.

## Console
Bouton unique (`veridian_oauth_buttons.tsx`). Rebond silencieux (`silentSigninUrl`) : `prompt=none`. Un `login_required`
pose le repère `veridian-auto-bounce` et ramène à `/console/signin` : pas de boucle.

## Se déconnecter (28/12/2026)
**Constat, vrai navigateur, préproduction** : le menu appelait `signout()` en direct, sans poser `veridian-logout`. Mail repartait en `prompt=none`,
la session du Hub était ouverte, et la personne était reconnectée aussitôt. « Se déconnecter » ne déconnectait donc personne.
- Un seul chemin : `/console/logout` (`LogoutPage`). Il ferme la session de Mail, pose le repère, puis soumet un vrai formulaire
  (`lib/veridian_deconnexion.ts`) à `POST /veridian/oidc/logout` (`huboidc/logout.go`), qui envoie à la fin de session du Hub et revient sur
  `/console/signin`. Le Hub prévient les autres apps. **Jamais `signout()` depuis un bouton** (gardé par `veridian_deconnexion.test.ts`).
- `id_token` : gardé à la connexion en cookies `veridian_oidc_indice.0` à `.2` (HttpOnly, Secure, SameSite=Strict, chemin `/veridian/oidc`), en
  morceaux car un compte de nombreuses organisations dépasse 4 Ko, avec l'empreinte du jeton de session. Il n'est rendu au Hub que pour la session
  qui l'a créé.
- Sans lui (session d'avant, emprunt, autre compte, plus de 9 Ko) : l'écran de confirmation du Hub, jamais une erreur. Hub muet : page de connexion.
- Un autre site ne déconnecte personne : POST seul, `Sec-Fetch-Site` ou `Origin` de Mail exigé.
- CSP : `form-action` admet l'origine de `VERIDIAN_OIDC_ISSUER` (Chrome applique la directive à la redirection vers le Hub).
- Épreuve réelle : `python3 scripts/e2e/deconnexion.py` (compte jetable, préproduction). Vue rouge sur la version d'avant.

## Épreuves
- Tests colocalisés (`oidc_test.go`, `handlers_test.go`, `wire_test.go`). Mutation du contrôle de nonce : rouge, puis vert.
- Vitest console : bouton unique, rebond prompt=none.
- Prod : parcours navigateur réel (interactif et `prompt=none`), à consigner après déploiement.

## À faire ensuite
Fermer `issue-magic-link` et `auto-login` pour les humains, une fois le Hub bascule sur `/veridian/oidc/start`.

## Quand la connexion n'aboutit pas (02/01/2027)

Du 11/12/2026 au 02/01/2027, toute personne dont le compte Mail n'était pas encore relié recevait une erreur : la recherche par adresse comparait un UUID à
une chaîne vide. Les essais employaient un faux magasin ; `comptes_pg_test.go` joue maintenant les requêtes et le rattachement sur une vraie base.

Le rattachement par adresse : seulement si le Hub atteste l'adresse ET si le compte n'a aucun lien. Jamais un lien remplacé. Deux comptes à la casse près,
compte supprimé, compte d'une autre personne : refus dit en clair, rien n'est écrit. Connexions simultanées : un seul lien, la même personne entre. Le lien posé par un autre onglet entre nos deux lectures est le nôtre (02/01/2027 ; `TestResolve_VraieBase_CroisementExact` suspend la première connexion au point exact : 20 rouges sur 20 avant, 20 verts après, une autre personne toujours refusée).

Chaque échec écrit une ligne `event=connexion_hub_echec` (`refus.go`) : `raison` (`panne`, `sans_compte`, `non_prouvee`, `supprime`, `autre_personne`,
`ambigu`), `espaces` gênés, `hub_user_id`. Jamais une adresse. `all-cron/notifuse/connexions-hub` la lit toutes les dix minutes et alerte.

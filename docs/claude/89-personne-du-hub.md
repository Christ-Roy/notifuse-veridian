# Une personne du Hub est son `hub_user_id`, jamais son adresse (25/11/2026, CONTRAT-HUB §5.19.7)

**Pourquoi** : le Hub sait changer l'adresse principale de quelqu'un, et une adresse se recycle. Mail cherchait par l'adresse : un retiré gardait
l'accès, ou le geste touchait celui qui avait repris l'adresse. Le Hub avait donc interdit le changement d'adresse à qui a Mail (`APPS_PAR_ADRESSE`).

## La règle
- `hub_user_id` (UUID de 36 caractères) obligatoire : absent ou mal formé = 400 `invalid_payload` (`internal/http/veridian_hub_person.go`).
- Un seul résolveur, `internal/service/veridian_hub_member.go`. `hubMember` : par l'identifiant SEUL. L'adresse du corps (`email`, anciens noms
  `user_email` et `hub_user_email` acceptés) ne sert qu'à CRÉER une copie ; le compte trouvé garde la sienne, et c'est elle qui part dans les
  réponses, les liens de connexion et les événements (avec `hub_user_id`). Elle ne change que par `POST /api/hub/users/sync` (409 `email_conflict`).

| Route | Personne inconnue | Adresse portée par un autre compte |
|---|---|---|
| `remove-member` | 200 `removed:false`, rien n'est touché | ignorée |
| `restore-member`, `freeze-member`, `unfreeze-member` | 404 `user_not_in_app`, jamais de création | ignorée |
| `sync-member`, `attach-member` | copie créée ET reliée | relié ailleurs : 409 `hub_user_conflict` ; sans lien : relié si `email_proven`, sinon 409 |
| `transfer-owner` (`owner_hub_user_id`) | 404 ; pas membre : 409 `not_a_member` | ignorée |
| `provision` (`owner_hub_user_id`, sinon `metadata.hub_user_id`) | propriétaire créé et relié | relié ailleurs : 409 ; rejeu : même personne = 200 quelle que soit l'adresse, autre personne = 409 `owner_mismatch` |
| `by-email?hub_user_id=` | `found:false` | l'adresse n'est lue que sans `hub_user_id` |
| `workspaces.generateMagicLink` (clé d'espace gérée par le Hub) | 404 ; pas membre de CET espace : 404 | ignorée ; l'adresse seule : 400 pour un compte relié, admise pour un membre SANS lien (canari, opérateur) |

`organisations/sync` : adhésion testée par `hub_user_id`, `email_proven` de chaque membre transmis tel quel à `sync-member` ; `membres_refuses` (nombre)
est lu et montré par le Hub : garder ce nom.

`attach-owner` exige `hub_user_id` depuis le 26/11 (VER-255 ; le Hub l'envoie depuis sa version 3840079) : sans lui, 400 `invalid_payload`. Plus aucun geste du Hub ne désigne une personne par son adresse seule.

## Comptes d'avant, sans lien
Un compte sans `hub_user_id` n'est plus atteint par un geste du Hub tant qu'il n'est pas relié : par `issue-magic-link`, `sync-member`, `attach-member`
ou `provision` avec `email_proven`. `users/sync` ne relie pas (il cherche par l'identifiant seul). Compter, sans nommer : `notifuse-admin hub:users`
(`hub_user_id` null). 25/11 : 10 sur 30, dont 7 membres d'un espace vivant.
**Course du 24/12** : le Hub a poussé `users/sync` (nom) dans la même seconde que l'`organisations/sync` qui reliait la
personne (`sync-member`, `updated_at` 19:03:54.636). Le `users/sync` est arrivé avant le lien : 404 `user_not_in_app`,
tenu pour définitif par le Hub, nom jamais écrit. Mail suit le contrat (jamais par l'adresse) ; le correctif est au Hub :
relier d'abord (organisations/sync), puis pousser l'identité, ou rejouer un `not_in_app` après une synchronisation
d'organisation. Mesure du 24/12 : 30 comptes vivants, 23 reliés (aucun à un autre identifiant), 2 connus du Hub sans lien.

## Épreuves
`veridian_hub_member_test.go` : adresse changée puis reprise par un compte neuf, chaque geste ; vu échouer avec la recherche par adresse (remove,
restore, freeze, unfreeze), avec la fusion admise, avec le lien de connexion sur l'adresse reçue, avec le rejeu de provision par l'adresse.
`python3 scripts/e2e/personne-du-hub.py` (staging ; `--prod --ws <espace à nous>`) : 0 prouvé, 1 défaut, 2 non abouti.

## Provision (26/11/2026)
`POST /api/tenants/provision` sans `owner_hub_user_id` ni `metadata.hub_user_id` (uuid) : 400 `invalid_payload`, rien n'est créé. Accord du Hub (56784ad).

## Rebond sans espace demandé (25/11/2026)
Une personne de plusieurs espaces arrive sur `/console?rebond=1` : le dernier espace ouvert dans ce navigateur s'il est encore à elle, sinon le choix.
Avant, le lien ouvrait l'espace dont le RÔLE avait changé en dernier : ajoutée chez un client, elle y atterrissait. Mesures : `scripts/e2e/console_espace.py`.

## Réinscription après une suppression (02/01/2027)
Supprimée au Hub puis réinscrite avec la même adresse, une personne restait dehors : l'ancienne fiche (`hub_deleted_at`) gardait l'adresse, l'ouverture de son
espace neuf répondait 409. Désormais, si le Hub atteste l'adresse, l'ancienne fiche la rend (`hubusers.FreeDeletedAddress`, adresse en
`@compte-supprime.invalid`) et garde tout le reste : identité, espaces, délai de purge. La personne reçoit une fiche neuve, jamais ses anciens espaces
(règle de la parente, 01/01/2027). Un compte vivant, un compte local jamais relié ou une adresse non attestée : 409, comme avant. `attach-owner`, geste
d'opérateur sans attestation, ne rend jamais une adresse.

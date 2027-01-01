# 134 : relances retenues quand la boîte des réponses est illisible

**Date** : 01/01/2027 · **Éteint par défaut** : `VERIDIAN_RETENUE_ILLISIBLE=on` l'allume (le propriétaire du produit n'a pas encore tranché).

## Pourquoi

Mail ne fait écrire plus personne qui a répondu : il lit la boîte où arrivent les réponses. Si le serveur refuse le mot de passe
de lecture, une réponse reste inconnue et la relance part. Cas réels : 14 relances du 14/11 au 28/12 chez un client, 51 relances retenues à la
main le 01/01/2027 chez un autre. Sans garde, la règle de changement d'adresse (`veridian_pool_failover.go`) aurait fait partir ces relances
depuis une autre boîte après 7 jours de silence.

## La règle

Une RELANCE (ni premier contact, ni mail de service, ni mail écrit à la main) est retenue si la boîte où arrivent les réponses au PREMIER
mail de cette personne dans cette séquence **attend son rattrapage**, sauf pendant la première heure d'un refus encore en cours. Un mot de
passe tout juste changé (« checking ») retient donc aussi : les réponses arrivées pendant le refus n'ont pas encore été lues.

Retenir = reporter (`veridianDeferEntry`, raison `reply_box_unreadable`), sans essai usé, sans changement d'étape, et AVANT le choix de
l'expéditeur de repli (Pre, avant Select) : aucun changement d'adresse pendant la retenue.

## L'attente de rattrapage (source unique, durable)

Table `veridian_box_catch_up` (V114) : une ligne par boîte, `depuis` = premier refus.
- Posée au premier refus (`boxpassword.Pace.Refused`), `ON CONFLICT DO NOTHING` : la date ne bouge plus tant que la ligne existe. Un nouveau mot de passe refusé, une acceptation ou un redémarrage ne la remettent pas à zéro.
- Effacée seulement par un cycle « rattrapé » (`pollBox`, via `ClearCatchUp`).
- Reprise au déploiement : une ligne par boîte aujourd'hui refusée, datée de son dernier refus. Un refus se répète au plus toutes les 60 minutes : la retenue démarre au plus tard une heure après le démarrage.

## « Rattrapé »

Un cycle de relève de la boîte (`pollBox`) est rattrapé quand : la recherche a réussi, rien de neuf ne reste dans ce que Mail lit après le lot, et tout le lot est acquitté (`MarkSeen`). Une fenêtre tronquée (plus de 5 000 UID) est rattrapée dès que rien de neuf ne reste dans la partie lue, avec un avertissement : le reste n'aurait jamais été lu. Un lot partiel (backlog de plus de 100 messages), un échec de recherche, de filtre, de dépôt ou d'acquittement laissent l'attente en place.

## Coût

Une lecture de l'espace (attentes et relèves) par minute au plus, hors verrou. Si aucune boîte de l'espace n'attend, la garde sort avant de lire l'automation et l'historique.

## Où

- `internal/service/queue/veridian_retenue_illisible.go` : la garde, la décision pure (`veridianRetenueHolds`), le cache d'une minute.
- `internal/service/queue/veridian_send_pipeline.go` : une ligne dans `Pre`.
- `internal/service/queue/veridian_imap_poller.go`, `veridian_box_gate.go` : le rattrapage et l'effacement.
- `internal/veridian/boxpassword/pace.go` : la pose de l'attente au premier refus.
- `internal/repository/veridian_box_catch_up_postgres.go` : lecture et effacement.
- `internal/migrations/veridian/v114_boite_illisible.go` : table et reprise (expand).
- `internal/app/veridian_wiring.go` : branchement.

## Limites connues

- Un redémarrage n'efface rien : l'attente est en base. Une relance attend donc le prochain cycle rattrapé, même après un changement de chef.
- Un refus d'une minute, suivi d'une lecture, pose une attente levée au cycle suivant (secondes) : la relance peut attendre ce cycle.

## Dire si les réponses d'un profil sont lues (`replies`)

`emailProfiles.overview` et l'outil `sending_quota` portent, par profil, `replies` et `replies_checked_at` (dernière lecture réussie, null quand Mail reçoit
lui-même). Le Hub ne laisse lancer que sur `read` (contrat du 01/01/2027). Calcul : `internal/domain/veridian_profile_replies.go`.

| Valeur | Sens |
|---|---|
| `read` | boîte lue depuis moins de 2 h, ou expéditeur sur un domaine que Mail reçoit (`VERIDIAN_MX_DOMAINS`), ou Gmail relié au Hub |
| `checking` | boîte reliée, jamais lue, réglage tout juste changé, ou relève arrêtée sans erreur |
| `failing` | mot de passe refusé, ou injoignable depuis plus de 2 h |
| `none` | aucune lecture reliée |

On répond à l'expéditeur : c'est l'adresse par défaut du profil qui compte. Un modèle qui impose un autre `reply_to` n'est pas vu ici.

## Suite possible (non décidée)

L'état `failing` (boîte injoignable depuis plus de 2 h) n'est pas retenu : une panne réseau ne prouve pas un refus. Ses réponses sont pourtant tout aussi invisibles. Suite possible : retenir au-delà de 24 h de `failing`, avec la même règle de relâche (rattrapage complet avant les relances). Coût : des relances retardées pendant une longue panne réseau. Décision du propriétaire du produit.

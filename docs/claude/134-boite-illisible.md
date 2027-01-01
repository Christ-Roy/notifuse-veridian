# 134 : relances retenues quand la boîte des réponses est illisible

**Date** : 01/01/2027 · **Éteint par défaut** : `VERIDIAN_RETENUE_ILLISIBLE=on` l'allume (le propriétaire du produit n'a pas encore tranché).

## Pourquoi

Mail ne fait écrire plus personne qui a répondu : il lit la boîte où arrivent les réponses. Si le serveur refuse le mot de passe
de lecture, une réponse reste inconnue et la relance part. Cas réels : 14 relances du 14/11 au 28/12 chez un client, 51 relances retenues à la
main le 01/01/2027 chez un autre. Sans garde, la règle de changement d'adresse (`veridian_pool_failover.go`) aurait fait partir ces relances
depuis une autre boîte après 7 jours de silence.

## La règle

Une RELANCE (ni premier contact, ni mail de service, ni mail écrit à la main) est retenue si la boîte où arrivent les réponses au PREMIER
mail de cette personne dans cette séquence :
- est refusée depuis plus d'une heure (état `refused` de `domain.VeridianInboxReadingOf`, date du premier refus `veridian_box_refusal.first_refused_at`, V114) ; ou
- attend encore son rattrapage (un refus a été constaté, et le dernier cycle de relève n'a pas tout examiné).

Retenir = reporter (`veridianDeferEntry`, raison `reply_box_unreadable`), sans essai usé, sans changement d'étape, et AVANT le choix de l'expéditeur de repli (Pre, avant Select).

Ne retient rien : une coupure brève, une boîte saine, `failing`, `checking`, `unknown`, une date de refus absente (avant V114), une boîte sans lecture configurée, une lecture de base en échec.

## « Rattrapé »

Un cycle de relève de la boîte (`pollBox`) est rattrapé quand : la recherche a réussi, la fenêtre n'a pas été tronquée (5 000 UID), rien de neuf ne reste après le lot, tout le lot a été acquitté (`MarkSeen`). Seul ce cas efface l'attente (`clearCatchUpPending`). Un lot partiel (backlog de plus de 100 messages), un échec de recherche, de filtre, de dépôt ou d'acquittement la laissent en place.

## Où

- `internal/service/queue/veridian_retenue_illisible.go` : la garde, la décision pure (`veridianRetenueHolds`), le cache d'une minute par espace.
- `internal/service/queue/veridian_send_pipeline.go` : une ligne dans `Pre`.
- `internal/service/queue/veridian_imap_poller.go`, `veridian_box_gate.go` : l'attente de rattrapage.
- `internal/veridian/boxpassword/pace.go` : date du premier refus à l'écriture.
- `internal/repository/veridian_box_refusal_postgres.go` : lecture des dates.
- `internal/migrations/veridian/v114_boite_illisible.go` : colonne `first_refused_at` (expand) et reprise des refus en cours.
- `internal/app/veridian_wiring.go` : une ligne de branchement.

## Boîtes déjà refusées au déploiement

La migration V114 date leur refus à leur DERNIER passage (`first_refused_at = refused_at`). Un refus se répète au plus toutes les 60 minutes :
la retenue démarre donc au plus tard une heure après le démarrage, et non jamais. Elle ne retient rien avant ce délai pour une boîte
qui a cessé d'être refusée (la ligne disparaît à la première acceptation).

## Limites connues

- L'attente de rattrapage est en mémoire du poller : un redémarrage pendant un rattrapage la perd (la relance part alors sur l'état connu). Recommandation : la persister dans `veridian_box_refusal` si le cas se présente.
- Une boîte qui dépasse 5 000 messages dans sa fenêtre ne se rattrape jamais (la fenêtre est tronquée) : l'attente resterait. Recommandation : borner la fenêtre ou la paginer avant d'allumer.
- L'état `failing` (injoignable depuis plus de 2 h) n'est pas retenu : une panne réseau qui dure ne prouve pas un refus, et la garde ne l'affirme pas.

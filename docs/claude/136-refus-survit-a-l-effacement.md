# 136 · Un refus survit à l'effacement d'un contact (02/01/2027)

**Pourquoi.** Effacer une fiche efface ses données, pas la volonté de la personne. Réimportée, elle garde son refus, par toutes les voies.

**Ce qui reste** : `veridian_refus` (V116), une empreinte SHA-256 de l'adresse (`adressesmortes.Empreinte`, même calcul en SQL :
`refus.EmpreinteSQL`), un motif, une date. Ni adresse, ni nom. Motifs : `desinscrit` (par liste), `plainte`, `rebond`, `reponse`, `opposition`.

**Qui l'écrit** : `refus.Retenir`, première étape de `contacts.delete`, d'un seul tenant. En échec, la fiche n'est PAS effacée. Il retire aussi
l'adresse de la réponse, de l'opposition, de la levée, de la date posée et de la file d'envoi.

**Qui le lit** (un nouveau garde doit le lire aussi)
| Où | Effet |
|---|---|
| déclencheur `veridian_refus_rendre`, avant INSERT sur `contact_lists` | la ligne revient `unsubscribed`, `bounced` ou `complained`, quelle que soit la voie |
| `Bloque` (`veridian_contact_reply_postgres.go`) | réponse, opposition : rien ne part |
| `suppression.Checker` | rebond, plainte : rien ne part, toutes listes |
| `SubscribeToLists` | la personne se réinscrit elle-même : elle confirme par e-mail |
| réservoirs (`blockedSQL`, `stateCTE`) | comptée bloquée, jamais activée |

**Qui le lève** : « Reprendre les envois » (`contacts.lever`), « Lever l'opposition » (administrateur), une preuve de vie pour un rebond
(`Rouvrir`), une inscription redevenue active pour une désinscription (relue au prochain effacement).

## Une réponse arrête les deux adresses

Une personne répond souvent depuis une autre adresse que celle qu'on a contactée. Une réponse humaine qui CITE un de nos mails arrête aussi
l'adresse d'où elle vient (`refus.AutreAdresseSQL`). La fiche dit « vous a écrit le … », avec le bouton (`veridian_arret_notice.tsx`, champ `arret`
de `contacts.aRecontacter?email=`).

**Classeur** (`domain.VeridianClassifyReply`) : dans le doute l'envoi continue, sauf demande d'arrêt. Absence écrite sans en-tête, lettre
d'information, facture, adresse de service : pas une réponse. `List-Unsubscribe` seul ne prouve rien sur un message qui cite le nôtre : des
personnes répondent depuis un outil qui l'ajoute.

**Limite** : quelqu'un qui écrit sans citer un de nos mails ET n'est pas encore un contact est rangé « autre » ; il n'arrête rien.

**Ce que l'effacement ne touche pas** : les messages de la boîte (la correspondance du client), le journal d'envoi, le passage dans une séquence.

**Preuves** : `internal/veridian/refus/refus_test.go` (neuf motifs, trois voies), `scripts/e2e/opposition.py` étape 6 (vrais départs, témoin).

**En production** : `scripts/e2e/refus-prod.py`, sur un espace d'essai seulement (désinscrite effacée puis réimportée, témoin, ménage compris).

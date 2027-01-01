# 133 : tâches permanentes, jamais mortes

**Règle.** Une tâche sans fin (`process_contact_segment_queue`, `check_segment_recompute`, `veridian_reply_forward_retry`) ne reste
jamais en `failed` : l'exemplaire qui mène la relève dans l'heure (`internal/veridian/tachespermanentes`). Une tâche neuve de ce genre
s'ajoute à `Types`. Une campagne ou une construction de segment a une fin : son échec reste un échec, elle n'y entre pas.

**Pourquoi.** Trouvé le 01/01/2027 en relisant le calcul des segments : depuis la panne de base du 09/11/2026 à 13 h 37, le recalcul
des segments était arrêté chez une vingtaine d'espaces (25 et 21 tâches en échec, 56 674 contacts en file chez un seul client).
Quatre échecs de suite, puis plus aucune relance, sans alerte. Aucun mail envoyé ni manqué : en production, aucune séquence, aucune
campagne et aucun abonnement ne partait d'un segment. Ce qui était faux : les segments affichés.

**Comment.**
- Une reprise par espace toutes les deux minutes, la plus ancienne d'abord : après une panne générale, tous ensemble prendraient
  toutes les connexions.
- Trente minutes de repos après un échec ; les essais repartent de zéro.
- Chaque relève écrit « Tâche permanente en échec, remise en marche » (niveau warn). La même ligne toutes les heures pour le même
  espace = une vraie panne, à lire dans `tasks.error_message`.

**Avant de relancer un recalcul arrêté depuis longtemps** : vérifier qu'aucune séquence active, campagne à venir ou abonnement ne
dépend d'un segment dans cet espace. Un segment qui se met à jour d'un coup peut inscrire des gens, donc envoyer.

## Erreurs d'état d'une séquence

`automations.pause` et `automations.activate` distinguent l'état d'une séquence d'une panne (demande du Hub, 01/01/2027 : une IA
conseillait de « réessayer plus tard » pour un identifiant inconnu) : `404 automation_not_found`, `409 already_paused`,
`409 already_live`, `409 automation_not_live`. Sans `code`, c'est une panne : là seulement, réessayer a un sens.

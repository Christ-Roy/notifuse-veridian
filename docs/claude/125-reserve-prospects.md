# 125. Aucun client à court de prospects sans qu'on le sache (29/12/2026)

**Origine** : Robert, 29/12/2026 : « est ce que tout mes clients sur notifuse on des envoies en files […] je veux pas m'en occuper tout le
temps […] je veux des envoies pour un moment genre 3 mois ». Ce jour-là, `nkierikillian` n'avait plus rien en file et personne ne l'avait vu.
**Portée** : les clients inscrits dans `~/all-cron/notifuse/reserve-prospects.json`. Un client neuf en séquence = une entrée de plus.

- **Outil** : `~/all-cron/notifuse/reserve-prospects.py` (`etat` en lecture seule, `jour` par la tâche planifiée à 7 h 20 les jours ouvrés,
  `recharger WS N`). Épreuve : `~/all-cron/tests/test-reserve-prospects.py`.
- **Avance** = personnes en séquence active à qui rien n'est parti, divisées par les premiers mails d'un jour ouvré. Un client à sec a un débit
  mesuré nul : son débit attendu s'écrit dans la configuration (`premiers_par_jour`), sinon l'avance paraîtrait inconnue.
- **Recharge** sous 30 jours d'avance, jusqu'à 45 : `ilumphotos` seul aujourd'hui, depuis ses contacts mis de côté le 27/11 (mariage lointain,
  puis lieux, Portugal, salons de beauté en dernier). L'ordre compte : le dépilage donne un tour égal à chaque séquence (fiche 58), tout
  remettre d'un coup ferait passer les salons au même rang que les lieux.
- **Fusible** : au-delà de 8 % d'adresses mortes sur 14 jours (seuil de Robert, 07/10), pas de recharge, une alerte.
- **Alerte** sous 15 jours ouvrés, réserve comprise, avec quoi faire ; rappel tous les 7 jours.

**Listes de réserve** (aucune séquence ne les écoute, rien ne part) : `reservebatodh`, `reservebeauteodh` (`nkierikillian`),
`reservesirpeodh` (`sirpe`), `reservegeometresodh` (`babacargarnie1e990`).

**Pièges**
- `sirpe` : son modèle du 09/12 prend `custom_string_5` comme OBJET. Le worker MX y écrit la classe de messagerie : une fiche de la réserve
  partirait avec « google » en objet. Déplacer l'objet avant toute séquence sur `reservesirpeodh`.
- `nkierikillian` : ses six modèles ET sa maquette (hébergée chez lui) annonçaient une offre close les 20 et 24/12. Relire les dates d'une
  offre avant de recharger une séquence.

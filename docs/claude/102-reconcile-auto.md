# 102 — Réconciliateur : réparation automatique (leader, horaire)

Date : 29/11/2026. Demande de Robert : « pourquoi les écarts dans Notifuse ne s'appliquent pas tout seuls, on devrait avoir un système de merge propre ». Avant : le réconciliateur (`internal/veridian/reconcile`) détectait, et ne réparait que sur clic (`reconcile.resolve`, action `apply`). Il n'avait aucune boucle de fond.

## La règle

- **Un passage par heure et par espace**, mené par le **seul exemplaire leader** (`internal/veridian/leader`, fiche 101). Un exemplaire qui ne mène pas ne lit même pas la liste des espaces.
- **Seuls les écarts à réparation déterministe partent seuls** : même donnée stockée, même résultat, aucun jugement. Le reste reste à la main (bouton « Appliquer »).
- **Sûrs** (`reconcile/auto.go`, `AutoSafe`) :
  - `classes` : reclassement vers une classe au domaine certain (table de suffixes) ;
  - `compteurs` : recalcul des compteurs d'une séquence depuis ses inscriptions ;
  - `envoye_livre` (rebond non appliqué) : rejeu d'un rapport de non-remise définitif dans la chaîne des rebonds, celle du direct ;
  - `statut_coherent`, causes `terminal_enrolled` (rebondi ou plainte) et `unsubscribed_enrolled` (désinscrit) : sortie de la séquence et retrait de la file ;
  - `statut_coherent`, cause `queue_suppressed` : retrait de la file des contacts rebondis ou désinscrits.
- **À la main, et pourquoi** :
  - `replied_enrolled`, `queue_replied` : la réponse humaine est une classification, pas une donnée brute ;
  - `excluded_enrolled`, `queue_excluded` : une liste « exclue » se repère à son nom, pas à un statut ;
  - `queue_already_sent` : un contact remis à zéro ou réinscrit peut être voulu, le contrôle le dit lui-même ;
  - `reponse_rattachee` (`link_orphan_replies`) : le rattachement est probable, pas certain.
- **Une réparation** relit ses cibles au moment d'appliquer (même prédicat que le contrôle), clôt l'écart `by=auto`, `how=applied_auto`, puis **rejoue le contrôle** :
  - écart disparu : `verified` ;
  - écart encore là : `residual`, marqué dans `resolution`. Un résidu n'est pas réparé à nouveau pendant 24 h (garde) : il revient à la main. Sans cette garde, une réparation sans effet bouclerait chaque heure.
- **Concurrence** : un espace à la fois, délai de 10 min par espace. Le verrou par espace du `Service` est partagé avec « Appliquer » : les deux ne se marchent pas dessus. Un échec sur un espace n'arrête pas les autres. Leadership perdu en cours de passage : arrêt sur place.
- **Cadence** : premier passage 3 min après le démarrage, puis toutes les heures.
- **Coupe-circuit** : `VERIDIAN_RECONCILE_AUTO=off` arrête la boucle. Les routes restent.
- **Journal** (une ligne par espace) : `reconcile auto: passage terminé pour cet espace`, avec `workspace_id`, `checks`, `applied`, `verified`, `residual`, `failed`, `skipped`, `manual`, `duration_ms`. Aucune route API ajoutée : pas de commande CLI à prévoir (règle 13).
- **Console** (page Écarts) : section « Appliqué automatiquement » (50 dernières réparations, sans bouton) et, sur chaque carte réparée, « Appliqué automatiquement le … ». Un écart réparé n'affiche plus de bouton d'action.

## Ce qu'il ne faut pas faire

- Ajouter une cause à `autoSafeCauses` sans avoir relu la définition du contrôle : une cause qui dépend d'un jugement ne s'automatise pas.
- Automatiser `link_orphan_replies` ou une liste repérée à son nom « parce que ça revient souvent ».
- Supprimer la garde de résidu : c'est elle qui empêche la boucle horaire.

## Preuves

- Unitaires (sans base) : `TestAutoSafe_SelectionTable`, `TestAutoPlan_GateClosedDoesNothing`, `TestAutoPlan_FailureOnOneSpaceDoesNotStopOthers`, `TestAutoPlan_StopsWhenLeadershipIsLost`, `TestAutoPlan_RunStopsOnCancel`, `TestAutoEnabled_KillSwitch`, `TestWire_StartWithoutServiceReturnsAtOnce`.
- PostgreSQL réel : `TestIntegration_AutoRepairAppliesOnlySafeFindings` (les réparables sortent, les jugements restent ouverts, le rejeu est propre), `TestIntegration_AutoRepairDoesNotLoopOnAResidual` (garde de résidu). Jouées sur une base PostgreSQL 17 jetable (`VERIDIAN_TEST_POSTGRES_DSN`).
- Console : `veridian_reconcile_rules.test.ts` (`isAutoApplied`, `autoApplied`).

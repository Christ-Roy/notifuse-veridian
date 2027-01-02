# 137 · Corbeille : un contact ou une campagne supprimés se restaurent (02/01/2027)

**Pourquoi.** Une IA ou une personne peut se tromper. Ce qu'elle supprime se rend, 30 jours au moins, par l'écran, l'API, la CLI ou une IA.

| Où | Quoi |
|---|---|
| `internal/veridian/corbeille` | ranger, lister, restaurer, vider ; trois routes `/api/veridian/corbeille.{list,restaurer,vider}` |
| V117 `veridian_corbeille` | la ligne et ce qui part avec elle, en JSON ; vidée dès la restauration |
| `service.DeleteContact`, `DeleteBroadcast` | rangent AVANT de supprimer ; en échec, rien n'est supprimé |
| `console/.../veridian_corbeille.tsx` | bouton « Corbeille » des pages Contacts et Campagnes |
| CLI `corbeille:*`, outils d'IA `trash_*` | mêmes routes, mêmes droits que la personne |

**Règles**
- Droit : celui de supprimer ce genre d'objet (contacts ou campagnes). Lire la corbeille : le droit de lecture.
- **Restaurer ne déclenche rien.** Toute inscription à une séquence part d'un INSERT dans `contact_timeline` : le déclencheur
  `veridian_corbeille_silence` les refuse tant que la ligne de la corbeille porte `en_cours` (V118), posée puis retirée dans la même transaction. L'historique change d'adresse (UPDATE), il n'est
  jamais réinséré. Un nouveau déclencheur d'envoi qui ne passerait pas par la chronologie casserait cette garantie.
- Un contact revient avec listes, historique, réponses, opposition. Il ne revient pas dans la file d'envoi, et sa séquence n'est pas reprise.
- Une campagne programmée revient en brouillon ; en pause après des envois, annulée.
- Une fiche recréée entre-temps fait foi, rien n'est écrasé. Un refus plus récent que la suppression reste (fiche 136).
- Rien ne s'efface tout seul : « vider » efface pour de bon, confirmation exigée (`confirme: true`). L'empreinte des refus reste.

**Aucun réglage de session** : la base partagée les interdit tous, et sa garde ne s'élargit pas pour une fonction (02/01/2027, effacer un contact y
rendait une erreur 500). `TestAucunReglageDeSessionDansLeCodeDesEspaces` refuse `set_config` dans le code des espaces.

**Preuves** : `sharedspace/boot/corbeille_partagee_test.go` (base partagée, voisin à la même adresse), `corbeille_test.go` (photo de onze tables avant et après), `scripts/e2e/corbeille.py` en préproduction.

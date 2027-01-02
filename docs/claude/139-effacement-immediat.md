# 139. Effacement immédiat ou récupérable (contrat Hub §5.8.7)

`DELETE /api/tenants/<espace>` signé, corps `{cause, effacement, hub_user_id}`. Corps vide : comme avant (fiche 135).

| Couple | Effet | Réponse |
|---|---|---|
| `compte_efface` ou `compte_epreuve` + `immediat` | fermé, effacé, relu | 200 `deleted: true`, `efface_le` |
| `espace_supprime` + `differe` | marqué, gardé 30 jours au moins ; rejoué, garde la première date | 200 `deleted: true`, `purge_eligible_at` |
| tout autre, ou corps illisible | rien n'est écrit | 400 `cause_effacement_inconnu` |

Refus 409, rien n'est écrit : `espace_partage` (un autre membre vivant, gelé compris ; nos comptes d'office ne comptent pas), `compte_reel`
(`compte_epreuve` sur une adresse qui n'est pas d'essai), `espace_protege` (témoins et espaces de la maison). 404 : plus rien.

- **« Effacé » n'est dit qu'après relecture** : base disparue, aucune ligne dans une table système qui porte un espace. Les tables sont lues dans le
  catalogue, pas dans une liste : une table neuve est couverte. Un reste rend 500 `effacement_incomplet`, le Hub rappelle.
- **La ligne de plan part en dernier** : c'est elle qui permet de reprendre un effacement arrêté en route.
- **Base partagée** : 202 `effacement_en_cours` tant que le balai n'a pas fini (quelques minutes), puis 404 au rappel.
- **Personne** : `users/sync` avec `deleted` et `cause: compte_efface` efface ses fils Mon IA, les clés qu'elle a fait créer, ses accès nommés, sa fiche.
  409 `encore_membre` si elle est membre d'un espace vivant.
- Un espace suspendu puis supprimé revient suspendu. Une purge sautée ou ratée n'est plus annoncée faite.

## Les refus des prospects survivent au compte

La page publique le promet. Avant d'effacer pour `compte_efface`, oppositions, désinscriptions (valables pour toute la société) et plaintes sont copiées
en empreintes dans `veridian_refus_societe` (V119) ; si la copie échoue, rien ne s'efface. Ni rebond, ni simple réponse, ni compte d'essai.
- **La société** se reconnaît à ce qui est prouvé : l'adresse de son propriétaire, attestée par le Hub, celle d'une boîte d'envoi que Google ou Microsoft a
  authentifiée, et leur domaine. Jamais un expéditeur seulement déclaré, ni une boîte louée. Messageries grand public et nos domaines exclus. **Limite admise
  (Hub, 02/01/2027)** : revenue avec une autre adresse grand public et sans domaine à elle, elle n'est pas reconnue.
- **Une adresse non attestée ne désigne qu'elle-même**, jamais son domaine (le Hub ouvre des espaces avant la première connexion). L'attestation est gardée en
  empreinte (`veridian_adresse_prouvee`, V120) : `provision` avec `email_proven`, ou entrée par le Hub. Une adresse changée depuis n'est plus attestée.
- **Rendus** à son espace par le chef toutes les 5 minutes, et par « Lancer » avant d'activer la boîte. Un refus levé par une personne ne revient pas.

**Code** : `internal/veridian/refussociete` (règles), son `module` (branchement), `internal/veridian/effacement` (règles, traces, preuve), `internal/service/veridian_effacement.go` (ordre), `internal/http/veridian_effacement.go`.
**Preuves** : `scripts/e2e/refus-survivent.py` en préproduction (compte effacé, société revenue, vraie séquence vers le puits : seul le prospect qui n'a rien demandé la reçoit), `scripts/e2e/effacement.py` en préproduction (deux sortes de base, recompte indépendant, voisin témoin aux mêmes adresses), `sharedspace/boot/effacement_immediat_test.go` (vraies bases, arrêt en route, voisin), `effacement_test.go`.

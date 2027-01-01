# 130 · Aperçu de l'espace sur le tableau de bord du Hub

Outil MCP `apercu_espace` (lecture, sans argument), route `GET /api/veridian/espace.apercu`, module `internal/veridian/apercu`. Le Hub le joue
au nom de la personne qui regarde son tableau de bord. Contrat : Hub, `lib/apps/apercu.ts`.

`{ indicateurs: [{libelle, valeur, detail?}], elements: [{titre, detail}], vide?, a_faire?: [{libelle, nombre, chemin, genre?}] }`

- **Une valeur non calculée se retire**, elle ne devient jamais 0. `a_faire` absent = « je ne sais pas ». Une seule ligne
  non calculée retire tout `a_faire` : une liste partielle ferait croire que le reste est fait.
- **Réponses de prospects à traiter** : même filtre que la vue « Réponses » de la boîte (sans refus polis, auto-réponses ni copies), donc le nombre
  lu en suivant le lien. Compté par `mailbox.Store.Count`, le même filtre que `List`. La tuile et le menu de la console, eux, comptent aussi les
  refus polis.
- `genre: "reponses"` sur cette ligne : le Hub écarte alors celle du CRM, qui compterait les mêmes réponses. Elle est rendue même à 0 (le Hub ne
  l'affiche pas), sinon la ligne du CRM reviendrait alors que tout est traité.
- **Boîtes mail à reconnecter** : mot de passe refusé (`veridian_box_refusal`, V106), boîtes existantes seulement, et seulement pour qui peut les régler.
- Pas dans `a_faire` : les brouillons de l'IA (déjà comptés comme réponses), les relances (elles partent seules).
- **L'organisation est obligatoire** (`tenant_id` au jeton, `TenantRequis` de l'outil). Ailleurs, un jeton sans organisation prend l'espace le plus
  ancien de la personne ; ici, une personne qui en a deux lirait les chiffres de l'autre.
- `chemin` est relatif à la console, 200 caractères au plus.

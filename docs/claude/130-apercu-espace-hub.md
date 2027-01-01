# 130 · Aperçu de l'espace sur le tableau de bord du Hub

Outil MCP `apercu_espace` (lecture, sans argument), route `GET /api/veridian/espace.apercu`, module `internal/veridian/apercu`. Le Hub le joue
au nom de la personne qui regarde son tableau de bord. Contrat : Hub, `lib/apps/apercu.ts`.

`{ indicateurs: [{libelle, valeur, detail?}], elements: [{titre, detail}], vide?, a_faire?: [{libelle, nombre, chemin}] }`

- **Une valeur non calculée se retire**, elle ne devient jamais 0. `a_faire` absent = « je ne sais pas » ; `[]` = « rien à faire ». Une seule ligne
  non calculée retire tout `a_faire` : une liste partielle ferait croire que le reste est fait.
- **Réponses de prospects à traiter** : même filtre que la vue « Réponses » de la boîte (sans refus polis, auto-réponses ni copies), donc le nombre
  lu en suivant le lien. Compté par `mailbox.Store.Count`, le même filtre que `List`. La tuile et le menu de la console, eux, comptent aussi les
  refus polis.
- **Boîtes mail à reconnecter** : mot de passe refusé (`veridian_box_refusal`, V106), boîtes existantes seulement, et seulement pour qui peut les régler.
- Pas dans `a_faire` : les brouillons de l'IA (déjà comptés comme réponses), les relances (elles partent seules).
- `chemin` est relatif à la console, 200 caractères au plus.

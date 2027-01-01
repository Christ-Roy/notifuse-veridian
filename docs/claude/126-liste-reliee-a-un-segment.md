# 126. Liste reliée à un segment de Prospection : le retrait (01/01/2027)

**Origine** : Robert, 01/01/2027 : « est ce que notifuse peut lire les segments de prospection pour envoyer des mails par exempe afin de pofiner
dans prospection des segments ? ». Tâche VER-323. L'écart se calcule et s'affiche dans Prospection ; un clic l'applique ici. **Portée** : tous
les espaces, à la demande de Prospection seule.

- **Entrées** : `contacts.importer`, inchangée. Chaque inscription NEUVE est notée dans `veridian_liste_origine` (V107) : adresse, liste, app, SIREN.
  Un contact déjà dans la liste n'est pas noté : quelqu'un d'autre l'y avait mis.
- **Sorties** : action `listes.retirer` `{list_id, sirens (1 à 1000), vider_autorise, dry_run}`, portée `notifuse:listes.retirer`, `app:prospection`
  seulement. Réponse : `{dry_run, recus, retires [siren], gardes {motif: n}, details [{siren, motif}]}`, jamais une adresse.
  Route `POST /api/veridian/reservoir.detach` (`internal/veridian/reservoir/detach.go`), une transaction : vérification, retrait, trace.
- **Gardés**, décidé ici au moment du retrait : `origine_inconnue` (pas mis par cette app, ou mis avant V107), `deja_absent`, `remis_par_un_autre`,
  `sequence_en_cours` (toutes séquences), `mail_en_file`, `desinscrit`, `rebond`, `plainte` (dans tout l'espace).
- **Vider la liste** : 409 `viderait_la_liste`, rien d'écrit, sauf `vider_autorise`. Un segment vidé par erreur ne vide pas une liste.
- **Ce qui ne bouge jamais** : la fiche, l'historique, les autres listes. Le retrait est celui de la console (`deleted_at`) ; un nouvel import
  remet la personne dans la liste.

- **Un humain reprend la main** : un déclencheur sur `contact_lists` ferme l'origine dès qu'un contact sort de la liste, quel que soit
  l'écran ; remis ensuite à la main, il reste. Contact supprimé : sa ligne d'origine part avec lui (clé étrangère), aucune adresse ne survit ici.

**Limite** : deux sociétés sur la même adresse n'ont qu'une ligne d'origine, celle de la première versée.

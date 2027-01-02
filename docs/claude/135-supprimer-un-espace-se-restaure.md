# 135 · Supprimer un espace depuis Mail se restaure (02/01/2027)

**Pourquoi.** Une suppression doit pouvoir se défaire, qu'elle vienne d'une personne ou de son assistant.

**Ce que fait `/api/workspaces.delete`** (`internal/veridian/espacesuppr`, `POST` seulement, plus précis que le motif amont) : exactement une suppression du
Hub. `veridian_plan.deleted_at` et `purge_eligible_at` (30 jours), l'espace sort de la liste, le moteur ne le voit plus (`workspaceRepo.List`), ses
routes répondent 402, aucune donnée n'est touchée. Réponse : `{"status":"success","restorable":true,"kept_until_at_least":"…"}`.
- Propriétaire seul. Clé d'API, membre, administrateur : 403. Espace sans ligne de plan : 409, jamais un repli sur l'effacement.
- Demandée deux fois, la première date tient.
- Le Hub l'apprend par `tenant.soft_deleted` (`origin: "mail"`, `hub_user_id`, `purge_eligible_at`), puis `tenant.restored`.

**Restaurer** : `POST /api/tenants/{id}/restore` (signature du Hub, ou `notifuse-admin tenants:restore`). L'écran de restauration est au Hub.

**Effacer pour de bon** : `tenants:purge` seulement, motif obligatoire, `PURGE` à confirmer, refusé avant l'échéance. Aucune purge n'est automatique
(CONTRAT-HUB §5.8). C'est aussi le chemin d'une demande légale d'effacement. Il retire toute base laissée par un passage en base partagée (fiche 128).

**Preuve** : `scripts/e2e/suppression-reversible.py` (base partagée et base dédiée, contenu comparé par clé). En production, sur un espace d'essai : `suppression-prod.py`.

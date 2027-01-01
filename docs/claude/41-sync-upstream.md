# Sync upstream

## Licence : l'amont s'arrête pour nous à la v39.x (parente, 01/01/2027)

- **Jusqu'à la v39.x : AGPL**, comme nous : le code se reprend. **Depuis la v40 (commit amont `50565f3c8`, 5 septembre 2026) : Business Source License 1.1.** Jamais de
  `git merge upstream/main`, jamais de code v40+ ouvert pour écrire le nôtre. Le journal des versions et les avis de sécurité publics se lisent.
- **Un défaut qu'ils ont corrigé après la v39 se réécrit** : une phrase sur ce qui ne va pas chez nous, l'essai qui le montre, puis la correction à partir de NOTRE code,
  sans reprendre leurs noms ni leur structure.
- **Leurs fonctions payantes** (plus de trois espaces, droits fins, SSO, journal d'audit, conservation, marque, traductions, tenants SES) ne nous concernent pas tant que les
  nôtres sont écrites par nous.
- Le format des identifiants de séquence (`9a5c52721`, 01/01/2027 18:14) a été écrit avant d'ouvrir l'amont (18:20). Origine et numérotation : `NOTICE.md`.

## Commandes (jusqu'à la v39.x seulement)

```bash
git log --oneline veridian..v39.1      # ce qui reste portable
git cherry-pick -x <commit antérieur à 50565f3c8>
```

Pre-push hook détecte les commits dont l'auteur est `@notifuse.com` et bypasse
le mapping 1-pour-1 sur les fichiers **non-veridian_***. Les fichiers
`veridian_*.go` restent sous discipline stricte même dans un sync upstream.


## Patchs Veridian sur des fichiers upstream (à rejouer après un sync)

Règle 2 de CLAUDE.md : le code Veridian vit dans ses propres fichiers. Exceptions décidées, minimales :
- `internal/repository/workspace_postgres.go` `List` (07/11/2026, Robert via la parente) : exclut les tenants
  `veridian_plan.status = 'deleted'` pour que ni le planificateur, ni la file d'envoi, ni les webhooks, ni le
  poller IMAP ne gardent une connexion PostgreSQL par tenant supprimé. Test : `workspace_core_test.go`
  (`listActiveWorkspacesQuery`). Voir fiche 81.
- `internal/repository/workspace_postgres.go` `DeleteDatabase` (21/12/2026, incident, fiche 81) : passe par
  `veridianForceDropByDBName`, plus aucun `REVOKE` sur les tables de la base système (upstream : #396).
- `internal/repository/workspace_postgres.go` `DeleteDatabase` (07/11/2026, parente) : `DROP DATABASE … WITH (FORCE)`
  au lieu du DROP simple, que la réouverture de connexions par le planificateur faisait échouer ("being
  accessed") en laissant une base orpheline. Test : `TestWorkspaceRepository_DeleteDatabase_DropsWithForce`.
- `pkg/database/connection_manager.go` `createWorkspacePool` (07/11/2026, parente) : refuse de créer la base d'un
  workspace sans ligne `workspaces` (`ErrWorkspaceRecordMissing`). Avant, une tâche ou un webhook en vol qui demandait
  une connexion après un wipe RECRÉAIT la base avec ses 38 tables (9 orphelines mesurées, alors que les logs
  disaient « database dropped »). Test : `TestConnectionManager_GetWorkspaceConnection_RefusesWorkspaceWithoutRecord`.

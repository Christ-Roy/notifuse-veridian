# 128 · Déplacer un espace (base dédiée → base partagée)

Outil : `cmd/espace` (paquet `internal/veridian/sharedmove`). Conception : `119-base-partagee.md`.

## Commandes

```
espace exporter  <espace> <archive> [--partagee]   # 0600, chemin absolu, hors /tmp, hors dépôt
espace restaurer <espace> <archive> [--reprendre]  # espace vide dans la base partagée
espace comparer  <espace> [--archive-partagee]     # 0 identique · 1 différent · 2 non abouti
espace deplacer  <espace> <archive>                # gel réel, copie, contrôles, bascule
espace degeler   <espace>                          # retour arrière seulement
```

Connexions par variables, jamais affichées : `ESPACE_DEDIEE_DSN`, `ESPACE_DEDIEE_ADMIN_DSN` (gel/dégel),
`ESPACE_PARTAGEE_DSN` (rôle `notifuse_deplace`, JAMAIS `notifuse_app`), `ESPACE_ADMIN_DSN`, `ESPACE_SYSTEME_DSN`.

## Procédure

1. Lancer `espace deplacer <espace> <archive>`. Le gel est posé par l'outil, pas par l'opérateur.
2. Ordre : `ALTER DATABASE <dédiée> SET default_transaction_read_only = on`, fin des sessions existantes (elles
   reviennent en lecture seule), attente qu'aucune transaction d'écriture ne soit ouverte
   (`pg_stat_activity.backend_xid`), contrôle du réglage. Puis refus si campagne (`processing`, `testing`,
   `winner_selected`) ou file (`pending`, `processing`) : lu APRÈS le gel.
3. Export (REPEATABLE READ), restauration, contrôle des clés étrangères, comparaison par clé, déclencheurs,
   bascule du placement, contrôle final.
4. Après bascule réussie, la base dédiée RESTE gelée : un exemplaire qui garderait l'ancien placement ne peut
   plus y écrire. Vérifier avec `espace comparer <espace>` (code 0).
5. Supprimer l'archive après vérification (données personnelles).

Une étape ratée : lignes copiées effacées, placement retiré, gel LEVÉ. Si le dégel lui-même échoue, le
message le dit ; lever à la main avec `espace degeler`.

## Garanties

- Gel : verrou de base. Les deux exemplaires de Mail partagent la base dédiée : aucun ne peut écrire pendant la copie.
  Un envoi prend sa ligne de file par une écriture : il ne part pas non plus. Le gel ne reste jamais après un
  échec, et il n'ajoute aucun frein permanent aux envois.
- Restauration : une transaction PAR TABLE. Une coupure annule la table. `--reprendre` saute les tables complètes
  (nombre égal, empreinte vérifiée) et refait les vides ; une table partielle est refusée.
- Déclencheurs : `SET LOCAL session_replication_role = 'replica'` par transaction (témoin négatif dans le test).
- Clés étrangères : `replica` les coupe aussi. Après copie, `Orphelins` compte pour chaque clé les enfants sans
  parent (lu au catalogue, toutes les lignes) ; un orphelin fait échouer le déplacement. Testé en rouge.
- Droit `SET` : accordé au seul rôle `notifuse_deplace`, refusé à `notifuse_app` (`GrantRestore` le refuse).
  Sous `replica`, la protection par ligne reste active (testé : aucune ligne d'un autre espace vue ni modifiée).
- Séquences : les colonnes à `nextval` reçoivent une valeur neuve, dans l'ordre d'origine (l'export trie par
  séquence). `comparer` les NOMME une à une (`Renumerotees`) et vérifie que l'ordre relatif est conservé.
  Les identifiants (clés sans séquence) restent identiques.

## Consommateurs d'un curseur `seq` (à corriger avant la bascule d'un espace réel)

Un consommateur qui a retenu `seq = C` (API des messages, relais d'activité vers le Hub) ne SAUTE pas de lignes
déplacées : elles reçoivent des valeurs au-dessus du curseur global. Il les RELIT en revanche : elles sont
redistribuées une seconde fois (doublons côté Hub pour l'activité, où l'id est renuméroté). La correction
demandée est un changement de ces consommateurs (hors de ce lot) : une colonne `seq_origine` renseignée à la
restauration, et une déduplication sur `(espace, seq_origine)` ou sur la clé métier. Décision à prendre par
l'infra et les propriétaires de l'API et du Hub.

## Ce qui reste ouvert

- **Réception pendant le gel** : non vérifiée. Attendu : la porte MX répond 451 (différé) quand l'écriture échoue.
  À prouver par un essai sur un espace gelé (mail reçu, 451, relevé après dégel).
- **Gel orphelin** : si l'outil meurt pendant la copie, le gel reste jusqu'à `espace degeler`. Un `.job` all-cron
  qui lève les gels sans déplacement en cours est à poser par l'infra.
- **Droits à accorder (superutilisateur, une fois)** : `CREATE ROLE notifuse_deplace LOGIN NOSUPERUSER NOBYPASSRLS
  NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT CONNECTION LIMIT 2;`, `GRANT CONNECT ON DATABASE notifuse_partagee
  TO notifuse_deplace;`, `GRANT SET ON PARAMETER session_replication_role TO notifuse_deplace;` puis
  `sharedschema.GrantAppRole` pour ce rôle. Le propriétaire de la base dédiée doit pouvoir `ALTER DATABASE`.
- **Automations** : les déclencheurs sont reconstruits par le générateur, avec contrôle de nombre et de noms ; la
  fixture de test ne crée pas d'automation valide, donc non prouvé.
- **Porte `tenantdb`** : `SET LOCAL` est permis dans une transaction ; la suspension passe par cette règle
  générique. Recommandation : une fonction nommée dans `tenantdb`.

# 128 · Déplacer un espace (base dédiée → base partagée)

Outil : `cmd/espace` (paquet `internal/veridian/sharedmove`). Conception : `119-base-partagee.md`.

## Commandes

```
espace exporter  <espace> <archive> [--partagee]   # 0600, chemin absolu, hors /tmp, hors dépôt
espace restaurer <espace> <archive> [--reprendre]  # espace vide dans la base partagée
espace comparer  <espace> [--archive-partagee]     # 0 identique · 1 différent · 2 non abouti
espace deplacer  <espace> <archive>                # bail, gel réel, copie, contrôles, bascule
espace degeler   <espace>                          # retour arrière seulement
```

Connexions par variables, jamais affichées : `ESPACE_DEDIEE_DSN`, `ESPACE_DEDIEE_ADMIN_DSN` (gel, bail),
`ESPACE_PARTAGEE_DSN` (rôle `notifuse_deplace`, JAMAIS `notifuse_app`), `ESPACE_ADMIN_DSN`, `ESPACE_SYSTEME_DSN`.

## Procédure

1. `espace deplacer <espace> <archive>`. L'outil pose lui-même le bail, puis le gel.
2. Gel : `default_transaction_read_only = on` sur la base DÉDIÉE, fin des sessions existantes, attente qu'aucune
   transaction d'écriture ne reste ouverte. Contrôle de la file (`pending`, `processing`) et des campagnes
   (`processing`, `testing`, `winner_selected`) APRÈS le gel.
3. Export (REPEATABLE READ), restauration, clés étrangères, comparaison stricte, déclencheurs, bascule, contrôle.
4. Après bascule, la base dédiée RESTE gelée. La vérifier avec `espace comparer <espace>` (code 0).
5. Supprimer l'archive après vérification (données personnelles).

Échec avec l'outil vivant : lignes copiées effacées, placement retiré, bail rendu, gel LEVÉ.

## Bail : le gel se lève seul

- Table `veridian_espace_bail` (base système) : espace, base, outil, échéance. Échéance de 5 minutes.
- L'outil la prolonge pendant son travail, uniquement si elle n'est pas encore échue (un bail échu ne se relance pas).
- La bascule revérifie le bail sous verrou, dans la MÊME transaction que le placement : un outil lent dont le bail
  a expiré ne bascule jamais.
- `LeverGelsExpires(ctx, systeme, adm)` lève le gel des baux échus, sauf si le placement a basculé. À brancher dans
  l'entretien du leader (`sharedspace/boot.Maintain`), pas de `.job`.

## Garanties

- Restauration : une transaction PAR TABLE ; une coupure annule la table. `--reprendre` saute les tables complètes.
- Déclencheurs : `SET LOCAL session_replication_role = 'replica'` par transaction (témoin négatif dans le test).
- Clés étrangères : `replica` les coupe aussi ; `Orphelins` compte les enfants sans parent après copie, et un
  orphelin fait échouer le déplacement.
- Droit `SET` : au seul rôle `notifuse_deplace` ; `GrantRestore` refuse `notifuse_app`. Sous `replica`, la
  protection par ligne reste active (testé).

## Curseurs `seq` : valeur d'origine copiée, séquence avancée

- Les colonnes à séquence reçoivent la VALEUR D'ORIGINE (pas de renumérotation : un consommateur qui a retenu
  `seq = C` ne perd rien). Deux espaces peuvent porter le même numéro : toute clé unique de la base partagée contient
  `workspace_id` (testé au catalogue).
- Après chaque table validée, la séquence commune est avancée au-delà du plus grand numéro importé, par `nextval`
  seulement, sans jamais la reculer. Une insertion concurrente d'un autre espace reste sans collision.
- Droit sur les séquences pour `notifuse_deplace` : `USAGE` uniquement (déjà accordé par `sharedschema.GrantAppRole`
  pour les séquences existantes). Pas de `UPDATE`, pas de `SELECT` requis. Une séquence créée plus tard demande de
  rejouer `GrantAppRole`.
- Les valeurs consommées sans ligne sont des trous, que les curseurs ignorent (`seq > C`).

## Ce qui reste non prouvé

- **Worker et envoi** : le test ne prouve pas qu'un worker échoue AVANT l'appel SMTP sous gel. Preuve à écrire
  sur la prise d'un envoi (`email_queue`) dans le paquet de la file.
- **Réception MX** : non prouvé qu'un mail reçu pendant le gel répond 4xx (et non 5xx).
- **Consommateurs** : l'API des messages et le relais d'activité vers le Hub ne sont pas modifiés ici.
- **Automations** : la fixture ne crée pas d'automation valide ; la reconstruction des déclencheurs n'est pas prouvée.

## Droits à accorder (superutilisateur, une fois)

```
CREATE ROLE notifuse_deplace LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT CONNECTION LIMIT 2;
GRANT CONNECT ON DATABASE notifuse_partagee TO notifuse_deplace;
GRANT SET ON PARAMETER session_replication_role TO notifuse_deplace;
```
Puis `sharedschema.GrantAppRole(ctx, proprietaire, "notifuse_deplace")`. Le propriétaire de la base dédiée doit
pouvoir `ALTER DATABASE` (gel, dégel).

# 128 · Déplacer un espace (base dédiée → base partagée)

Outil : `cmd/espace` (paquet `internal/veridian/sharedmove`). Conception : `119-base-partagee.md`.

## Commandes

```
espace exporter  <espace> <archive> [--partagee]   # 0600, chemin absolu, hors /tmp, hors dépôt
espace restaurer <espace> <archive> [--reprendre]  # espace vide dans la base partagée
espace comparer  <espace> [--archive-partagee]     # 0 identique · 1 différent · 2 non abouti
espace deplacer  <espace> <archive>                # bail, gel réel, copie, contrôles, bascule
espace degeler   <espace>                          # refuse un espace placé (retour = espace ramener, à venir)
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
5. Supprimer l'archive après vérification.

Échec, outil vivant : lignes copiées effacées, bail rendu, gel LEVÉ, sous verrou du bail et seulement si non placé.
Outil mort : copie partielle laissée ; le passage suivant la nettoie sous son bail.

## Bail : le gel se lève seul

- Table `veridian_espace_bail` (base système) : espace, base, outil, échéance. Échéance de 5 minutes.
- L'outil la prolonge tant qu'elle n'est pas échue (un bail échu ne se relance pas).
- La bascule revérifie le bail sous verrou, dans la même transaction que le placement.
- `LeverGelsExpires` lève le gel des baux échus, par le chemin de l'échec ; il ne touche pas un espace placé.
- `espace degeler` refuse un espace placé (`ErrEspacePlace`). À brancher dans
  l'entretien du leader (`sharedspace/boot.Maintain`), pas de `.job`.

## Garanties

- Restauration : une transaction PAR TABLE (`--reprendre` saute les complètes), `replica` par transaction.
- Clés étrangères : `Orphelins` après copie ; un orphelin fait échouer le déplacement.
- Droit `SET` : au seul `notifuse_deplace` ; `GrantRestore` refuse `notifuse_app`.
- Base partagée : gel par espace (`veridian_espace_gel`, déclencheur par instruction, verrou 64 bits, 25006).

## Curseurs `seq`

- Les colonnes à séquence gardent la VALEUR D'ORIGINE (pas de renumérotation). Toute clé unique partagée contient
  `workspace_id` (testé au catalogue).
- Après chaque table, la séquence commune avance au-delà du plus grand numéro importé, par `nextval` seul.
- Droit `notifuse_deplace` : `USAGE` seul (via `GrantAppRole`, à rejouer pour une séquence créée plus tard).

## Ce qui reste non prouvé

- **Worker et envoi** : non prouvé qu'un worker échoue AVANT le SMTP sous gel (preuve à écrire sur la prise d'un envoi).
- **Réception MX** : non prouvé qu'un mail reçu pendant le gel répond 4xx (et non 5xx).
- **Automations** : la reconstruction des déclencheurs n'est pas prouvée (fixture sans automation valide).
- **Retour** : `espace ramener` n'existe pas encore ; `espace degeler` refuse un espace placé.

## Droits à accorder (superutilisateur, une fois)

```
CREATE ROLE notifuse_deplace LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT CONNECTION LIMIT 2;
GRANT CONNECT ON DATABASE notifuse_partagee TO notifuse_deplace;
GRANT SET ON PARAMETER session_replication_role TO notifuse_deplace;
```
Puis `sharedschema.GrantAppRole(ctx, proprietaire, "notifuse_deplace")`. Le propriétaire de la base dédiée peut
`ALTER DATABASE` (gel, dégel).

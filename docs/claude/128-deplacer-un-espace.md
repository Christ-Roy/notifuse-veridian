# 128 · Déplacer un espace, et le ramener (base dédiée ↔ base partagée)

> **PIÈGE EN TÊTE (Robert / coordinateur, 2027-01-01). Lire avant toute requête sur la base partagée.**
> Le propriétaire de production (`notifuse`) n'est NI superutilisateur NI `BYPASSRLS`, et les tables de la base partagée sont
> en `FORCE ROW LEVEL SECURITY` : sans `app.workspace_id` dans la session, il lit ZÉRO ligne, SANS erreur. Un export vide,
> une comparaison 0 contre 0 et un basculement sur une base vide paraîtraient alors des succès. Le gel, lui, ne verrait
> aucun envoi `processing`.
> Règles : toute donnée d'un espace passe par `avecEspace` (transaction + `SET LOCAL` de l'identifiant validé et cité, `poserEspace` ; pas de `set_config`, que le rôle de déplacement ne reçoit pas) ; les objets hors RLS (registre,
> gel, catalogue) par `avecProprietaire`. Aucune requête directe sur le propriétaire ailleurs : le test
> `TestSharedmoveNePasteAdminNu` le vérifie. Avant toute bascule, la visibilité est contrôlée (`verifierVisibilite`) : le
> propriétaire et la porte doivent compter pareil, table par table, et un espace vide n'est jamais un succès.
> Les essais utilisent `monde.proprio` (propriétaire sans superutilisateur) ; `monde.admin` ne sert qu'à juger.

Outil : `cmd/espace` (paquet `internal/veridian/sharedmove`). Conception : `119-base-partagee.md`.
Statut : aller (`deplacer`) prouvé par lots ; retour (`ramener`, `nettoyer`) en cours de preuve : voir « Ce qui n'est pas prouvé ».

## Le geste, depuis le bastion

```
python3 scripts/base-partagee/espace.py staging ramener  <espace>     # puis : nettoyer
python3 scripts/base-partagee/espace.py staging droits -              # une fois, puis après chaque nouvelle table
```
L'outil est dans l'image (`/app/espace`) et prend ses connexions dans les réglages de l'application. Le rôle `notifuse_deplace` n'a de mot de passe
que pendant le geste (au hasard, deux heures, vérificateur SCRAM), puis il est refermé. L'archive reste dans le volume privé du conteneur et y est effacée.

## Commandes

```
espace exporter  <espace> <archive> [--partagee]   # 0600, chemin absolu, hors /tmp, hors dépôt
espace restaurer <espace> <archive> [--reprendre]  # espace vide dans la base partagée
espace comparer  <espace> [--archive-partagee]     # 0 identique · 1 différent · 2 non abouti
espace deplacer  <espace> <archive>                # dédiée → partagée : bail, gel, copie, contrôles, bascule
espace degeler   <espace>                          # lève le gel d'une base dédiée ; refuse un espace placé
espace ramener   <espace> <archive>                # partagée → dédiée : voir la marche à suivre
espace nettoyer  <espace>                          # retire les lignes partagées d'un espace ramené
```

Connexions par variables, jamais par argument, jamais affichées :

| Variable | Rôle |
|---|---|
| `ESPACE_DEDIEE_DSN` / `ESPACE_DEDIEE_ADMIN_DSN` | base dédiée (lecture) / propriétaire (gel, dégel) |
| `ESPACE_PARTAGEE_DSN` | base partagée, rôle `notifuse_deplace` (jamais `notifuse_app`) |
| `ESPACE_ADMIN_DSN` | base partagée, propriétaire |
| `ESPACE_SYSTEME_DSN` | base système (placement, bail, état du retour) |
| `ESPACE_CLUSTER_DSN` | maintenance du cluster (`sslmode` requis, droit de créer des bases) — `ramener` seulement |
| `ESPACE_BASE_CANONIQUE` | nom canonique de la base dédiée, `…_ws_<espace>` — `ramener` seulement |

## Marche à suivre : ramener un espace (préproduction)

Prérequis : l'espace est placé dans la partagée (`veridian_espace_partage`, `etat = 'actif'`) et aucun déplacement
ni retour ne le tient (pas de bail valide). Aucun client réel n'est concerné tant que la préproduction n'est pas
le seul banc.

1. Lire l'état avant tout geste :
   `SELECT etat FROM veridian_espace_partage WHERE workspace_id = '<espace>';` → doit rendre `actif`.
   `SELECT echeance FROM veridian_espace_bail WHERE workspace_id = '<espace>';` → vide, ou échu.
2. Choisir le chemin de l'archive : absolu, fichier 0600, hors `/tmp`, hors dépôt. Il est créé par l'outil.
3. Lancer, avec les variables de la table ci-dessus :
   ```
   ESPACE_BASE_CANONIQUE=notifuse_ws_<espace_avec_underscores> espace ramener <espace> <archive>
   ```
   Sortie attendue : `ramené : base notifuse_ws_… ; ancienne base conservée : "…" (N octets).` Code 0.
   Code 2 : non abouti. Rien n'est jugé, relancer la même commande reprend (voir « Reprise »).
4. Contrôler la bascule :
   - `SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = '<espace>';` → `0`.
   - `SELECT has_database_privilege('public', 'notifuse_ws_<espace>', 'CONNECT');` → `false`.
   - La base `notifuse_ws_<espace>` existe et répond (connexion propriétaire) : c'est la nouvelle base, en lecture/écriture.
   - Si une ancienne base existait, elle est renommée `notifuse_archive_<espace>_<AAAAMMJJHHMM>` (suffixe `_2`… si la
     même minute en a déjà une) et reste gelée. Elle n'est jamais supprimée par l'outil.
5. Nettoyer la partagée (obligatoire avant tout nouvel aller) :
   `espace nettoyer <espace>`. Il retire le gel partagé puis les lignes copiées, puis le résidu. Il refuse si l'espace
   est placé, ou tenu par un bail ou un retour. Sans résidu, il ne fait rien. Il exige la copie comparée clé par clé au retour :
   elle porte une marque (`COMMENT ON DATABASE … 'retour verifie <espace> <lignes>'`) qui suit le renommage ; une base refaite ou
   restaurée par `pg_dump` ne l'a pas, et le nettoyage refuse. Jamais un décompte de lignes : l'espace vit depuis (une file se vide).
6. Vérifier : `SELECT COUNT(*) FROM veridian_espace_gel WHERE workspace_id = '<espace>';` → `0` ;
   `SELECT COUNT(*) FROM veridian_espace_residu WHERE workspace_id = '<espace>';` → `0`.
7. Archive : après vérification côté client, supprimer le fichier d'export et, à part, décider de l'archive
   `notifuse_archive_…` (l'outil ne la supprime pas).

Un aller ultérieur de cet espace (`espace deplacer`) refuse tant que le résidu est là (`ErrResidu`) : c'est le signal
de lancer `espace nettoyer` d'abord.

## Ce que fait le retour, dans l'ordre (chaque étape est écrite dans `veridian_espace_retour`)

1. Bail (5 min, prolongé pendant le travail) puis gel partagé (`veridian_espace_gel`, jeton du gel = jeton de la copie).
2. Base temporaire `notifuse_retour_<espace>`, construite par le chemin normal (`CreerBaseNommee`) : fermée à PUBLIC,
   schéma et migrations.
3. Export de la partagée (délai de lecture posé dans la transaction), restauration, clés étrangères, comparaison par clé
   (doit rendre « identique »), déclencheurs dédiés reconstruits.
4. Ancienne base canonique, s'il y en a une : renommée en archive (nom écrit avant le renommage).
5. Base temporaire renommée au nom canonique ; contrôles : PUBLIC fermé, aucun réglage hérité.
6. Bascule : retrait du placement, du bail et de l'état, et inscription du résidu, dans UNE transaction. Un COMMIT en
   erreur se relit sur le placement : retiré = basculé (le gel partagé reste) ; présent = erreur ordinaire ; illisible =
   code 2, rien n'est touché.

## Reprise et échec

- Erreur ordinaire, à n'importe quelle étape (avant la bascule) : le gel partagé est levé et l'état effacé. La copie est
  périmée ; le passage suivant recommence depuis le début.
- Outil mort : le gel et l'état restent. Après expiration du bail, `LeverGelsPartagesEchus` lève le gel d'un espace
  encore partagé et efface l'état : un espace ne reste jamais gelé pour toujours.
- Reprise : seulement dans le MÊME gel (la ligne de gel porte le jeton de la copie). Sinon : recommencer.
- Restauration vers le dédié (`Options.Dediee`) : la partagée ajoute `workspace_id` à toutes ses tables, y compris celles
  qui sont globales en dédié ; ces tables reçoivent les lignes sans cette colonne, vides avant l'arrivée. La comparaison et
  le contrôle des clés étrangères suivent la même règle.
- Bail perdu pendant le retour : la bascule est refusée (`ErrBailPerdu`), rien n'est retiré, le gel reste.

## Effacement d'un espace gelé

- La porte d'effacement (`VeridianSharedEraseRows`, appelée par `sharedspace.Sweep`) refuse d'effacer un espace gelé
  (`ErrEspaceGele`) et rien n'est touché.
- Le propriétaire lève le gel avec `LeverGelEffacement`, seulement pour un espace marqué `efface` ; ensuite l'effacement part
  entièrement, ligne de gel comprise.
- Le rôle applicatif lit la table de gel (sa ligne seulement), n'y écrit jamais.

## Gel et verrous

- Gel d'une base dédiée (aller) : `default_transaction_read_only = on`, fin des sessions, file et campagnes contrôlées
  après le gel ; bail dans `veridian_espace_bail`.
- Gel d'un espace dans la partagée : déclencheur par instruction sur chaque table d'espace, refus SQLSTATE 25006,
  SANS verrou consultatif (décision du coordinateur). Le déclencheur lit la ligne de gel par sa clé. Le gel valide sa
  ligne, attend les transactions virtuelles ouvertes à sa validation (`pg_locks`, comme `CREATE INDEX CONCURRENTLY`),
  vérifie qu'aucun envoi n'est en « processing », et retire le gel au dépassement de `DelaiAttenteGel` (10 s). Le
  propriétaire seul pose et lève le gel ; le rôle applicatif lit sa ligne.
  Aucun droit de plus : `pg_locks` et `pid`/`datname` de `pg_stat_activity` sont lisibles par tous.
  Posé par la transformation (`sharedschema.Transform`) ; seules les tables manquantes reçoivent leur déclencheur, avec
  `lock_timeout` de 2 s, et la politique de lecture du gel n'est créée qu'une fois.
- Mesures du seul déclencheur (`EXPLAIN ANALYZE`, 100 insertions après chauffe, médiane / 95e centile) :
  | Version | Lot | Médiane | 95e centile |
  |---|---|---|---|
  | à verrou consultatif | R6 | 40 µs | 137 µs |
  | à verrou consultatif | R7b | 24 µs | 99 µs |
  | à verrou consultatif | R9 | 28 µs | 42 µs |
  | sans verrou (retenue) | R7b | 19 µs | 51 µs |
  | sans verrou (retenue) | R9 | 28 µs | 77 µs |
  Seuil : 50 µs sur la médiane. Les médianes se valent ; la version retenue a un 95e centile plus bas et ne prend aucune
  place dans la table des verrous.
- La table de gel et la table de résidu ne sont PAS des tables d'espace : exclues du catalogue (export, restauration,
  comparaison, effacement, transformation).

## Câblage à faire (entretien du chef, chaque minute)

- `sharedmove.LeverGelsPartagesEchus(ctx, sys, admin) error` : `sys` = base système, `admin` = propriétaire de la partagée.
  Sans partagée, ou sans table de gel : aucune action, pas d'erreur.
- `sharedmove.LeverGelsExpires(ctx, sys, adm func(base) (*sql.DB, error)) ([]string, error)` : gel des bases dédiées.
- `sharedmove.LeverGelEffacement(ctx, owner, sys, ws) error` : avant l'effacement d'un espace supprimé.

## Garanties

- Restauration : une transaction PAR TABLE (`--reprendre` saute les complètes), `replica` par transaction.
- Clés étrangères : `Orphelins` après copie ; un orphelin fait échouer le déplacement.
- Droit `SET` : au seul `notifuse_deplace` ; `GrantRestore` refuse `notifuse_app`.
- Aucune archive n'est supprimée par l'outil ; les noms d'archive ne commencent pas par `notifuse_ws_`.

## Curseurs `seq`

- Les colonnes à séquence gardent la VALEUR D'ORIGINE (pas de renumérotation). Toute clé unique partagée contient
  `workspace_id` (testé au catalogue).
- Après chaque table, la séquence commune avance au-delà du plus grand numéro importé, par `nextval` seul.

## Ce qui n'est pas prouvé

Verdict des essais, lot `lotV9` (commit `bb2c3aead`) : `sharedmove` 63 verts, 0 rouge ; `sharedschema` 15 verts ; `sharedspace/boot`
61 verts, 1 saut ; les essais d'effacement après ramener (3) passent, et l'essai « ramené puis supprimé » est ROUGE sur le commit
d'avant correctif (`90ecdb293` : `known` faux, l'espace n'entre pas au balayage).

- **Retour en préproduction, avec les comptes de la production (02/01/2027)** : ramené en 8 s, mêmes contacts, listes et modèles par clé, rôle refermé.
- **Retour** : `ramener` prouvé par essais d'outil tué à chaque étape, COMMIT ambigu, aller-retour-aller, voisin qui écrit
  pendant le retour, bail perdu. Un bail trop court sous machine lente refuse la bascule (voulu), il ne la fait jamais passer.
- **Effacement d'un espace ramené puis supprimé** : prouvé. `sharedspace.Erase` pose la marque si un résidu existe ; le gel
  d'effacement est levé, les lignes partent, le contrôle propriétaire compte zéro, puis le résidu est retiré. Le voisin reste intact.
  Le câblage dans `internal/app/veridian_shared.go` compile et passe `go vet`, mais n'a pas d'essai de bout en bout.
- **Worker et envoi : NON PROUVÉ, et un défaut réel identifié.** Sous gel, `MarkAsProcessing` est refusé avant le SMTP (voulu).
  Mais si `MarkAsSent` est refusé après le SMTP (gel posé pendant l'envoi), le worker journalise et s'arrête ; la ligne reste
  `processing` et la reprise après deux minutes la renvoie. Un mail peut donc partir deux fois. Correctif à concevoir : laisser
  les transitions `processing` → `sent|failed` passer sous gel, et faire attendre le gel que ces lignes soient écrites.
- **Réception MX : NON PROUVÉE.** Un mail reçu pendant le gel doit répondre 4xx. Le serveur transmet l'erreur de la base : à
  vérifier par essai sur la vraie réception (`pkg/smtp`, `pkg/smtp_bridge`), il faut une réponse temporaire (451), jamais 5xx.
- **Relève IMAP** : le curseur s'arrête avant le message dont l'ingestion échoue (`internal/veridian/mailbox/syncer.go`). Reste à
  prouver que le gel fait échouer l'ingestion au lieu de la réussir en silence.
- **Automations** : la reconstruction des déclencheurs n'est prouvée que sur la fixture de la suite.
- **Coût du gel** : `TestMesureCoutGelParInsertion` (seuil médiane 50 µs) : 13 à 29 µs selon le lot.

## Preuves en place (02/01/2027, fiche 128)

- **Gel partagé en deux temps** : vidange (prise en charge refusée, le reste s'écrit), grâce de 5 s, puis phase gel ; retour
  arrière sans perte. Vert : 5 essais ciblés et la régression complète. Rouge : phase ignorée, déclencheur de prise absent,
  attente de la file retirée (gel posé pendant l'envoi, échec à 62 s).
- **Worker réel, gel pendant un SMTP de 8 s** (`sharedspace/boot`, `TestGelEnvoiEnVol_BoutEnBout`) : vert. Rouge : attente
  de la file retirée (le marquage est refusé pendant le gel).
- **Gel dédié** (`geler`) : grâce de 5 s sous le verrou. Vert. Rouge : grâce retirée (l'historique d'après envoi est refusé).
- **Réception** : `mxgate` répond 451 à toute erreur de rangement. Vert : `TestStockageEnLectureSeuleRepond451`. Rouge : 451
  remplacé par 550 dans la seule branche de rangement.
- **IMAP sous gel** : gel SIMULÉ par un déclencheur 25006 (même code que le gel réel, sans sa table). Vert. Rouge : curseur avancé
  sur le message non rangé.
- **Câblage de l'entretien** : `LeverGelsEntretien` lève le gel au bail échu ; `internal/app` appelle cette seule fonction.
  Vert. Rouge : levée des gels partagés retirée. Build et vet de `internal/app` OK.

**Limites restantes** : le gel IMAP n'est pas le vrai gel partagé (pas de table de gel dans ce banc) ; la réception est prouvée
par une erreur 25006 injectée, pas par le déclencheur réel ; les chemins d'envoi hors file du tableau ci-dessous ne sont
pas corrigés (décision à prendre).

## Envois hors file : ce que le gel leur fait

Inventaire des appels de `SendEmail` hors de la file (code lu le 01/01/2027, point 2 de la consigne). Sous gel (phase
« gel »), toute écriture de l'espace est refusée (25006) ; en phase « vidange », seule la prise en charge de la file l'est.

| Chemin | Ordre envoi / écriture | Sous gel | À signaler ? |
|---|---|---|---|
| `email_service.SendEmail` (transactionnel, liste, relance) | historique AVANT l'envoi | l'écriture est refusée, rien ne part : erreur rendue à l'appelant | non, sûr |
| `broadcast/message_sender` (diffusion) | envoi via `email_service`, historique séparé après | l'envoi échoue avant le SMTP ; l'erreur alimente le disjoncteur du profil | **oui** : un gel compte comme panne du profil, le disjoncteur peut s'ouvrir après le dégel |
| `smtprelay/relay` (soumission SMTP) | envoi PUIS historique | le mail part, l'historique est refusé et seulement journalisé | **oui** : mail parti sans trace pendant le gel (pas de double envoi) |
| `boxsend` (envoi depuis une boîte) | envoi PUIS historique PUIS copie « envoyés » | idem relay : mail parti, historique et copie perdus, journalisés | **oui** : même perte de trace |
| `veridian_reply_forward` (transfert de réponse) | envoi, sans écriture dans l'espace | pas de refus de base | non |

Aucune de ces corrections n'est faite ici : elles touchent les chemins d'envoi, et la décision revient au responsable
(« un envoi direct dont l'historique serait refusé par le gel est à signaler, pas à corriger sans en parler »).

## Droits à accorder (superutilisateur, une fois)

```
CREATE ROLE notifuse_deplace LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT CONNECTION LIMIT 2;
GRANT CONNECT ON DATABASE notifuse_partagee TO notifuse_deplace;
GRANT SET ON PARAMETER session_replication_role TO notifuse_deplace;
```
Puis `sharedschema.GrantAppRole(ctx, proprietaire, "notifuse_deplace")`, après la transformation (la table de gel doit
exister pour recevoir sa lecture). Le propriétaire de la base dédiée peut `ALTER DATABASE` (gel, dégel).

## Une session qu'on ne peut pas couper (02/01/2027)

Le propriétaire n'a pas le droit de couper le nettoyage automatique de PostgreSQL (il passe chaque minute) ni une session de superutilisateur (sonde
du cluster). Le renommage abandonnait à la première : 2 échecs sur 10 avec un nettoyage chaque seconde, 0 sur 20 depuis.

- **Retour** : il attend `DelaiRenommage` (30 s), puis abandonne. L'espace reste dans la partagée, le gel est levé, un second passage aboutit.
- **Gel d'une base dédiée** : strict. Une session qu'on ne peut pas couper pourrait écrire : refus, et la base est rouverte.
- Critère : `usesysid IS NOT NULL`. Pas `backend_type`, que PostgreSQL cache pour les sessions des autres.

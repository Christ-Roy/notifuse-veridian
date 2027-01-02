# 119 · Base partagée : un seul schéma, deux placements (conception validée le 25/12/2026)

## Pourquoi
Robert, 25/12/2026 : « on pourrais faire du vrai multitenant sans créer de nouvelles connection ce serais plus propre et
plus simple à scaler on va vraiment faire exploser le saas prochainement ». Aujourd'hui, une base PostgreSQL par espace
(`notifuse_ws_<id>`) : une connexion gardée par espace et par copie bloque vers 45 espaces, et une base vide coûte
environ 13 Mo et 0,39 cœur pour 500 bases (mesures de l'infra). Le Notifuse d'origine (version du 07/12/2026) garde ce
modèle : rien à reprendre, sauf la création de groupe dédoublonnée (singleflight), le cache des identifiants inconnus
et le verrou de migration entre copies (`d693563e2`).

## Décision (infra, 25/12/2026) : A, tables partagées et sécurité par ligne
- B (un schéma par client) est écarté : 5 000 clients × 52 tables ≈ 260 000 tables, un million de relations avec les index.
- **Un seul schéma, deux placements** : la base partagée et une base dédiée ont les MÊMES tables, clés, politiques RLS et
  le même code. Une ligne de réglage dit où vit un client (partagée par défaut ; dédiée pour un très gros client). Un
  seul SQL à maintenir. La fin du chantier, c'est « plus aucune base à l'ancien schéma », pas « plus de base dédiée ».
- **Un seul outil** déplace un client, l'exporte et le restaure (`COPY … WHERE workspace_id`), prouvé par comparaison par clé.

## Relevé du code (25/12/2026, grep et script)
- 238 appels qui obtiennent la base d'un espace, 56 fichiers (≈186 amont dans ≈30 fichiers, 52 Veridian). Ils reçoivent
  un `*sql.DB` en autocommit : un enrobage doit poser `SET LOCAL app.workspace_id` dans une transaction.
- 52 tables d'espace : 16 ont `workspace_id`, 36 non, et leurs clés n'ont pas de client (`contacts(email)`, `lists(id)`,
  `message_history(id)`, `email_queue(id)`…). Parmi les 16, 9 ont une clé sans `workspace_id`.
- 85 `ON CONFLICT` (plusieurs sur une clé sans client), 215 `JOIN`, 11 CTE, 13 déclencheurs et 14 fonctions plpgsql
  (aucune `SECURITY DEFINER`), un déclencheur créé par automation (`automation_postgres.go:525-550`).
- Verrous de session : leader (`pg_try_advisory_lock`), `workspace_lock.go`, `veridian_workspace_drop.go`. Le verrou du chef
  garde une connexion dédiée ; les verrous par espace passent en `pg_advisory_xact_lock`.

## Règles de la RLS
- `workspace_id NOT NULL DEFAULT NULLIF(current_setting('app.workspace_id', true), '')` : la plupart des INSERT ne changent pas.
- Politique : `workspace_id = NULLIF(current_setting('app.workspace_id', true), '')`. Après un `SET LOCAL`, une
  connexion réutilisée rend une chaîne VIDE et non NULL : les deux cas sont refusés (piège a, testé).
- `ENABLE` + `FORCE ROW LEVEL SECURITY` ; rôle applicatif ni propriétaire ni `BYPASSRLS`. Sans contexte, aucune ligne.
- Les ouvriers multi-clients (file, planificateur, relève IMAP, ramasse-miettes) passent par un rôle dédié et audité,
  jamais par le rôle applicatif.
- Aucune transaction ouverte pendant un envoi SMTP ou un appel HTTP : `idle_in_transaction_session_timeout` court, et
  un test (piège b).
- Plans des dix requêtes les plus lourdes comparés avec et sans RLS (LIKE, JSON : piège c).
- Clés globales : tout devient propre au client, sauf la pause MX, séparée en deux : ce que l'hébergeur dit de NOTRE
  adresse d'envoi (commun) et ce que décide un client (à lui). Aucun frein nouveau sur les envois de Robert.

## Les cinq risques
1. **Contexte oublié** : fuite entre clients. Parade : FORCE RLS, fail-closed, et un test qui tente la fuite en lecture
   et en écriture sur chacune des 52 tables, au pre-push et en CI.
2. **Ouvriers multi-clients** : le chemin entre clients est un rôle dédié et audité.
3. **Clés et ON CONFLICT** sur les grosses tables (`message_history`, `contact_timeline`, `email_queue`) : expand et
   contract, remplissage par lots. Un ON CONFLICT oublié crée des doublons entre clients sans erreur.
4. **Clés globales qui changent de sens** : `message_attachments(checksum)` (existence d'un fichier devinable),
   `veridian_mx_pause(mx_suffix)`, `veridian_idempotency_keys`, `veridian_action_jti`.
5. **Effacer et restaurer UN client** : `DROP DATABASE` disparaît. Effacement par lots sur 52 tables, export et
   restauration par `COPY … WHERE workspace_id`, prouvés.

## Étapes
1. Ce qui sert dans les deux cas : les entrées réexaminées en boucle (échelle de réveils, `veridian_wake_ladder.go`),
   puis l'échéancier et l'équité entre clients.
2. L'enrobage de contexte sur les 238 sites, encore sur les bases séparées : aucun changement visible, prépare A.
3. Le schéma partagé : colonnes, clés composites, politiques créées, test de fuite. **Écart du 01/01/2027 :** les bases
   existantes ne sont PAS modifiées (ni clé, ni réécriture, ni verrou sur les grosses tables des clients). Seule la base
   partagée a ce schéma, produit depuis le schéma actuel ; un espace en change au moment de son déplacement.
4. Les nouveaux inscrits naissent dans la base partagée.
5. Les espaces existants migrent un par un, les plus petits d'abord, comparaison par clé avant et après, jamais
   pendant une campagne en cours.
6. Contract : plus aucune base à l'ancien schéma.
Arrêté : le réglage fin des connexions par espace. À corriger en passant : `garde-pause-mx` et
`notifuse-staging-notifuse` en `placement: { role: lot }`.

## Avant l'ouverture de l'offre gratuite
Test de fuite en CI, restauration d'un client prouvée, effacement par lots mesuré, fusibles de quota par client,
budget de connexions réécrit et mesuré, migration de volume répétée sur une copie.

## Étape 1 bis : dépilage borné (25/12/2026)
- Avant : `fetchPendingFairQuery` classait TOUTES les entrées échues d'un espace, un EXISTS sur message_history par
  ligne, à chaque tour. greenbeamcraft (15 364 entrées, 13 222 échues) : 121 tx/s, 48 000 lignes lues par seconde.
- Après : un vivier par séquence (`source_id`), ses `veridianFetchPoolSize(limit)` (4 lots, 50 à 500) plus anciennes
  échéances et autant de neuves, par les index V100 (`idx_email_queue_source_due`, `_new`). Le classement équitable
  (fiche 58) ne porte que sur ce vivier.
- Mesuré sur la base d'essai `notifuse-charge` (EXPLAIN ANALYZE, schéma de prod, données synthétiques) :
  volume réel 205 ms / 31 630 blocs → 21 ms / 2 613 ; dix fois plus 2 390 ms / 448 115 blocs → 219 ms / 30 414.
  Mêmes lignes rendues, 30 séquences servies sur 30. Un premier essai avec un vivier commun n'en servait que 3 : refusé.
- Ouverture de fenêtre : chaque entrée garde un décalage stable de 0 à 20 min (`veridianWindowOpeningSpread`), au lieu
  que 14 000 se réveillent à la même seconde.
- Une part par espace existe déjà : une base et un lot par espace, en parallèle sous `WorkerCount` (worker.go).

## Étape 2 : le contexte sous la porte commune (01/01/2027)
Robert, 01/01/2027 : « je comprend pas ce que attend notifuse pour qu'il face du vrai multitenant scalable on attend la
catastrophe pour réagir ? ». Mesuré ce jour : 35 espaces, 57 tables d'espace, 227 appels, tous par `GetWorkspaceConnection`.
- Le contexte ne se pose pas site par site : `internal/veridian/tenantdb` le pose **sous** le `*sql.DB` rendu. Aucun site
  modifié, aucun oubli possible.
- **Coût mesuré d'abord** : Mail est à 5 à 9 ms de sa base principale (pointes au-delà de 40 ms). Une transaction par
  requête (`BEGIN`, `SET LOCAL`, `COMMIT`) ajoutait deux allers-retours, soit 10 à 18 ms : écrite, testée, abandonnée.
  - Base dédiée : la connexion ne sert qu'un espace et naît avec (`WithContext`, réglage dans le DSN). Coût nul.
  - Base partagée : `Pool.Workspace` rend un `*sql.DB` sans connexion à lui ; une vraie connexion est empruntée le temps
    d'une requête ou d'une transaction, et mise à l'espace par `SET` seulement si elle en portait un autre. Au plus un
    aller-retour, aucune transaction ouverte pendant une lecture (piège b sans objet). Le contrat de coût est un test.
- **Le réglage vit donc sur la SESSION, plus sur la transaction** (écart avec la règle « SET LOCAL » plus haut). Ce qui le
  rend sûr : l'espace porté est retenu dans le même objet que la connexion, le pool nu n'est jamais rendu, un réglage
  refusé ou une connexion abîmée la fait jeter. 🔴 **Jamais de répartiteur en mode transaction** (PgBouncer, Pooler CNPG)
  devant cette base : il ferait passer la session du serveur d'un client à l'autre sans que la porte le sache.
- Interrupteur `VERIDIAN_TENANT_CONTEXT=on` (valeurs k8s) pour les bases dédiées : retour en arrière sans nouvelle image.
- Relevé du 01/01/2027 : aucun `CONCURRENTLY`, `LISTEN` ni `VACUUM` à l'exécution ; les verrous de session (chef, création
  et suppression d'un espace) vivent sur la base système ; 178 boucles de lecture relues, aucune n'envoie ni n'appelle une API.
- Limite réelle : 25 espaces vivants sur 35 (10 supprimés ne tiennent rien). 50 connexions par exemplaire, moins 6 système
  et 2 libres : 42 espaces vivants. Secours : 65 par exemplaire et 195 au rôle, ensemble (57 espaces).
- **`ON CONFLICT`** (demande de l'infra, 01/01/2027 : aucune réécriture de SQL à la volée). Une requête d'espace écrit
  `ON CONFLICT ON CONSTRAINT <nom>` : même nom dans les deux schémas, seules les colonnes de la contrainte changent. 32
  requêtes et fonctions converties, noms vérifiés identiques dans les 36 bases de production. Deux visaient un index unique
  partiel (`veridian_mail_message`) : `ON CONFLICT DO NOTHING` sans cible, puis un `UPDATE` pour la capture. Garde :
  `internal/veridian/tenantdb/onconflict_test.go`, qui refuse toute cible en colonnes sur une table d'espace.

## « Client + domaine + sortie » : aucune clé à changer (01/01/2027)

Demande de l'infra (`veridian-cluster/docs/MTA.md` § 7) : 16 domaines par IP, un domaine peut avoir 2 IP. `sortie` : texte stable
`^[a-z0-9-]{1,32}$`, jamais l'adresse IP, `defaut` pour l'existant.
- **Plafond du jour** : dans `veridian_daily_quota_counters`, `sender_domain` porte la PORTÉE du compteur (domaine, profil, séquence selon
  `quota_kind`). Le plafond par sortie sera une portée de plus (`quota_kind = 'sortie'`, portée `domaine|sortie`), réservée EN PLUS de
  celle du domaine, qui reste le total toutes sorties confondues. Une deuxième IP ne double donc rien.
  Les deux réservations réussissent ensemble ou pas du tout : un envoi refusé par le domaine ne consomme pas la sortie (infra, 01/01).
- **`veridian_sending_domain`** (base système, pas la base partagée) porte la clé DKIM du domaine : une ligne par sortie ferait deux clés,
  donc un DNS de plus chez le client. Les sorties d'un domaine iront dans une table à part (espace, domaine, sortie).
- **Le fil garde sa sortie** : une colonne sur l'envoi et sur le contact, ajoutée avec le branchement du moteur.
- **Garde** : `sharedschema/sortie_test.go` lit toutes les clés uniques au catalogue et rougit sur une clé neuve à domaine sans sortie.

## Ouvrir la base d'un espace à la main (01/01/2027)

- **Jamais `notifuse_ws_<id>` en dur** : un espace placé n'a pas cette base. Préproduction : `scripts/e2e/base_espace.py` lit le placement et
  prend l'identité de `notifuse_app` avec le contexte de l'espace. L'administrateur ignore la protection par client : sa requête toucherait tous les espaces.
- **Avant le premier espace partagé en production** : les tâches `~/all-cron/notifuse/` lisent encore `notifuse_ws_<id>`. `boites-refusees.sh` le fait
  pour TOUS les espaces vivants (elle dirait « illisible ») ; `doublons-*`, `pieges.py`, `reserve-prospects.py`, `reclasser-refus.py` à relire aussi.
- Scripts morts depuis la sortie de Nomad et de Docker (à retirer) : `cold-cap-par-infra.sh`, `cold-warmup-total.sh`, `gmail-multi-profile-sink.sh`, `reponse-recue-staging.py`.

## La garde des requêtes, et le rôle fermé (01/01/2027, relecture de l'infra)

- **La porte n'accepte que ce qui est permis** (`tenantdb/refuse.go`) : une seule instruction par appel, qui commence par SELECT, INSERT, UPDATE, DELETE, WITH ou
  VALUES ; en transaction, les points de sauvegarde et `SET LOCAL lock_timeout | statement_timeout`. Tout le reste est refusé avant l'envoi. Un besoin neuf
  s'ajoute à la liste, avec son essai : jamais un contournement par le propriétaire.
- **Second verrou dans PostgreSQL** (`scripts/base-partagee/creer.sql`, rejouable, en administrateur) : `notifuse_app` perd `set_config`, les fonctions qui exécutent
  un texte SQL, l'usage de plpgsql (`DO`), les tables temporaires, et la vue des requêtes en cours ou passées (`pg_stat_activity`, `pg_stat_statements`), qui montre
  celles des autres espaces : ils partagent le même rôle. Retiré à PUBLIC, rendu au propriétaire. Mail refuse de préparer la base tant que ces
  droits restent (`sharedschema.RoleFerme`) : **condition de l'allumage**, outillée.
- **Limite connue** : PostgreSQL ne sait pas interdire à un rôle un `SET app.workspace_id`. Seule la porte l'arrête, d'où une instruction par appel.
- **Contrôle** : `scripts/base-partagee/controler.sh <commande psql>`, lecture seule, sortie 0 / 1 / 2. À jouer après `creer.sql` et après TOUTE restauration.
  Vu rouge (11 écarts) puis vert en préproduction le 01/01.
  Il voit aussi une règle qui laisse écrire chez un autre (`WITH CHECK`) et une fonction `SECURITY DEFINER` que le rôle peut appeler (relecture de l'infra) :
  chacun vu rouge dans une base jetable.

## Épreuve en préproduction

`python3 scripts/e2e/file-equitable.py` : six gros espaces lents et un petit ; l'attente de chaque mail du petit, le débit exact des gros, aucun doublon. 01/01 :
0,7 s en médiane, 2,3 s au pire. En production, `VERIDIAN_QUEUE_ROUNDS: lot` garde l'ancienne boucle tant que la ligne est là.

`python3 scripts/e2e/base-partagee.py` : 200 naissances sans base neuve, isolement par l'API, gros voisin (100 000 contacts), pic de connexions, disparition sans reste. Sortie 0 / 1 / 2. Aucun mail. Jamais contre la production.

## Retour arrière

- **Choisir qui y naît** (`VERIDIAN_SHARED_NEW`) : une liste `id,prefixe*` pour un espace d'essai, ou `on` pour tous les nouveaux. Une liste mal saisie n'ouvre à personne.
- **Éteindre les naissances** (`VERIDIAN_SHARED_NEW`) : les espaces suivants ont leur base ; ceux déjà nés restent dans la base partagée et y marchent,
  leur place est en base (`veridian_espace_partage`).
- **Ne jamais retirer `VERIDIAN_SHARED_DB` tant que des espaces y vivent.** Sans ce réglage, l'application refuse de démarrer, et aucune connexion ne
  crée de base à un espace partagé (`VeridianRequireDedicated`) : elle serait vide.
- **Une image d'avant le lot D ne connaît pas la base partagée** et créerait cette base vide. Première naissance en production : seulement après une
  promotion de plus que le lot D, pour que l'image précédente la connaisse.
- **Ramener un espace dans une base à lui** : sens inverse de l'outil de déplacement (fiche 128). À prouver en préproduction avant la première naissance.

## Ce qui peut gêner les voisins

- **Jamais un verrou de table entière** : il arrête tous les clients. La file et la suppression d'un profil d'envoi prennent un verrou consultatif par
  espace (`veridian_queue_lock.go`) ; `TestVerrousDeTable_TousConnus` fait rougir tout nouveau `LOCK TABLE`.
- **Chemins hors web** (file, relève, séquences, webhooks, campagnes, exports, réponses, segments) : `chemins_hors_web_test.go`, deux espaces aux mêmes
  identifiants, et chaque chemin se trahit quand la protection est retirée.
- **Toute ouverture de connexion est recensée** dans ce même fichier (`ouvreurs`), avec sa raison.
- **Attente d'une connexion** : les connexions sont communes, un plafond trop bas ralentit tout le monde sans erreur. Chaque exemplaire écrit chaque
  minute le nombre d'emprunts qui ont attendu (`attentes`, `attente_moyenne_ms`), en avertissement au-delà de 250 ms, rien si personne n'a attendu.

## Voisins : ce qui a été prouvé et corrigé (02/01/2027)

Essais PostgreSQL réels (`tests-pg.sh`), un gros espace contre un petit. Voir `tenantdb/shared_test.go` (`TestVoisins_*`) et `folders/store_test.go`.

| Cas | Avant | Après | Correction |
|---|---|---|---|
| Requête de 8 s chez le gros, le petit lit | attend 8 s (contre-épreuve) | attend < 4 s, requête coupée (`VERIDIAN_REQUETE_TROP_LONGUE`) | `statement_timeout` 30 s posé à chaque session physique |
| Verrou ACCESS EXCLUSIVE tenu ailleurs | attente muette | erreur `VERIDIAN_VERROU_TROP_LONG` au bout de 1 s | `lock_timeout` 10 s ; propriétaire 3 s |
| Lecture du même espace pendant sa transaction (pool à 1) | bloque | `ErrPoolExhausted` au délai | rien à corriger dans le pool : la file n'emprunte plus |
| Douze gros espaces à deux requêtes, le petit lit | attend une requête des gros (contre-épreuve sans réserve) | < 2 s | 2e connexion d'un espace seulement si plus de `max/4` places restent, et `max/4` secondes au plus en tout (comptées à l'accord, 02/01/2027) |
| Verrou de l'arbre des dossiers, deux espaces | s'attendent (clé = genre) | ne s'attendent pas | clé par espace (base dédiée : nom de la base) |

Non prouvé : le verrou de brouillon (`draftai`, clé par espace, essai à écrire) ; le processeur de segments sur PostgreSQL réel (prouvé seulement par ses essais unitaires).

Règles : un client qui tient une transaction n'emprunte plus une seconde connexion dans la file de segments ; un `ALTER` du démarrage rejoue sur `55P03`, jamais sur une autre erreur.

Pas encore mesuré : effacement par lots (`sharedschema/delete.go`), import de 100 000 contacts, recalcul de segment, export.
- **File d'envoi, chacun à son pas** (`internal/service/queue/veridian_rounds.go`) : la boucle de l'amont servait cinq espaces à la fois et attendait
  le plus lent avant de recommencer. Un lot dure jusqu'à 45 s : un petit client attendait les gros, base partagée ou non. Un espace qui dure plus de
  250 ms rend maintenant sa place et continue ; un espace en cours n'est jamais repris en double. Débits, plafonds et ordre inchangés.
  Retour à l'ancienne boucle : `VERIDIAN_QUEUE_ROUNDS=lot`.

## Règles de lot (02/01/2027, relecture)

- **Jamais de point de sauvegarde par contact ou par segment.** Chaque sous-transaction qui écrit consomme un identifiant ; au-delà de 64 par
  transaction, PostgreSQL déborde son cache de sous-transactions et les autres sessions relisent l'historique à chaque instantané. Un
  `RELEASE` ne libère rien. Écrire par lots (`unnest`), un point de sauvegarde au plus par transaction.
- **Une requête par paquet, pas une par contact.** La file traite une correspondance (une sous-requête par segment, contacts en tableau), un
  ajout, un retrait et la sortie de la file. Au-delà de 60 000 paramètres, découper les segments.
- **Un contact fautif ne fait pas perdre les autres** seulement si son erreur ne touche que sa propre ligne : le prédicat est évalué avec
  `AND email = ANY(...)`, et l'essai `TestLotsDeSegments_ContactFautifIsole` le vérifie (`1 / (CASE … THEN 0 ELSE 1 END)`, sans constante).
- **Mesure (banc des durées, 100 000 contacts, 1 000 000 de messages, données synthétiques) :** un paquet de 100 contacts × 10 segments
  prend 0,4 à 0,7 s ; 4 instructions au lieu d'environ 3 100 (une par contact et par segment, avec ses points de sauvegarde).

## La préproduction a le même compte que la production (01/01/2027)

L'app de préproduction se connecte par `notifuse` (ni superutilisateur, ni BYPASSRLS, CREATEDB), comme en production. Avant, `postgres` ignorait la
séparation par client et tous les droits : un outil de retour qui aurait rendu une base vide y était vert.
- `scripts/base-partagee/compte-ordinaire.sh <compte> <psql…>` donne les bases, tables et droits au compte ; rejouable, il ne trouve rien au second passage.
- 🔴 À rejouer APRÈS la bascule de l'app, pas seulement avant : une version installée entre les deux crée ses tables avec l'ancien compte (vu le soir même,
  trois tables dans chaque base, `permission denied`).
- Un script d'épreuve qui crée un objet par `psql -U postgres` refait ce défaut : créer par l'app, ou `SET ROLE notifuse` avant.

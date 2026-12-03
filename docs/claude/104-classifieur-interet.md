# 104. Intérêt des réponses : le classifieur branché (contrat CONTRAT-SERVICE.md v1, 01/12/2026)

**But (Robert)** : une réponse de prospect se trie seule par intérêt (achat, rendez-vous, devis en tête ; refus et
auto-réponses en bas), et le CRM lit la même liste. Le service `veridian-classifieur` fait foi pour le modèle
(`/home/brunon5/veridian-data/classifieur-mail/CONTRAT-SERVICE.md`, taxonomie v3 dans `taxonomie.json`). Ici : la colonne,
le client, le worker, l'API, la console.

## Chemin

    réception (mailbox)  ──>  veridian_mail_message (interest_* NULL)
                                   │ worker, exemplaire LEADER seulement (platform.IsLeader), lots de 32
                                   ▼
                 POST <CLASSIFIEUR_URL>/v1/classify  (Bearer CLASSIFIEUR_TOKEN)
                                   │
                    interest_label / score / probs / model / interest_at
                                   │
              mail.messages.list (sort=interest, interest_min, label) · mail.priorities · console · CLI · MCP

- **Réception jamais bloquée** : le classement est asynchrone. Un service muet ne retarde aucun mail.
- **Éteint** si `CLASSIFIEUR_URL` est vide (aucune erreur, aucun appel).
- Seuls `direction='in'` et `kind IN ('reply_human','reply_auto','other')`, copies exclues (`duplicate_of`), sont classés.

## Code

| Brique | Où |
|---|---|
| Migration Expand | `internal/migrations/veridian/v92_classifieur.go`, SQL `internal/veridian/classifieur/classifsql` (5 colonnes, 2 index partiels) |
| Client, disjoncteur, erreurs | `internal/veridian/classifieur/client.go` |
| Worker, métriques | `internal/veridian/classifieur/worker.go`, `metrics.go` |
| Capacité | `internal/veridian/classifieur/module`, branchée par `internal/app/veridian_mod_classifieur.go` |
| File, écriture, tri, priorités | `internal/veridian/mailbox/interest.go` (+ `store.go` : `sort=interest`, filtres) |
| Routes | `mail.priorities` et options de `mail.messages.list` dans `internal/veridian/mailbox/mailapi/priorities.go` |
| CLI | `mail:priorities`, options de `mail:list` (`notifuse_mail.py`), embarqué par `scripts/veridian/sync-agent-cli.sh` |
| MCP | `mail_priorities` (lecture), `mail_list` accepte `sort`, `interest_min`, `label` |
| Console | pastille `veridian_interest_badge.tsx`, tri par date par défaut (Robert, 03/12), « Par intérêt » sur demande, et « Chauds » dans `veridian_mail_filters.tsx` |

## Règles

1. **Un 400 ou un 413 est toxique** : le lot est coupé en deux jusqu'à l'élément seul. L'élément refusé seul sort de la
   file, marqué `interest_model = 'refus:<code>'`, sans label ni score ; il reste visible (« Non classé »).
   Garde : au-delà de 20 refus seuls d'affilée, l'espace est mis en pause sans marquer (erreur de forme probable).
2. **Un 401, 403, autre 4xx, 5xx, 429 ou une panne réseau ne marque RIEN** : l'espace attend, disjoncteur à backoff
   (30 s, doublé, plafonné à 10 min). Un succès referme.
3. **Leader seulement** (fiche 101) : un suiveur ne classe jamais.
4. **Débit borné** : au plus 4 lots de 32 par espace et par passe, 1 s entre deux lots.
5. **Ordre** : du plus récent au plus ancien ; `sort=interest` trie par score décroissant, puis date (NULL en fin).
6. **Auto-réponse** : label `auto_reponse`, score NULL, jamais dans `mail.priorities`, jamais « chaude ».
7. **`mail.priorities`** : réponses humaines non traitées (`handled_at` NULL), hors auto-réponses, copies exclues ; filtres
   `mailbox`, `since`, `until` ; curseur opaque qui porte le score. Chaque ligne : contact, objet, extrait, label, score, `lien`
   (`/inbox?message=<id>&onglet=conversation`). Contrat stable pour le CRM.

## Pièges

- Le lot de migration s'appelle `Classif` : le registre limite les noms de lot à 8 caractères.
- Le schéma de test partagé `AllSchemaStatements` inclut V92. Le test de backfill de déduplication (schéma d'avant V68)
  applique V92 avant de lister : la liste lit les colonnes d'intérêt.
- `sync-agent-cli.sh` embarque la copie de la source de vérité (skill). Elle contient aussi la section brouillons ; ses routes
  arrivent avec le lot brouillons (V91, poussé avant ce lot).

## Épreuves

- Go unitaire (`go test ./internal/veridian/classifieur/...`) : client (statuts, jeton, ordre, panne/config/refus, lot >32),
  disjoncteur (backoff, plafond, reprise), worker (lots, débit, panne sans marquage, 401 sans marquage, 400 isolé et marqué,
  413, garde des refus en série, leader seul, ordre).
- Go PostgreSQL réel (`VERIDIAN_TEST_REQUIRE_PG=1`) : `interest_pg_test.go` (file, écriture, marquage, tri, filtres,
  pagination par curseur, priorités, auto exclue, copie exclue), `mailapi/priorities_api_test.go` (route, lien, 400 de validation,
  403 pour un autre espace).
- Mutants vus rouges avant restauration : worker non borné, 401 traité comme refus, sans découpage du lot, client 401 en refus.
- Console : `veridian_interest.test.tsx` (pastille, URL, paramètres de liste).

## Preuve en prod (01/12/2026, prod 5f0a773c)

Parcours : 40 réponses du jeu (`/home/brunon5/veridian-data/classifieur-mail/e2e/jeu-e2e.jsonl`) envoyées entre boîtes de Robert,
en réponse à un prospect de test (`[TEST classifieur]`), depuis `robert.brunon@agences-veridian.fr` (compte `agences`) et
`r.brunon@veridian.site` (compte `gmail`). e2e-39 et e2e-40 sont parties en dernier. Tous les messages de test sont marqués traités.

| Mesure | Résultat |
|---|---|
| Accord avec le label attendu | 38/38 (achat 5/5, rdv 5/5, devis 5/5, redirection 5/5, info 4/4, plus_tard 4/4, neutre 4/4, pas_interesse 4/4, auto_reponse 2/2) |
| Ordre de `mail:priorities` | achat 100 → rdv 94-95 → devis 85-87 → info 65-73 → redirection 50 → neutre 18-40 → plus_tard 30 → pas_interesse 0-2 ; auto-réponses absentes |
| Délai `interest_at` − `ingested_at` | 45 entrants depuis 13:00Z : médiane 8 s, p90 16 s, max 33 s, zéro non classé |
| Retard de relevé IMAP | ingestion avec quelques minutes de retard sur les messages (hors worker) |
| Anti-spam | aucun challenge Mailinblack/Xefi dans `mail:priorities` du jour ; challenge → `reply_auto` même sans rattachement |

Pièges relevés pendant la preuve :
- Un contact désinscrit dans Notifuse ne reçoit plus rien (refus de l'envoi, même test) : prendre une autre boîte.
- Le compte Gmail refuse un `--from` d'alias (DMARC) : répondre depuis le compte `agences`.
- Un relevé IMAP peut prendre plusieurs minutes : mesurer le délai depuis `ingested_at`, pas depuis la réception visible.

Non fait ici : les profils `nord-propre-1` et `relai-agences-n2` sont restés en pause (non touchés). Les 23 réponses envoyées
depuis Gmail dorment dans son dossier Envoyés (hors boîte Notifuse).

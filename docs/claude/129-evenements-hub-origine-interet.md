# 129. Événements Hub : origine, message.classified, rejeu administratif

**Pourquoi (Robert, 02/12)** : 19 réponses sur 50 n'arrivaient pas au CRM quand la personne écrivait un nouveau mail au lieu de « Répondre » ;
un « rdv » ou un « devis » ne se voyait pas. Contrat arrêté avec le Hub.

## Contrat

- **message.received**, `data.origine` facultatif : `{mode: "lien"|"dernier_envoi", message_id, occurred_at}`.
  - `lien` : notre envoi rattaché (Message-ID ou sent_ref, comme `originesOf`). Pas de borne de date.
  - `dernier_envoi` : dernier envoi à ce contact, fait AVANT la réception (borne dans l'événement, rejeu compris).
  - Port 25 (`mx:`) : `dernier_envoi` seulement si l'expéditeur est vérifié (`mxauth.FallbackAllowed`, même garde que le repli
    faible). Le verdict est persisté à l'ingestion dans `expediteur_verifie` (V110) : il n'était pas en base. IMAP : toujours.
  - Champ absent s'il n'y a aucun envoi. Jamais d'autre mode, ni adresse, ni contenu.
- **message.classified**, `data = {message_id, interest_label, interest_at}`. Part à la pose d'une étiquette et à chaque changement
  de valeur. Jamais : copie (`duplicate_of`), en-tête Sieve, mail qu'un autre arrivé antérieurement avait déjà signalé (même
  Message-ID : la règle de `message.received` rejouée à la pose, car `duplicate_of` peut être posé après l'insertion).
  Classement refusé (sans étiquette) : rien.
- **Abonnement** : champ facultatif `evenements` sur `POST /api/hub/evenements/abonnement`.
  - Champ absent : la liste d'un abonnement EXISTANT ne change pas ; à la création : `["message.received"]`.
    Liste existante invalide : repart de `["message.received"]`.
  - Liste explicite : elle est appliquée. Éteindre `message.classified` = envoyer `["message.received"]`.
- **Rejeu** : `POST /api/veridian/admin/evenements/rejeu {hub_tenant_id, message_id}` (AdminOrHMAC). Une livraison neuve, vers
  l'abonnement du Hub seulement. Refus : `message_inconnu` (404), `message_sortant`, `copie`, `abonnement_hub_eteint` (409).

## Où

- Contenu, défini une seule fois en SQL : `internal/veridian/evenementshub/evenementshub.go` (`veridian_evh_origine`,
  `veridian_evh_payload_received|classified`, déclencheurs). Migration `internal/migrations/veridian/v110_evenements_hub.go` (lot EvHub).
- Rejeu : `evenementshub/rejeu.go` ; route `organisation/rejeu.go` ; abonnement `organisation/abonnement.go`.
- Ingestion : `mailbox/ingest.go` (`expediteurVerifie`), `store.go`, `model.go`.
- Tests sur PostgreSQL réel : `mailbox/evenements_hub_pg_test.go`, `organisation/abonnement_evenements_test.go`, `migrations/veridian/v110_*_test.go`.

## Livraison (questionnement du brief)

Le livreur (`service/webhook_delivery_worker.go`) traite tout non-2xx comme un échec et réessaie. Délais après échec : 30 s, 1 min,
2 min, 5 min, 15 min, 30 min, 1 h, 2 h, 6 h, 24 h ; `max_attempts` = 10 (déclencheur). `Retry-After` est ignoré : non modifié.
Dans les 10 premières minutes après un 503 : essais à t0, +30 s, +1 min 30, +3 min 30, +8 min 30, soit **5 essais** (nominal ;
la cadence réelle dépend du balayage du worker, non mesuré).

## Prouvé

- Build, `go vet`, format des fichiers touchés : verts.
- PostgreSQL réel, 0 skip : réponse rattachée, nouveau mail, envoi postérieur ignoré, aucun envoi, port 25 vérifié / refusé / absent,
  étiquette posée / changée / reposée, copie, copie non encore marquée, en-tête Sieve, abonnement sans la demande, panne (mail et
  étiquette enregistrés), rejeu avec et sans étiquette, double rejeu, refus, index (plan `EXPLAIN`).
- Sabotages : 16 gardes cassées une à une, 16 rouges. Un test existant de l'abonnement a rougi sur la règle « champ absent » :
  corrigé, vert.

## Non fait

- Commande `notifuse-admin` du rejeu : la skill `~/.claude/skills/notifuse-cli` est hors dépôt. Route exemptée et motivée
  (`scripts/veridian/cli-route-exemptions.txt`), `docs/API.md` régénéré.
- Ligne d'index dans le CLAUDE.md du dépôt : non ajoutée (fichier interdit à cet agent).
- Modes `reference` et `identite` de l'origine : hors contrat, non émis.
- Route HTTP non jouée par requête ; sa logique l'est par les fonctions et le SQL.
- Le Hub doit envoyer `evenements` à chaque appel s'il veut `message.classified`.

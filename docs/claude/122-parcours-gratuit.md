# 122. Parcours gratuit du Hub : 30 envois par jour, `reponse.interessee` (28/12/2026)

**But.** Décisions de Robert du 25/12, écrites dans `veridian-hub/docs/ONBOARDING-IA.md` (elle fait foi) : 30 envois par jour en gratuit,
offre payante proposée après 3 réponses classées « intéressées ». Le Hub compte et arrête la séquence (`automations_pause`) ; Mail tient
le débit et annonce les réponses.

**Portée.** Une séquence qui porte le réglage, dans un espace au plan `free`. Une séquence sans réglage, une campagne, un compte payant ou
provisionné ne sont jamais freinés. C'est la seule limite d'envoi liée au gratuit : aucun volume n'est affiché (fiche 47).

## Plafond du jour

- Réglage : `POST /api/veridian/automations.setDailyCap` (`daily_cap` 1 à 200, `null` ou 0 le retire ; champ oublié = 400), lecture
  `GET /api/veridian/automations.dailyCap`. Outils MCP `automations_set_daily_cap`, `automations_daily_cap` ; CLI `automation:set-daily-cap`,
  `automation:daily-cap`. Table `veridian_automation_daily_cap` (V102, base de l'espace).
- Compte tous les mails de la séquence dans le jour civil de l'espace, relances comprises. Le surplus reste en file.
- Deux points d'appel (`internal/service/queue/veridian_sequence_cap_gate.go`), un module (`internal/veridian/seqcap`) :
  1. début du dépilage : séquence pleine, report d'une heure avant tout rendu ou jeton (`capacity`) ;
  2. juste avant l'envoi : place prise dans `veridian_daily_quota_counters` / `_reservations`, sorte `sequence`, clé = id de la séquence.
     La ligne du compteur est verrouillée : deux envois simultanés ne prennent pas la même place. Rendue comme les autres si un autre
     plafond refuse ou si le relais n'a rien accepté.
- Réglage ou plan illisible : l'envoi continue (fusible). Compteur illisible pour une séquence que l'on sait plafonnée : elle attend 5 min.
- Passage au payant : plus aucun frein au prochain essai (une heure au plus), sans appel du Hub.
- Retour au gratuit : le plafond revient seul, les envois du jour faits en payant comptent. Le total des personnes intéressées, muet en payant,
  repart au Hub en entier (accord du Hub sur le contrat, 28/12).
- **Limite connue** : le client peut retirer le réglage ou créer une autre séquence, il a les droits sur ses séquences.

## `reponse.interessee`

- Vers `HUB_WEBHOOK_URL`, HMAC des événements `tenant.*` (fiche 46). `data` = `automation_id`, `compte`. Jamais d'adresse, d'objet ni de texte.
- `compte` = total d'ENTREPRISES dont une réponse est classée achat, rdv ou devis (vue « Chauds ») : le Hub garde le plus grand, un doublon ou un
  retard ne fausse rien. Même total = même `event_id`.
- **Une entreprise** (`seqcap/entreprises.go`, 02/01/2027) = le SIREN de la fiche contactée (`siren` ou `siret` à l'import, rangé dans
  `custom_json_1` ; `external_id` s'il en est un) ; sans SIREN, le domaine de l'adresse ; sur une messagerie partagée, l'adresse. Trois
  collègues, ou trois messages de la même personne, comptent pour une. Une réponse venue d'une autre adresse compte pour la fiche contactée.
- Rien n'est mis en file : le dû se recalcule toutes les 30 s (exemplaire leader) et `hub_compte` n'avance que sur un 2xx. Une panne, un
  redémarrage ou un Hub muet ne perdent rien. C'est pourquoi `EmitNow` et non `Emit`, qui abandonne après trois essais.
- **Adresse du Hub** : `HUB_WEBHOOK_URL`, en clair dans `deploy/k8s/valeurs-*.yaml`, toujours l'adresse publique. Le 28/12, l'épreuve réelle a montré
  que la préproduction visait un nom disparu (404 sur tous les événements) et la prod `hub-lab`, interne, fermé à app-01 (403) : à deux
  exemplaires, ce que cette copie émettait était perdu. Après tout ajout de nœud, éprouver l'adresse depuis CHAQUE copie.
- **Piège** : la route du Hub répond 200 à un événement qu'elle ne connaît pas. Son traitement doit être en ligne AVANT le premier réglage posé.

## « Lancer » : `POST /api/hub/emailProfiles.activer`

`internal/veridian/activerboite`, signature du Hub. `{ hub_tenant_id, hub_user_id, integration_id }` rend commerciale la boîte que la personne a vue, et
elle seule ; pose du lundi au vendredi, 9 h à 18 h, si ni la boîte ni l'espace n'ont d'heures. Réponse : `adresse`, `usage`, `fenetre`,
`limite_jour` (null : aucune), `deja_active`. La date du premier envoi se lit dans l'outil `sending_quota` (`open_now`, `next_open_at`), toujours à jour ; lancée un samedi, la boîte
écrit à partir du lundi 9 h, et les jours fériés ne sont PAS connus du moteur. Une épreuve qui doit envoyer un week-end règle les heures de l'espace
AVANT de lancer (`settings:set <espace> veridian_sending_window '{"start_hour":0,"end_hour":24}'`). Refus : 404 `tenant_not_found`, `profil_inconnu` · 403 `not_an_admin` · 409 `profil_non_verifie`,
`profil_en_pause`, `profil_transactionnel`, `reponses_non_lues` (avec `replies` : `checking`, `failing`, `none`, même état que `emailProfiles.overview`) · 423 `workspace_suspended`. Deux clics simultanés n'activent qu'une fois. Aucun mail ne part d'ici. Jamais de boîte commerciale d'office (21/12/2026).

## Épreuves

`internal/veridian/seqcap/store_pg_test.go` (PostgreSQL réel) : 40 envois simultanés, 4 déjà partis, 26 places et pas une de plus ; même message, une
place ; hors gratuit, rien. `worker_test.go` : renvoi jusqu'au 2xx, leader seul, contrat sans donnée personnelle.
`TestPreSend_SequencePlaceGivenBackOnlyWhenNothingLeft` : place rendue si rien n'est parti, gardée dans le doute (vue rouge sans la libération).

En vrai, préproduction, puits local, aucun mail dehors : `python3 scripts/e2e/plafond-sequence.py` (plafond 5 sur 8 contacts, passage au payant,
retour au gratuit, total accepté par le Hub).

Essai commun avec le Hub : `python3 scripts/e2e/reponses-interessees.py <espace> <séquence>` range 3 réponses une par une et attend l'accord du Hub.
Accord du Hub (28/12) : à la 3e, pause puis mail au client, chacun une seule fois ; il répond 500 tant que le mail n'est pas parti, nos renvois
(30 s, même `event_id`, appel coupé à 5 s) servent de relance. Une séquence en pause ne les arrête pas : ne jamais filtrer `Due` sur le statut.

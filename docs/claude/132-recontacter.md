# 132 · Recontacter : le prédicat « bloqué » et la levée (VER-329, 01/01/2027)

## Règle
Bloqué = une réponse humaine de confiance existe, ET aucune levée ne couvre la réponse la plus récente, ET la personne
n'a pas d'opposition active. Fonction unique : `VeridianContactReplyRepository.Bloque` (SQL dans
`internal/repository/veridian_contact_reply_postgres.go`). Erreur de lecture = bloqué (l'appelant réessaie, il n'envoie pas).

- Levée : `internal/veridian/recontact/levee.go`, table `veridian_contact_levee` (V112, une ligne par contact).
  Elle enregistre `reponse_vue_le` = la réponse la plus récente au moment de la levée. Une réponse plus récente bloque de nouveau.
- Refus : opposition active → `opposition_active` (409). Aucune réponse rangée dans le signal → `pas_de_reponse` (409).
- Route : `POST /api/veridian/contacts.lever` (droit `automations:write` : personne, IA ou clé d'API).
- Aucune levée n'envoie quoi que ce soit : elle retire seulement le blocage pour la réponse vue.
- `replystop` : une réponse levée a déjà sa ligne dans le signal (la levée l'exige), donc `replystop` ne la reprend pas.
  La date qui compte est celle de la réponse (`received_at`), jamais celle du passage du relèveur.

## Équivalence (preuve de fusion)
Sans levée ni opposition, `Bloque` répond exactement comme `HasReplied`. Le code est même écrit ainsi : le prédicat ne lit la
boîte que si une levée existe. Essai : `internal/veridian/sharedspace/boot/bloque_equivalence_test.go`, pour une réponse
humaine, une humaine reçue par expéditeur seul (port 25), automatique, challenge, ancienne ligne sans type (écrite
directement, `MarkReplied` range « vide » comme humain), rien, mail de confiance sans ligne du signal, mail non fiable.

## reply_branch : erreur de lecture
C'est un AIGUILLAGE, pas une garde. Une lecture en échec rend l'erreur (`handleError` : `retry_count`, `scheduled_at`,
échec ordinaire après `MaxRetries`) ; personne n'est rangé côté « a répondu » par une base muette.
Essais unitaires : `internal/service/automation_node_executor_test.go` (erreur rendue, erreur puis lecture bonne, erreurs répétées).
Essais par le VRAI moteur (`internal/veridian/sharedspace/boot/moteur_erreur_lecture_test.go`) : lecture en échec → `Execute`
rend nil car `handleError` traite l'échec et persiste la tentative (`retry_count` +1, `scheduled_at` repoussé, nœud `rb1`
conservé) ; lecture revenue → la bonne branche ; échecs répétés → au 3e (MaxRetries), `status = failed`, état d'échec ordinaire.

## Date posée, liste, comptage (V113)
- Table `veridian_contact_recontact` (une ligne par contact, date, `pose_par`). Posée et retirée par qui a `message_history:write`, jamais toute seule.
- Filtre unique (`Candidats`, `candidatsSQL`) : personnes qui ont répondu humainement, sans opposition active, et dont la levée
  ne couvre pas la dernière réponse. « Dues » : date posée arrivée (≤ jour). « Sans date » : réponse au motif `plus_tard`.
- `Comptage` = même filtre. Le texte et la suggestion ne sortent que pour qui peut lire les messages.
- Jour par défaut : le jour calendaire courant dans le fuseau de l'espace (`Settings.Timezone`) ; UTC si le fuseau est vide ou
  invalide (`JourDeLEspace`). Un paramètre `jour` explicite prime. Essai : 23 h 30 UTC, espace Europe/Paris → le lendemain.

## Contrat des routes (pour la console)
- `GET /api/veridian/contacts.aRecontacter?workspace_id=&jour=AAAA-MM-JJ` → 200
  `{"jour", "dues":[Item], "sans_date":[Item], "compte":{"dues","sans_date"}}`.
- `GET /api/veridian/contacts.aRecontacter.compte?workspace_id=&jour=AAAA-MM-JJ` → 200 `{"jour","dues","sans_date"}`.
- `POST /api/veridian/contacts.recontacter` `{workspace_id, email, date:"AAAA-MM-JJ"}` → 200 `{"date_posee"}`.
  `{workspace_id, email, retirer:true}` → 200 `{"date_posee": null}`.
- `POST /api/veridian/contacts.lever` `{workspace_id, email}` (`confirme` facultatif, ignoré) → 200 `{"levee":true,"par","par_genre"}`.
- `Item` : `{email, reponse_le, date_posee, pose_par, interet, suggestion?, reponse?, reponse_message_id?}`.
  `suggestion`, `reponse` et `reponse_message_id` ne sortent que si le droit de lecture des messages est accordé (`message_history:read`),
  exactement comme `messages.get` : une clé d'API lit le texte comme une personne.
  La liste est bornée à 200 personnes ; `compte` donne les totaux exacts (requête SQL `COUNT ... FILTER`).
- Refus stables (JSON `{"code","error"}`) : 400 `parametres` / `corps_invalide` / `date` ; 403 `acces` / `droit` ;
  409 `opposition_active` (absolu, pour tous) ; 409 `pas_de_reponse`.
- Droits (décision du 01/01/2027, Robert : Mail se pilote d'abord par IA) : une personne, une IA ou une clé d'API ont les mêmes
  droits, seul le droit compte. Liste, comptage et texte : `message_history:read`. Poser ou retirer une date :
  `message_history:write`. Lever : `automations:write` (lever permet à une séquence d'écrire, d'où ce droit et non
  l'administration). `contacts.annulerOpposition` ne change PAS : une opposition reste une demande légale, à un administrateur.
- Auteur : l'historique garde `par` (identifiant) et son genre `par_genre` ∈ {`personne`, `cle`} (colonnes `par_genre` de V112
  et `pose_par_genre` de V113).
- Aucune route n'envoie de mail. Un essai le prouve : date échue, moteur tournant, zéro envoi.

## Remettre dans une séquence
L'écran appelle `contacts.lever`, puis `automations.enroll`, et lit le `status` de la personne (un 200 ne suffit pas) :
- `enrolled` : un passage a vraiment été créé (relu en base quand la séquence est « une seule fois ») ;
- `already_active` : déjà en cours, y compris quand son mail attend dans la file (`sending`) ;
- `already_done` : séquence « une seule fois » déjà suivie, rien n'est créé. Pour la reprendre au début : `automations.resetContact` ;
- `error` : refus ou lecture en panne. Jamais un second passage à l'aveugle.
Essai sur vraie base : `internal/veridian/sharedspace/boot/inscription_sequence_test.go` (01/01/2027 : la route annonçait `enrolled` sans rien créer).

## Lecteurs de HasReplied (recensés le 01/01/2027)
« Doit bloquer » : lisent `Bloque`.
- `internal/service/queue/veridian_automation_send_guard.go` : garde finale des séquences.
- `internal/service/queue/veridian_broadcast_send_guard.go` : garde finale des campagnes.
- `internal/service/queue/veridian_reply_probe.go` : sonde avant relance.
- `internal/service/veridian_cold_exit.go` (`ColdReplyChecker.Bloque`) : sortie de séquence à chaque tour.
- `internal/service/automation_node_executor.go` : porte `reply_branch`. Erreur = traité comme bloqué (décision de
  la parente, qui remplace le « best-effort » d'avant).

« Affiche ou compte » : gardent `HasReplied` (« a répondu »), n'arrêtent rien.
- `internal/service/veridian_reply_stored.go` : idempotence de l'enregistrement d'une réponse rangée.
- `internal/service/veridian_reply_service.go` (`ProcessInboundMessage`) : idempotence à la réception.
- `internal/service/veridian_reply_service.go` (`HasReplied`) : enveloppe de lecture, conservée.
- `internal/http/veridian_cold_simulate_handler.go` : simulation, affichage.
- `internal/service/veridian_reply_stats_service.go` : compte les réponses (CountRepliedSince, CountHumanRepliedSince).

## Envoi manuel
Un mail écrit à la main (source `mail`) ne passe par aucune de ces gardes : il part malgré un blocage ou une opposition.
C'est voulu (« c'est noté »). La console affichera un avertissement avant d'écrire.

## Preuves
- `internal/veridian/sharedspace/boot/levee_file_test.go` : parcours réel (vraie base, vrai worker de file, faux transport).
  Témoin bloqué ; levée puis envoi ; levée puis nouvelle réponse (rien ne part) ; opposition passe avant la levée ;
  levée sans réponse refusée ; une levée ne libère que sa personne ; `replystop` ne repose pas la réponse levée.
- `internal/veridian/recontact/date_test.go` : règles de la date suggérée.

## Ligne sans type (décision)
`MarkReplied` range une réponse « vide » comme `human` ; une ligne sans type n'existe donc que par écriture directe. `HasReplied`
filtre `reply_type = 'human'` : une telle ligne ne bloque pas. Le prédicat suit `HasReplied` exactement (essai
`bloque_equivalence_test.go`, cas « ancienne_ligne_sans_type »). Le commentaire du domaine (« vide = humain ») est en désaccord
avec ce filtre : à trancher séparément, pas ici.

## Couche HTTP (essais)
`internal/veridian/sharedspace/boot/recontact_http_test.go` : les vrais handlers (`Enregistrer`) sur la vraie base. Seule
l'identité est fournie par un faux (membre, administrateur, clé d'API, sans droit, non membre). Chaque code annoncé est joué ;
les méthodes fausses reçoivent 405 ; une clé d'API qui a le droit lit et agit comme une personne.

## Trou connu (à dire à la console)
« Lui écrire » ouvre la boîte existante, sans blocage : l'avertissement « a demandé à ne plus être contacté le JJ/MM » est à la charge
de la console.

## Index et coût (V113)
- `idx_vmm_reponse_humaine_email` : `veridian_mail_message (lower(contact_email), COALESCE(received_at, occurred_at) DESC)`
  partiel sur `direction = 'in' AND kind = 'reply_human'`. Sert le prédicat `Bloque`, la liste (LATERAL, dernière réponse par
  personne) et le comptage. Preuve : `EXPLAIN` sur 100 000 messages, base dédiée et base partagée (rôle applicatif, RLS active),
  sans parcours séquentiel (`recontact_requetes_test.go`).
- Liste et comptage : UNE requête chacun, quel que soit le nombre de personnes (essai de compteur de requêtes).
- Le texte est déchiffré seulement pour les lignes rendues (au plus 200). Un texte illisible : la personne reste, sans `reponse`.

## L'écran (console, 01/01/2027)

- Dossier « À recontacter » de la boîte de réception : dates arrivées, puis « plus tard » sans date. Aucun envoi sans un clic.
- « Remettre dans une séquence » lève le blocage de cette personne, puis l'inscrit ; le statut d'inscription est lu, pas le seul code 200.
  `already_done` propose de reprendre depuis le début (`automations.resetContact`).
- Sous le message, la date posée passe avant la date suggérée. `GET contacts.aRecontacter?email=` rend l'état d'UNE personne, date future
  comprise : la liste ne porte que les dates arrivées, et sans cette lecture une date posée pour plus tard semblait perdue.

## Inscrire une personne bloquée (01/01/2027)
`POST /api/automations.enroll` rend `blocked`, avec `reason` : `replied` (se lève par `contacts.lever`) ou `opposed` (un administrateur, par
`contacts.annulerOpposition`). Avant, la réponse disait `enrolled` et l'exécuteur sortait la personne aussitôt. Une séquence qui a une étape
« a répondu » accepte une personne qui a répondu, jamais une personne opposée. Lecture en panne : `error`, rien n'est créé.
La date suggérée et le texte affiché viennent de ce que la personne a écrit (`opposition.TexteEcrit`) : « Le 1 janv. 2027, X a écrit » n'est pas une
seconde date. Essai réel de tout le parcours, en préproduction : `scripts/e2e/opposition.py`.

# 132 · Recontacter : le prédicat « bloqué » et la levée (VER-329, 01/01/2027)

## Règle
Bloqué = une réponse humaine de confiance existe, ET aucune levée ne couvre la réponse la plus récente, ET la personne
n'a pas d'opposition active. Fonction unique : `VeridianContactReplyRepository.Bloque` (SQL dans
`internal/repository/veridian_contact_reply_postgres.go`). Erreur de lecture = bloqué (l'appelant réessaie, il n'envoie pas).

- Levée : `internal/veridian/recontact/levee.go`, table `veridian_contact_levee` (V112, une ligne par contact).
  Elle enregistre `reponse_vue_le` = la réponse la plus récente au moment de la levée. Une réponse plus récente bloque de nouveau.
- Refus : opposition active → `opposition_active` (409). Aucune réponse rangée dans le signal → `pas_de_reponse` (409).
- Route : `POST /api/veridian/contacts.lever` (administrateur d'espace, `confirme: true`, jamais une clé d'API).
- Aucune levée n'envoie quoi que ce soit : elle retire seulement le blocage pour la réponse vue.
- `replystop` : une réponse levée a déjà sa ligne dans le signal (la levée l'exige), donc `replystop` ne la reprend pas.
  La date qui compte est celle de la réponse (`received_at`), jamais celle du passage du relèveur.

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

## Index (CLAUDE.md du dépôt, à ajouter par la parente)
`132` **Recontacter** : prédicat « bloqué » (`Bloque`), levée par un administrateur pour la réponse vue, opposition
prioritaire, recensement des lecteurs de `HasReplied` dans la fiche.

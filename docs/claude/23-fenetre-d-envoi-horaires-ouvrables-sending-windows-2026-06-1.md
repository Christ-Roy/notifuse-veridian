# Fenêtre d'envoi — horaires ouvrables (sending windows, 2026-06-15)

Gate worker qui ne laisse envoyer que dans une fenêtre configurable (jours +
heures + timezone, ex. lun-ven 9h-18h Europe/Paris). Hors fenêtre →
skip-and-reschedule à la prochaine ouverture (`NextOpening`), MÊME contrat que les
gates throttle/cap : `SetNextRetry` SANS incrément d'attempts, délai borné à 24h.
Aucune fenêtre = envoi 24/7 (non-régression). Spec : ticket Lot WINDOWS.

**Une boîte ne devient plus commerciale sans heures d'envoi** (02/01/2027 : un client avait 1 159 mails sur 2 778 partis entre 20 h et 7 h en un mois,
aucun écran ne le disait ; seul « Lancer » posait une fenêtre). Quand une boîte entre en prospection, par `setUsage`, par les réglages de l'espace ou par
« Lancer », et que ni elle ni son espace n'ont de fenêtre, elle reçoit lundi à vendredi, 9 h à 18 h (`veridian_default_window.go`), à l'heure de l'espace, ou de
Paris s'il est resté en UTC. Écrite sur la boîte, donc visible et modifiable ; effacée par son propriétaire, elle ne revient pas. Jour et nuit voulu :
`always_open`, CLI `--jour-et-nuit`. Jamais rétroactif. Les épreuves qui envoient à toute heure passent `always_open`.

- **Fichiers veridian** : `internal/domain/veridian_sending_window.go`
  (`VeridianSendingWindow` : `IsValid`/`IsWithinWindow`/`NextOpening` ; plage
  croissante stricte, pas de wrap minuit = pas de fenêtre ; parsing
  `VeridianSendingWindowFromMetadata`) +
  `internal/service/queue/veridian_sending_window_gate.go`
  (`veridianSendingWindowGate` + `veridianResolveSendingWindow` cascade). Timezone
  de la fenêtre, si vide → fallback `WorkspaceSettings.Timezone`.
- **Cascade** identique aux rates/caps : `broadcast (metadata)` → `infra
  (EmailProvider)` → `workspace settings` → rien = pas de fenêtre. Premier niveau
  VALIDE gagne.
- **Câblage worker** : gate dans `processEntry` APRÈS le daily cap, AVANT le
  pré-filtre (pas de classification/COUNT si on est hors fenêtre).

⚠️ **Diffs INLINE supplémentaires** (multi-SMTP round-robin + sending windows) :

| Fichier upstream | Diff Veridian |
|---|---|
| `internal/domain/email_provider.go` | +1 champ `EmailProvider.VeridianSendingWindow` (*VeridianSendingWindow, omitempty) ; +3 méthodes via `veridian_sender_rotation.go` : `VeridianSelectSender`, `VeridianActiveSenderCount`, `VeridianEffectiveRateLimit` (déclarées hors ce fichier, comptées sur `veridian_sender_rotation.go`) |
| `internal/domain/email_queue.go` | +1 champ `EmailQueuePayload.VeridianSendingWindow` (*VeridianSendingWindow, omitempty) — copié à l'enqueue |
| `internal/domain/workspace.go` | +1 champ `WorkspaceSettings.VeridianSendingWindow` (*VeridianSendingWindow, omitempty) ; le `Timezone` workspace sert de fallback à la fenêtre |
| `internal/domain/veridian_provider_class.go` | `VeridianApplyProviderThrottle` propage la sending window broadcast → payload |
| `internal/service/queue/worker.go` | +gate `veridianSendingWindowGate` dans `processEntry` (après daily cap, avant pré-filtre) ; `RateLimitPerMinute` → `VeridianEffectiveRateLimit()` au call-site rate limiter ET dans `getMinEmailRateLimit` (capacité alignée multi-SMTP) |
| `internal/service/broadcast/message_sender.go` | `GetSender` → `veridianResolveSender` dans `SendToRecipient` ; +champ `veridianSenderRotator` + `SetVeridianSenderRotator` |
| `internal/service/broadcast/queue_message_sender.go` | `GetSender` → `veridianResolveSender` dans `buildQueueEntry` ; +champ `veridianSenderRotator` + `SetVeridianSenderRotator` |
| `internal/service/broadcast/factory.go` | +champ `veridianSenderRotator` (créé une fois, partagé) injecté dans les deux senders via `SetVeridianSenderRotator` |
| `internal/service/workspace_service.go` | `UpdateWorkspace` allowlist : +1 ligne propageant `VeridianSendingWindow` (sinon l'UI Settings sauve sans persister) |


## Relais hors liste noire à l'ouverture (VER-225, 23/11/2026)

Le relais nord (51.210.7.44) a été listé Spamhaus ZEN du 26/10 au 06/11 (volume) : les envois
partaient et se faisaient refuser. Porte `relay_blocklist` (`queue/veridian_relay_blocklist_gate.go`),
évaluée APRÈS la fenêtre (aucune requête la nuit), pour le commercial seulement (séquences,
campagnes), sur tout profil SMTP :

- vérificateur `internal/veridian/relayguard` (capacité `relayguard`) : IPv4 de l'hôte SMTP du
  profil, requête DIRECTE aux serveurs faisant autorité de zen.spamhaus.org (UDP IPv4), témoins
  127.0.0.2 (doit être listé) et 127.0.0.1 (doit être absent) sur chaque serveur ; 127.255.255.x
  (refus, résolveur public) ou silence = serveur écarté, on passe au suivant ;
- méthode alignée sur l'infra (23/11) : DEUX serveurs valides requis, le plus sévère l'emporte
  (listé si l'un dit listé) ; SBL/CSS/XBL (127.0.0.2-9) = listé ; PBL seul (127.0.0.10-11) =
  avertissement, l'envoi continue ; IPv4 imposé (en IPv6, Spamhaus voit un résolveur ouvert et
  seul le témoin 127.0.0.1 le révèle) ;
- alertes : champs `service=notifuse-zen`, `gravite` (`critique`/`impact=client` relais listé,
  `erreur` mesure non aboutie, `avertissement` PBL). Règles du parc (nomad-veridian dea3d59a) :
  `vrd-notifuse-relais-liste` (réveil de Robert, impact client) et `vrd-notifuse-relais-non-verifie`
  (plus de 2 en 30 min, avertissement). Elles filtrent sur le TEXTE exact des messages, épinglé par
  `TestAlertMessages_PinnedForParkAlertRules` : ne pas le reformuler sans prévenir l'infra ;
- **listée** : l'entrée attend (`relay_blocklisted`), le profil est suspendu (`veridian_paused`,
  reprise humaine `profiles:resume` après radiation) et l'alerte part (log erreur
  `VeridianRelayGuard: relay IP listed on Spamhaus ZEN, sending profile suspended`), une fois ;
- **non aboutie** : rien ne part (`relay_unverified`), nouvel essai dans 5 min ;
- **propre** : verdict gardé 1 h, donc une mesure à chaque ouverture de fenêtre puis une par heure.
- Serveurs : NS de la zone, sinon `a`-`e.gns.spamhaus.org`, puis 6 IPv4 épinglées. Le résolveur
  du conteneur prod (OVH, 213.186.33.99) refuse les noms de Spamhaus : sans l'épinglage, toute la
  prospection restait en `relay_unverified` (vu en prod le 23/11 à 00h41, corrigé dans la foulée).
- Épreuve réelle : `VERIDIAN_TEST_NETWORK=1 go test -run Live ./internal/veridian/relayguard/`
  (l'adresse d'épreuve 127.0.0.2 doit sortir listée).

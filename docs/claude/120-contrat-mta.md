# 120. Contrat Notifuse ↔ moteur d'envoi (KumoMTA), version 1 : relecture côté Notifuse (25/12/2026)

**Origine** : infra (veridian-cluster `docs/MTA.md` § 2, 6, 7), demande de Robert du 25/12 : « on veut pouvoir scale »,
voir le moteur d'envoi « en même temps ». **Portée** : réponse au contrat et place à préparer dans le code, derrière un
réglage éteint. Rien n'est branché.
**Tranché par Robert (25/12, « le plus propre »)** : sur un refus d'un fournisseur, on ralentit et on attend, on ne change
JAMAIS d'identité. Aucun mode « changer » n'est écrit pour le nouveau moteur. La bascule actuelle entre identités reste
telle quelle, et disparaît avec le passage au moteur, un relais à la fois.

## 1. Les champs au moment de l'envoi (`SMTPService.SendEmail`, `internal/service/smtp_service.go:385`)

`SendEmailProviderRequest` porte : `WorkspaceID`, `IntegrationID` (le profil d'envoi), `MessageID`, `FromAddress`,
`FromName`, `To` (un destinataire), `Subject`, contenus, `Provider`, `EmailOptions` (Reply-To, In-Reply-To, References,
List-Unsubscribe, pièces jointes).

| En-tête du contrat | Existe à l'envoi ? | D'où il viendrait |
|---|---|---|
| `X-Veridian-Id` | oui | `MessageID` (déjà notre Message-ID, `veridian_send_message_id.go`) |
| `X-Veridian-Identite` | à moitié | le profil (`IntegrationID`) et le domaine du From. **L'IP n'existe pas chez nous** : le relais la choisit. Il faut une table profil → (domaine, IP) tenue d'un seul côté. |
| `X-Veridian-Type` | non | connu en amont : `message_history.veridian_message_type` (V61) et la source de la file (broadcast, automation, transactionnel). À passer jusqu'au transport. |
| `X-Veridian-Fournisseur` | non | connu dans la file : la classe du fournisseur destinataire (25 classes, fiche 19 et 106). À passer jusqu'au transport, avec une table de correspondance vers les familles du moteur. |
| `X-Veridian-Conduite` | non | toujours « attendre » (Robert, 25/12) : en-tête fixe, aucun réglage. |
| `X-Veridian-Expire` | non | aucune échéance dans la file. Proposition : la fin de la fenêtre d'envoi du jour (fiche 23), sinon 72 h. |

**Comment les passer sans toucher l'upstream** : `internal/domain/email_provider.go` est gelé (une ligne au plus). Les
champs voyagent dans le contexte (`internal/veridian/mtaentetes`, clé de contexte posée par la file dans
`veridian_send_pipeline.go`, lue dans `smtp_service.go` par une ligne de branchement, comme le fil des relances). Le
signataire DKIM (`internal/veridian/domauth/sign.go`) signe une liste fermée d'en-têtes : les `X-Veridian-*` n'y sont pas et
n'y entreront pas. Un essai le tiendra.

## 2. La route de retour : une route neuve

**Une route neuve**, `POST /api/veridian/mta.events`, et pas `ProcessWebhook` :
- `ProcessWebhook` (`inbound_webhook_event_service.go:64`) est upstream. Il est rangé par intégration (SES, Mailgun…) et
  chaque fournisseur y a son analyseur et sa propre authentification. Y greffer le moteur, c'est patcher l'upstream.
- La route neuve : signature HMAC (un secret à part, scellé, rotation possible), dédoublonnage sur `evenement_id`
  (contrainte unique, un rejeu renvoie 200), réponse 2xx seulement une fois l'événement écrit.
- Elle se branche sur les effets qui existent : remis → `delivered_at` ; refuse, rendu, expire → échec et liste de
  suppression comme un rebond (fiche 17) ; plainte → suppression immédiate ; rebond_tardif → même effet qu'un rebond dur.
- Elle doit aussi pouvoir recevoir les événements par lots : un appel par mail remis, c'est autant d'appels que d'envois.

## 3. Ce qui gêne dans le contrat

1. ~~« changer » contre l'identité figée d'un fil~~ : tranché par Robert, on attend toujours. L'identité reste figée pour
   tout un fil, relances comprises.
2. **4xx ou coupure, redépôt sur le secours avec le même identifiant** : le moteur doit dédoublonner sur `X-Veridian-Id`
   des deux côtés (principal et secours). Sinon une coupure après le 250 et avant la réponse fait partir deux mails.
3. **Deux voies pour les rebonds** : notre analyseur NDR par IMAP (fiche 17) continue de lire les rebonds qui arrivent dans
   les boîtes. Le moteur enverra aussi `refuse` et `rebond_tardif`. Il faut un seul effet par mail, et le dédoublonnage par
   `MessageID` côté Notifuse.
4. **L'IP dans l'identité** : tant que la table profil → (domaine, IP) n'existe que chez le moteur, Notifuse ne peut pas
   « choisir l'IP ». Il faut la poser d'un côté et la lire de l'autre.
5. **Le tour de rôle par fournisseur** : Notifuse a les plafonds et débits par classe (fiche 08, 38, 69). Le moteur tient
   le débit par IP et par fournisseur. Les deux limites s'empilent : la plus basse gagne. Le contrat doit dire qui affiche
   la vérité d'un débit à l'écran.

## 4. La place préparée dans le code (prochaine étape, réglage éteint)

- `VERIDIAN_MTA_ENTETES=off` par défaut : rien ne change dans un envoi réel.
- Allumé (staging seulement), on obtient :
  - les six en-têtes posés ;
  - l'identité figée pour tout un fil, lue sur le premier mail ;
  - le tour de rôle par classe de fournisseur entre les identités d'un profil multiple ;
  - l'équité entre clients, déjà donnée par un lot par espace (worker.go) et le vivier par séquence (fiche 119).
- Preuves : un essai qui lit les en-têtes reçus par le puits `smtp-sink`, et un essai DKIM qui reste valide après le
  retrait des en-têtes.

## Version 2 du contrat (25/12/2026 au soir, essai fermé réussi, KumoMTA retenu)

Elle remplace les sections 1 à 3 ci-dessus là où elles divergent.
- **Robert** : sur un refus, le moteur ralentit, réessaie de façon standard, puis abandonne en le signalant. Jamais de
  changement d'adresse : le mode « changer » et l'issue « rendu » disparaissent.
- **Notifuse donne** :
  - un compte SMTP par client et par usage (service, newsletter, prospection) ;
  - un seul en-tête, `X-Veridian-Id` (= `MessageID`), non signé en DKIM.
  Le moteur trouve le fournisseur par le DNS.
- **Dépôt** : 250 = le moteur répond du mail ; 4xx ou coupure = redéposer sur le secours, même identifiant ; 5xx = ne pas
  réessayer. Le moteur coupe à 10 000 mails par connexion : rouvrir sans erreur.
- **Retour** : `POST /api/veridian/mta.events`, HMAC, dédoublonnage sur `evenement_id`. Issues : remis, reporte, refuse,
  abandonne, plainte.
- **Suppression : la règle (infra, 25/12)** — sinon une mauvaise passe avec un fournisseur viderait les listes. Notifuse
  décide sur la CLASSE du code complet envoyé par le moteur :
  - adresse inexistante ou fermée (5.1.1, 5.1.10, 5.2.1 et équivalents) ou plainte → liste de suppression ;
  - refus à cause de NOUS (réputation, liste noire, politique, authentification, 5.7.x) → échec du message, contact
    GARDÉ, compteur et alerte par IP et fournisseur ;
  - `abandonne` après des reports → échec du message, contact gardé, jamais de suppression ;
  - cas inconnu → contact gardé.
  Essai : un exemple réel de chaque famille.
- **À faire chez nous (§ 6 du contrat)** :
  - retirer la bascule d'adresse sur refus (`veridian_reputation_gate.go`, `veridian_pool_failover.go`, relances
    comprises) : le pool ne choisit plus que l'adresse d'un NOUVEAU contact ;
  - garder l'adresse pour tout le fil (aujourd'hui elle peut changer après 7 jours de silence) ;
  - le tour de rôle par fournisseur reste chez nous.
  Ce point change la conduite d'envoi en prod : ordre de l'infra ou de la parente attendu (dimanche), après les doublons.
- **Service** : il a toujours sa propre IP. Mesuré : un envoi de 50 000 sur la même IP retarde un mail de connexion de 65 s
  en médiane, contre 0,1 s sur une autre IP.
- **Classe du refus (infra, 25/12 au soir, contrat § 7)** : l'issue `refuse` porte `classe` (adresse_morte,
  refus_expediteur, autre), `code` (code SMTP complet, « 550 5.1.1 ») et `texte` (réponse entière). Seule `adresse_morte`
  supprime un contact. La classe vient de KumoMTA telle quelle : Notifuse ne la recalcule pas. Écarts assumés, mesurés sur
  282 refus réels, valables pour les seuls mails passés par le moteur :
  - un « Relay access denied » en 5.7.1 → refus_expediteur, contact gardé (notre analyseur le supprime aujourd'hui) ;
  - un 550 5.4.1 Microsoft, ou un « No Such User Here » sans code étendu → autre, contact gardé.
  Les boîtes reliées et les relais d'aujourd'hui gardent l'analyseur actuel (fiche 17).

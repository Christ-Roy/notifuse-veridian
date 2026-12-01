# 84. Standard des boîtes louées : une seule porte, Notifuse (23/11/2026)

**Origine (Robert, 23/11/2026)** : « Notifuse est exposé à Internet, il a ses propres accès, et Postfix, derrière le VPN, a
les siens. [...] y accéder sous différentes formes : méthode native, API, webhook. Il faut que ça soit standardisé pour tout
le monde. [...] L'application doit pouvoir se suffire à elle-même. » Déclencheur : les réponses de greenbeamcraft passaient
par Cloudflare Email Routing puis un libellé Gmail ; 25 réponses invisibles pendant six jours.
**Portée** : tout workspace, toute boîte. **Porte de sortie** : un besoin que le standard ne couvre pas se pose à Robert.

## La règle

Un client ne parle qu'à Notifuse. Aucun tiers (Cloudflare Email Routing, filtre ou libellé Gmail, alias Postfix, Sieve) ne
fait partie du chemin d'un mail. Ce qui est derrière (Postfix interne, Google, Infomaniak) est un détail interchangeable.

    prospect --> NOTIFUSE (MX, port 25 par Traefik) <-- IMAP / SMTP / API / webhook / écran -- client
    client  --> NOTIFUSE (SMTP 587) --(tailnet)--> relais du profil --> prospect

| Surface | Rôle | Accès | État au 23/11/2026 |
|---|---|---|---|
| Écran `/inbox`, API `mail.*`, SSE | lire, répondre, traiter | compte Hub, clé API du workspace | existe |
| Webhook `message.received` | prévenir un CRM | souscription du workspace | existe |
| Transfert par profil (5 adresses) | copie vers le client ou Robert | réglage du profil | existe, CLI et API seulement (78) |
| SMTP de soumission | envoyer depuis une appli ou un client mail | clé API | existe, tailnet seul : clé API (transactionnel) ou accès de boîte (profil de la boîte) |
| IMAP | Thunderbird, téléphone, CRM | accès propre à la boîte | construit le 24/11, tailnet seul |
| MX | recevoir | aucun, public | animalsd : relais. greenbeamcraft et `agence(s)-veridian.fr` : Cloudflare, à sortir |

Deux jeux d'accès, jamais mélangés : ceux du **client** (créés, affichés une fois et révoqués dans Notifuse, par boîte) et ceux
de **Notifuse vers le relais** (chiffrés dans l'intégration, jamais montrés au client, joignables par le tailnet).

## Décisions

1. **Tout vit dans Notifuse, scopé par profil d'envoi** (Robert, 23/11 au soir) : IMAP, SMTP et réception. Postfix ne parle qu'à
   Notifuse, par le tailnet. La réception reste un processus séparé des déploiements de l'app (un arrêt ne fait que différer
   le courrier : les serveurs d'envoi réessaient). **Aucune bascule de MX ni ouverture publique sans son oui explicite.**
2. **L'IMAP est servi par Notifuse depuis la boîte unifiée** (`veridian_mail_message`), pas par un proxy vers Dovecot : le même
   accès marche quel que soit le fournisseur derrière, et le client voit exactement ce que voit l'API. Serveur :
   `emersion/go-imap/v2/imapserver` (même bibliothèque que le client déjà en service).
   **Scopé par l'adresse du profil, pas par `profile_id` seul** : mesuré le 23/11 sur greenbeamcraft, 24 réponses sur 159 adressées
   à jean-claude.benard@ sont rangées sous un autre profil (5) ou sous aucun (19). À corriger avant l'IMAP.
   **Aucun port nouveau pour lire et envoyer** : Traefik (443, déjà public) aiguille par nom TLS (`HostSNI`) vers le service Nomad
   de Notifuse, port dynamique, donc le conteneur peut bouger. Éprouvé le 23/11 en local avec le Traefik de la prod (3.7.17) :
   IMAP et site web sur le même port, mauvais mot de passe refusé, nom inconnu muet, backend déplacé repris en moins de 12 s.
   ALPN `imap` ou `smtp` annoncé : refusé (mesuré le 25/11, alerte 120), option TLS à poser à l'entrée. STARTTLS sur 443 : impossible. Limite : Gmail « Envoyer en tant que » n'accepte que 25, 465 et 587.
   **Un seul port public neuf est inévitable : le 25 pour recevoir** (les serveurs de mail ne savent livrer que là), tenu par
   Traefik vers Notifuse, pas par le conteneur.
3. **Dossiers** : `INBOX` (reçus), `Sent`. UID = numéro d'ordre durable, UIDVALIDITY fixe par boîte. `\Seen` par accès, « traité »
   de la console inchangé. Aucune suppression définitive par IMAP en première version.
4. **SMTP côté humain** : un accès de boîte envoie par le profil de SA boîte, From imposé, Cc et Bcc compris, immédiat (pas de
   fenêtre ni de chauffe commerciales), avec plafond journalier par accès et les suppressions (`bounced`, `complained`).
5. **Transfert** : la seule façon de recevoir une copie ailleurs est le transfert du profil ; il gagne un écran.
6. **Exposition publique** seulement avec : TLS obligatoire, accès par boîte révocable, limite d'essais par IP et par compte,
   bannissement progressif, journal sans contenu, plafond d'envoi par accès (phase 2 de la fiche 71).

## Où c'est (24/11/2026)

| Brique | Code | Réglage |
|---|---|---|
| Rangement par adresse | `internal/veridian/mailbox/owner.go` (entrée + remise en ordre au démarrage) | aucun |
| Vue client mail (dossiers, drapeaux par profil) | `internal/veridian/mailbox/boxview.go`, table `veridian_mail_box_flag` (V75) | aucun |
| Accès | `internal/veridian/boxaccess`, table système `veridian_box_access` (V75), routes `mail.access.*`, CLI `mail:access*` | droit `workspace:write` |
| IMAP | `internal/veridian/imapgate`, capacité `boites` | `VERIDIAN_IMAP_ENABLED`, `_PORT` (1993), `_PUBLIC_PORT`, `_BEHIND_TLS_PROXY`, `_PROXY_PROTOCOL`, `VERIDIAN_BOX_HOST`, `_MAX_CONNS_PER_IP`, `_TRUSTED_PROXIES` |
| SMTP de boîte | `internal/veridian/boxsend`, par le bridge (71) : mot de passe de boîte = pas un jeton | `SMTP_BRIDGE_*`, `VERIDIAN_BOX_SMTP_MAX_CONNS_PER_IP`, `_TRUSTED_PROXIES` |
| Récepteur | `internal/veridian/mxgate` + `mxauth`, capacité `mx` | `VERIDIAN_MX_DOMAINS` (vide = éteint ; `domaine=espace` déclare le propriétaire), `VERIDIAN_MX_HOST`, `_PORT` (2525), `_PROXY_PROTOCOL`, `_MAX_CONNS_PER_IP`, `_TRUSTED_PROXIES` |

**Attrape-tout du domaine (26/11/2026).** Aucune adresse d'un domaine d'envoi ne rebondit : une adresse sans profil
(contact@, postmaster@, abuse@, une faute de frappe) va dans la boîte du propriétaire du domaine, celle de sa plus petite
adresse sur ce domaine. Propriétaire = `domaine=espace` dans `VERIDIAN_MX_DOMAINS`, sinon l'espace unique qui porte des
profils sur le domaine ; domaine partagé sans déclaration : adresses exactes seulement, jamais deviné. Mesuré le 26/11 :
l'ancien repli postmaster@ (plus petite adresse tous espaces confondus) tombait chez greenbeamcraft, client qui redirige
ses réponses chez lui. `messagerie-nord-776.fr=robertbrunon`. Le relais nord garde en local archive@ et contact@
seulement si on le lui demande : depuis le 26/11 il remet tout le reste à `smtp:[mx.veridian.site]:25`.

- Dossiers (01/12/2026) :

  | Dossier | Attribut | Contenu | Sens d'un MOVE |
  |---|---|---|---|
  | `INBOX` | — | réponses et autres, **à traiter** (`handled_at` vide) | vers Archive : traité ; vers Junk : indésirable ; vers Trash : masqué |
  | `Archive` | `\Archive` | réponses et autres **traités** (`handled_at` renseigné, la vérité de la console) | vers INBOX : à traiter de nouveau |
  | `Junk` | `\Junk` | messages marqués indésirables par le client (drapeau `junk` du profil, hors état partagé) | vers INBOX : restauré ; vers Archive : traité |
  | `Rejets` | — | rebonds, rapports (vue fixe) | refusé |
  | `Sent` | `\Sent` | envois (vue fixe) | refusé |
  | `Drafts` | `\Drafts` | brouillons, voir plus bas | APPEND seulement ; MOVE vers Trash efface |
  | `Trash` | `\Trash` | masqués ; purger la corbeille masque | vers INBOX : restauré |

  **Règle de cohérence** : un traité depuis la console sort de la réception IMAP et apparaît dans Archive ; un archivé depuis Mail
  apparaît traité dans `/inbox`. Un indésirable ne traite pas le message côté console. Un COPY vers Archive ou Junk est refusé
  (`CANNOT`, « utilisez Deplacer (MOVE) ») : un message ne peut pas être dans deux dossiers de la réception. CREATE, DELETE et
  RENAME répondent `CANNOT` avec le motif (« dossiers fixes »), pour que Mail n'insiste pas.
  **Changement de comportement (01/12)** : les messages déjà traités sortent de l'INBOX IMAP et se retrouvent dans Archive.
  **Export « Boîte de réception » (`mail:export --folder inbox`, route `mail.export`) : même vue que la réception IMAP.**
  Un traité n'y figure plus ; il est dans Archive, et dans l'export de Archive (la route `mail.export` ne connaît pas encore
  ce dossier, à ajouter si besoin). Mesuré le 01/12, avant déploiement, sur les boîtes de robertbrunon : `nord-propre-1` 1 traité
  hors rebonds (sortira de la réception, export inbox 189 messages avant), `relai-agence-2` 0 (233 messages inchangés),
  `Gmail réponses` 1 traité. Changement voulu, visible, à signaler aux clients qui exportent leur réception.
  **Non fait** : un indésirable n'exclut pas encore le contact des prochains envois (à décider, voir le rapport).
  Rien n'est supprimé hors brouillons : purger la corbeille masque, l'API garde tout. UID = `seq`, jamais réattribué. Un dépôt dans
  `Sent` ou dans un dossier inconnu est refusé, jamais avalé. Capacité SPECIAL-USE annoncée : `Sent` `\Sent`, `Drafts` `\Drafts`,
  `Trash` `\Trash`.
- `APPEND` dans `Sent` : accepté sans doublon si Notifuse a envoyé ce Message-ID, refusé sinon.
- Le mot de passe a 160 bits : la limite par compte protège la base. Elle est par IP **et** par compte en IMAP (un tiers ne verrouille pas
  un client), globale en SMTP. Derrière une entrée TCP, `_PROXY_PROTOCOL=true` est OBLIGATOIRE, sinon toutes les IP se confondent.
- Récepteur : 250 après rangement en base ; base ou app arrêtée = 451 ou refus de connexion, l'expéditeur réessaie. Adresse portée par
  deux espaces : 451, jamais devinée. IP sur ZEN (PBL comprise) : refusée ; ZEN injoignable : on reçoit. `postmaster@` et `abuse@` servis.
- Porte SMTP publique : `boxsend/gate.go` (PLAIN et LOGIN, essais par vraie adresse, 3 par connexion), PROXY v2 exigé.
- Limites connues : Gmail « Envoyer en tant que » veut 465 ou 587.

## Brouillons : dossier `Drafts` (01/12/2026)

**Pourquoi** : Apple Mail (comme iOS, Thunderbird, Outlook) enregistre le brouillon en cours sur le serveur, dans le dossier \Drafts. Sans ce
dossier il visait la racine du compte : APPEND répondait TRYCREATE « dossier inconnu », et Mail affichait « n'a pas pu être déplacé vers la
boîte aux lettres » (client ilumphotos, capture du 01/12).

**Règle** : un brouillon est STOCKÉ, à part des messages (`veridian_mail_draft`, V89 ; compteur par boîte `veridian_mail_draft_box`).
- APPEND range le brut (chiffré comme `raw_eml`, drapeaux et date interne conservés). Au-delà de `mailbox.MaxRawBytes` (25 Mo) : TOOBIG, jamais tronqué.
- SELECT, FETCH, SEARCH le rendent à l'identique. STORE `\Deleted` + EXPUNGE, ou MOVE vers `Trash`, l'EFFACENT pour de bon. C'est ainsi
  que Mail remplace un brouillon : APPEND du neuf, puis effacement de l'ancien.
- UID durables et croissants, UIDVALIDITY fixe ; UIDNEXT vient du compteur de la boîte et ne redescend jamais, même après retrait du dernier.
- Portée : la boîte (profil), comme `Sent`. Isolée des autres boîtes et des autres espaces (base distincte par espace).
- Bornes : `mailbox.MaxDrafts` (500 brouillons par boîte) et `mailbox.MaxDraftBytes` (100 Mo cumulés). Au-delà, APPEND refusé avec LIMIT et la
  raison (« supprimez-en »), sous verrou de la boîte, sans consommer de numéro.
- Refusé comme avant : CREATE, DELETE, RENAME ; MOVE d'un brouillon vers INBOX ou tout autre dossier ; COPY ou MOVE vers `Drafts` (le dépôt
  se fait par APPEND) ; APPEND vers un dossier inconnu reste TRYCREATE.

**Code** : `internal/veridian/mailbox/drafts.go` (stockage), `draftsql/` (schéma), `internal/migrations/veridian/v89_brouillons.go`,
passerelle `internal/veridian/imapgate/session.go` (`appendDraft`, `index`) et `messages.go` (FETCH, STORE, EXPUNGE, MOVE).
**Épreuves** : `mailbox/drafts_pg_test.go` (PostgreSQL réel : aller-retour chiffré, UID jamais réattribué, isolement boîte et espace,
bornes), `imapgate/drafts_test.go` (client go-imap de bout en bout : LIST avec \Drafts, APPEND, FETCH identique, remplacement, isolement,
MOVE vers Trash, refus, LIMIT).

**Consigne Apple Mail / iOS** : si le dossier de brouillons n'est pas reconnu, le choisir à la main (Réglages du compte, Brouillons) : il
s'agit de `Drafts`. Resynchroniser le compte après la mise à jour.

### Authentification du courrier entrant (26/11/2026, chasse D1)

Le 25 est public : n'importe qui peut écrire « From: un de nos contacts ». Le repli faible de `veridian_reply_service.go` (« From
connu » sans Message-ID cité) sortait alors le prospect de ses séquences. `mxauth` mesure à la réception, `mxgate.Data` pose :
- **SPF** de l'IP réelle (PROXY v2) et du MAIL FROM (HELO si vide), **DKIM** de chaque signature (5 au plus), **alignement DMARC** sur le
  domaine du From (politique du domaine, sinon du domaine organisationnel ; From absent, répété ou à plusieurs domaines : `permerror`).
- En tête du message rangé, après `Return-Path` et `Received` : `Authentication-Results: <VERIDIAN_MX_HOST>; spf=…; dkim=…; dmarc=…`
  (RFC 8601). Tout `Authentication-Results` de notre nom venu de l'expéditeur est retiré d'abord (`StripOwn`) : c'est un faux.
- Repli « From connu » retenu seulement si DMARC `pass`, ou, sans politique publiée, SPF ou DKIM aligné `pass` (`mxauth.FallbackAllowed`,
  appelé pour les seuls messages `mx:`). Le match par Message-ID cité reste valable sans condition. Mails lus en IMAP : inchangé.
- DNS en panne : jamais de refus, `temperror`, le mail est rangé, le repli n'est pas retenu. Le DNS est injectable (`mxauth.Resolver`).
- Piège : le verdict n'est lu qu'à sa place exacte (premier champ après la trace) ; ne rien insérer avant lui dans `Data`.

### Plafonds des portes publiques (26/11/2026, chasse D2 à D5)

- **Connexions par IP** : `imapgate.LimitListener` (IPv6 au /64, comme `LimitKey`) sur l'IMAP, le SMTP de boîte et le récepteur, défaut 20,
  `VERIDIAN_{IMAP,BOX_SMTP,MX}_MAX_CONNS_PER_IP` (0 = aucune borne). Il compte l'adresse du client : sans `_PROXY_PROTOCOL` il compterait
  l'entrée. `SEARCH BODY` lit par lots de 25 sans garder les messages.
- **Sources du PROXY v2** : `VERIDIAN_{IMAP,BOX_SMTP,MX}_TRUSTED_PROXIES` (CIDR, virgules). Hors liste, la connexion est coupée avant lecture.
  Liste vide = toutes les sources (avertissement au démarrage). Une adresse annoncée par un client direct sur le tailnet était crue.
- **Essais** : un login réussi ne rend plus que la clé boîte + IP, pas le budget de l'IP. Borne globale du SMTP de boîte : seuls les échecs
  comptent (6000 par minute), au-delà un échec est ralenti de 2 s, jamais un bon mot de passe refusé (la borne protège la base, pas le secret).

- **Boîte personnelle (Gmail, Outlook, Orange... lue en entier) : réponses seulement, par défaut** (Robert, 24/11/2026). Seuls restent
  les réponses et rejets reliés à un de NOS envois par Message-ID ; le courrier privé n'est ni rangé ni affiché (`EffectiveScope`,
  `internal/veridian/mailbox/scope.go`). Un libellé dédié et les relais gardent tout ; `profiles:link-imap --scope all` le dit
  explicitement. Ce défaut ne retire rien de ce qui est déjà rangé (seule une portée réglée le fait). L'arrêt sur réponse n'en dépend pas.

## Avant d'ouvrir au public (S2, S3, S0)

1. Entrée TCP (Traefik 443 par nom TLS pour IMAP et SMTP, 25 pour le récepteur) avec PROXY v2, et les variables correspondantes.
2. Zone du domaine : couper Email Routing, MX vers l'entrée, SPF sans l'include Cloudflare.
3. Preuve : mail externe -> `/inbox` -> IMAP -> copies, puis retrait de l'intégration Gmail.

## Lots

| Lot | Contenu | Vu en prod quand |
|---|---|---|
| S0 (suspendu, attend Robert) | greenbeamcraft : MX vers Notifuse, transferts par profil, retrait de l'intégration Gmail | une réponse externe arrive dans `/inbox` et en copie, sans Cloudflare ni Gmail |
| S1 | Accès de boîte (créer, lister, révoquer) : API, CLI, écran ; écran des transferts | un accès créé puis révoqué est refusé |
| S2 | Rangement par adresse, serveur IMAP, tailnet d'abord, puis public par le 443 existant | Thunderbird lit et marque lu ; mauvais mot de passe banni |
| S3 | SMTP de boîte, public par le 443 existant | une réponse écrite dans Thunderbird arrive chez le prospect, DKIM pass, visible dans `/inbox` |
| S4 | `agence-veridian.fr` et `agences-veridian.fr` sortis de Cloudflare, puis fermeture des 587, 465 et 993 publics des relais | scan externe : seuls les ports de la décision 1 répondent |

S0 ne dépend pas des autres. S4 ferme des ports dont se servent Gmail « Envoyer en tant que » et le Dolibarr d'ASD : recenser les
usagers avant.

## Une réponse part de sa boîte (26/11/2026)
Mesuré en prod (parcours Mail) : une réponse écrite depuis la boîte du profil transactionnel réservé est partie d'un profil commercial,
sous une autre adresse. Le basculement de pool (`veridian_pool_failover.go`) retirait le profil réservé des candidats. Un mail de boîte
(`EmailQueueSourceMail`, `mail.messages.send|reply`) est désormais épinglé à son profil : il part de cette adresse ou il attend.

## Un mail écrit à la main part tout de suite (27/11/2026)
Robert : « si on veut en envoyer un à la main, faut qu'il parte tout de suite », comme une vraie messagerie. Avant, il passait par
les portes de la prospection (fenêtre, débits et plafonds par classe, chauffe, fusible, quota du jour) : tapé à 20 h, il attendait le
lendemain. Désormais (`veridianIsManualMail`) : aucune porte commerciale ni réservation de quota, priorité transactionnelle (devant
les séquences), départ au tick suivant (1 s). Restent : profil en pause et contact supprimé (refus à l'API), transport en panne,
adresse morte (pré-filtre). L'API attend l'issue réelle 15 s au plus (`Store.SendOutcome`) : 200 `sent`, 200 `failed` avec la
raison du relais, sinon 202 `sending`. Console : « Envoyé », « Le relais a refusé le mail » (raison), « Envoi en cours ». CLI :
`mail:send|reply --yes` sort en 1 sur un refus. Il compte toujours dans l'historique (`message_history`), pas dans le quota du jour.

## Épreuve réelle du parcours en prod (26/11/2026)
`python3 scripts/e2e/parcours-mail-prod.py --real-send` (org jetable du Hub ; `--reprendre <état.json>`, `--nettoyer-seulement`) : profils, import
groupé, segment, modèle avec désinscription, séquence, envoi RÉEL entre deux adresses neuves à nous, réception par le MX Notifuse (en-têtes
`Authentication-Results` lus), réponse humaine, désinscription un clic, retrait des profils. Passe du 26/11 09:28Z : tout prouvé.
**Défaut d'infra relevé (VER-239, à trancher)** : `mail-relay-nord` se croit destinataire final de `messagerie-nord-776.fr` et livre en local
(Dovecot, 550 pour une adresse inconnue) au lieu du MX public, qui est Notifuse : un envoi par ce relais vers une adresse de ce domaine
n'atteint jamais Notifuse. L'épreuve passe donc par le relais `agence-veridian.fr`. Chaque relais copie tout envoi à `archive@`, transvasé
dans le libellé Gmail « Agences Veridian/Envoyé ».

# 112. « Connecter Gmail » : un profil Gmail par le Hub, réponses sur notre domaine (VER-289, VER-296, 19/12/2026)

**But (Robert, 19/12)** : un bouton dans les profils d'envoi donne un profil Gmail utilisable tout de suite, sans mot de
passe ni réglage SMTP ; les réponses sont reçues et classées par Notifuse sans lire Gmail (pas de CASA) ; les plafonds de
Gmail sont tenus par profil et affichés. Contrat : `veridian-hub/docs/CONTRAT-MAIL.md` (le Hub fait foi).

## Parcours

    Profils d'envoi ── « Connecter Gmail » ──> fenêtre surgissante <hub>/api/gmail/connect?return=<cette page>
         (consentement Google AU HUB, client veridian-envoi-gmail, scope gmail.send seul ; le jeton reste au Hub)
    retour ?mail_status=connected ──> la fenêtre prévient la page mère (postMessage, même origine) et se ferme
    page mère ──> POST /api/veridian/emailProfiles.create {type: "gmail_hub"}
    serveur ──> GET <hub>/api/mail/gmail/comptes?hub_user_id=<la personne authentifiée>  (jamais une adresse crue du client)
            ──> profil SMTP à l'hôte réservé gmail.hub.veridian.internal, veridian_hub_user_id + veridian_hub_mail_account_id
    envoi ──> MIME construit et signé comme tout envoi ──> POST <hub>/api/mail/gmail/envoyer {account_id, raw_mime_base64,
            idempotency_key = id du message Notifuse} ──> API Gmail du Hub

- **Fenêtre surgissante bloquée** : la page part au Hub et revient, le profil est créé au retour (même code).
- **Rejouable** : un profil Gmail (Hub) existant pour le même compte est rendu, pas dupliqué.
- **Plusieurs boîtes (VER-297, comme lemlist)** : une personne relie autant de Gmail que son plan le permet (limite du
  Hub : freemium 5, `provisionne_max` illimité ; 6e : `?mail_status=limit_reached`). Une boîte reliée par une autre
  personne : `deja_relie`. Un clic crée un profil par boîte reliée qui n'en a pas encore (rejouable, par `account_id`).
- **Ouvert à tous** (30/12/2026) : Google a approuvé `gmail.send` pour le projet `veridian-envoi-gmail`. Plus de limite de 100 personnes ni de boîtes
  réservées ; aucune condition dans la console. 🔴 Ne toucher ni à l'écran de consentement ni aux portées du projet : cela rouvre une vérification.
- **Déconnecter** : `emailProfiles.disconnectGmail` révoque au Hub (seule la personne qui a relié), puis la console
  supprime le profil. `emailProfiles.gmailAccounts` : boîtes reliées, limite, profil de l'espace qui emploie chacune.
- **Auth** : jeton `mcps_` du compte de service de Mail (portée `mail:envoi`), `client_credentials`, en cache jusqu'à une
  minute de son expiration, un 401 en reprend un neuf une fois. Compte de service `notifuse-mail` (Hub, portée `mail:envoi`
  seule) ; clés `NOTIFUSE_HUB_MAIL_CLIENT_ID` / `_SECRET` de la Variable `nomad/jobs/notifuse` (`-staging`), posées par le
  Hub, rendues au conteneur en `HUB_MAIL_CLIENT_ID` / `HUB_MAIL_CLIENT_SECRET`. Absentes : le type `gmail_hub` est refusé, rien d'autre ne change.
- **Erreurs du Hub** typées (`domain.ErrHubGmail*`) : 412 à reconnecter, 429 plafond journalier (par boîte), 422 non relié,
  From différent ou plus d'un destinataire. Un profil Hub ne retombe JAMAIS sur un SMTP.

## Réponses sur notre domaine (VER-296)

- Un envoi d'un profil Gmail (Hub) porte `Reply-To: <12 premiers caractères du profil>+<UUID nu de l'envoi>@reponses.veridian.site`
  (`VERIDIAN_REPLY_DOMAIN`), sauf Reply-To choisi par l'utilisateur. **Le jeton rattache la réponse à SON envoi** : Gmail
  réécrit le Message-ID (mesuré le 19/12) et gmail.send ne permet pas de relire l'en-tête final. Détection (arrêt de
  séquence) et ingestion (« en réponse à ») lisent le jeton AVANT In-Reply-To, qui reste le secours. Préfixe partagé par
  deux profils : 451, jamais deviné. L'ancienne forme `<id du profil>@` reste reçue. MX `reponses.veridian.site` → `mx.veridian.site` (Cloudflare, posé le 19/12).
- Le MX (`mxgate.Profiles.WithReplyDomain`) range `<id>@` dans la boîte du profil, quel que soit l'espace ; aucune autre
  adresse du domaine n'est reçue (550, pas d'attrape-tout). Rapprochement par Message-ID cité, sortie de séquence et
  classement (`104`) : inchangés.

- **Le client ne voit pas ces réponses dans son Gmail**, sauf s'il ajoute la lecture ci-dessous. La carte le dit AVANT la connexion. La redirection (`78`)
  ne remplace pas : elle refuse l'adresse d'envoi du profil.

## Lire aussi les réponses dans ce Gmail (30/12/2026)

Robert, 30/12 : « au pire ils ont l'app password pour avoir le read aussi ». La lecture par Google (CASA) reste pour plus tard.

- Geste sur la carte du profil, `POST /api/veridian/emailProfiles.readGmail` (`internal/veridian/boxpassword/gmailread.go`, CLI `profiles:read-gmail`) :
  le mot de passe d'application est essayé UNE fois sur `imap.gmail.com`. Accepté, la boîte IMAP et son lien au **même** profil s'écrivent ensemble ;
  refusé ou muet, rien ne change. Une boîte déjà lue dans l'espace se rattache, jamais une seconde. L'envoi reste par le Hub. Administrateur seulement.
- **Une boîte liée change le Reply-To** (`veridianSetReplyTo`) : `<son Gmail>, <adresse à jeton>`. Le prospect répond aux deux. La copie du MX garde le
  rattachement exact même si le mot de passe est révoqué ; la copie Gmail porte le même jeton dans « À » ; même Message-ID, un seul mail affiché (`dedupsql`).
- Une boîte Gmail ne garde que les réponses et les refus liés à nos envois (`mailbox/scope.go`) : le courrier privé n'est pas rangé.
- La lecture apporte aussi les **refus d'adresse** : Google les renvoie dans le Gmail de l'expéditeur, que Mail ne voit pas sans elle.
- « Arrêter de lire » supprime la boîte et son mot de passe ; « Déconnecter » aussi. L'éditeur du profil ne montre ni serveur ni mot de passe.

## La carte

`VeridianConnectGmail` (accueil, assistant) et `VeridianConnectGmailButton` (page, dans une fenêtre) : mêmes deux phrases, même bouton
(`veridian_google_button.tsx`, écran Google dans la langue de la console, `&hl=`, charte Google : fond blanc, « G » en couleurs, « Continuer avec Google »). L'adresse du Hub est lue d'avance : une attente
au clic fait bloquer la fenêtre par Safari. Plusieurs écrans peuvent écouter le retour : un seul profil est demandé.

## Relier n'est pas prospecter (21/12/2026)

Une boîte reliée, quel que soit le type, naît **hors de toute campagne**. L'ajouter à la rotation est un geste explicite
(« Ajouter à la rotation », `emailProfiles.setUsage`), libre pour tout utilisateur. Avant, la liaison l'ajoutait d'office :
le 21/12, le Gmail de travail de Robert a écrit à 5 prospects froids sans qu'il l'ait demandé. Garde :
`TestVeridianRelierUneBoiteNeLAjouteAAucuneCampagne`.
**Aucune restriction propre à Gmail** (Robert, 21/12 : « ne fait rien imposer du tout on est comme lemlist c'est tout ») : ni
règle opt-in, ni refus, ni option grisée. Un Gmail s'emploie comme n'importe quel profil.

## Plafonds

Un profil Gmail (Hub) est un profil Gmail (`VeridianIsGmailProfile`) : départ 30/jour (chauffe), maximum 450 gratuit,
1 800 Workspace (`VeridianGmailHardMaxDailyCap`), cascade habituelle (`04`, `28`), affichés comme tout profil. Le Hub
tient aussi 450 / 1 800 sur 24 h glissantes : il reste l'arbitre (429).

## Code

| Brique | Où |
|---|---|
| Contrat, erreurs, adresse de réponse | `internal/domain/veridian_hub_gmail.go` |
| Client du Hub | `internal/veridian/hubmail/` |
| Transport, Reply-To par défaut | `internal/service/veridian_hub_gmail_transport.go` (2 lignes dans `smtp_service.go`) |
| Création `gmail_hub` | `internal/service/veridian_email_profile_create_service.go` |
| Domaine de réponse au MX | `internal/veridian/mxgate/directory.go`, `module/module.go` |
| Carte, bouton Google | `console/src/components/sending_profiles/veridian_connect_gmail.tsx`, `veridian_google_button.tsx` |
| Lecture en option | `internal/veridian/boxpassword/gmailread.go`, `veridian_read_gmail.tsx` |

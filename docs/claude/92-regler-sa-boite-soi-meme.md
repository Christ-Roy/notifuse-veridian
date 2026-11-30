# Régler sa boîte soi-même (25/11/2026)

**Pourquoi** : un client (25/11) avait réglé son application en STARTTLS sur 443, mot de passe de réception vide. Rien n'arrivait jusqu'à nous, donc aucun
journal ne le disait. Robert, le même jour, à propos des boîtes louées : tous les modes pour que ce soit simple à régler, et pouvoir exporter la boîte ailleurs.
**Portée** : tout espace. Réglages > Accès aux boîtes (console), API `mail.access.*`, CLI `mail:access-*` et `mail:export`.

| Besoin | Route | Règle |
|---|---|---|
| Désactiver, réactiver | `POST mail.access.setDisabled` (V81 `disabled_at`) | même mot de passe au retour ; connexions coupées ; la révocation reste définitive |
| Profil Apple | `POST mail.access.profileLink` rend une URL de 15 min ; `GET mail.access.profile?t=` (publique) | réglages seulement, JAMAIS de mot de passe ; l'appareil le demande une fois et s'en sert des deux côtés ; identifiants stables, réinstaller remplace |
| Test de connexion | `POST mail.access.test` | compare ce que la personne a saisi à `connection`, joint NOTRE porte (jamais l'adresse saisie), dit pourquoi un mot de passe juste n'ouvre plus ; 30 essais par 10 min |
| Derniers essais | dans `mail.access.list` (`attempts`, `attempts_since`) | en mémoire, bornés, remis à zéro au redémarrage ; « aucun essai reçu » = le réglage n'atteint pas la porte |
| Export | `GET mail.export` (mbox) | un à la fois par espace ; droit relu à chaque lot, perte de droit = connexion coupée, jamais un fichier tronqué |

- `closed_reason` : `holder_gone`, `address_removed`, `workspace_closed` (`Guard.Reason`, seule vérité).
- Le lien de profil est signé avec la clé de l'instance ; révoqué ou expiré = 404. Il tient sous 190 octets, tenu par test : au-delà de 213 l'écran n'a
  plus de QR (vu vide en staging le 25/11, lien de 220 octets).
- `connection` dit la sécurité comme un client mail (« SSL/TLS ») ; l'écran la lit par `securityCode`, jamais par `=== 'ssl'`.
- Écran : `console/src/components/settings/veridian_mailbox_*.tsx`. « Aucun essai reçu » n'est un diagnostic que 10 min après la création d'un accès.
  Porte muette = notre faute, dite comme telle. Captures relues le 25/11 (bureau, 390 px).
- Ports : `also` liste les autres réglages justes (fiche 93).
- `mail.access.test` répond par codes (`host`, `port`, `security`, `username`, `password_empty`, `door`, `credentials`, `access_open`, `can_send`,
  `not_suspended`, `profile_active`) ; la console les traduit.

## Retrouver son mot de passe : régénérer (30/11/2026)

**Pourquoi** : Robert, 30/11 : « les user ou admin doivent pouvoir exporter les creds de leur boîte pour les mettre dans leur client mail ». Constat en prod
(espace robertbrunon, accès d'essai créé le 30/11 puis révoqué) : l'écran « Régler mon application » donnait serveur, port, sécurité et identifiant, mais
JAMAIS le mot de passe, et disait « créez un nouvel accès ». Cause : la base ne garde que l'empreinte SHA-256 (`secret_hash`), donc rien à réafficher.

**Règle** : pas de révélation (il faudrait stocker le clair, chiffré, avec une clé à gérer). On **régénère** : `mail.access.resetSecret` rend le neuf une
seule fois, l'ancien cesse à l'instant, les connexions ouvertes avec lui sont coupées (`CloseSessions`). Route SANS idempotence (`writeRoute` interdit).
- Qui : le titulaire de l'accès ; pour un accès d'espace, propriétaire ou admin (`boxaccess.ResetAllowed`). Un admin ne touche pas à la boîte d'une autre personne.
- Refusé : clé d'API ou IA (`human_required`), accès révoqué (`revoked`, 409), boîte d'autrui (`not_yours`, 403). Un accès révoqué ne se rouvre pas.
- `mail.access.list` rend `can_reset` par accès (calculé pour l'acteur) et `workspace_id` ; aucun secret.
- IA : outil MCP `mail_access_settings` (lecture) : identifiant, serveurs, ports, sécurité, accès, chemin `/console/workspace/<espace>/settings/mailboxes`.
  Le mot de passe ne passe JAMAIS par l'IA. `TestCatalog_CeQuiResteDehors` ne laisse passer que cette lecture.
- CLI : `mail:access-reset --id I --secret-file F` (fichier 0600 neuf). Le serveur refuse un agent : la commande le dit et renvoie à l'écran.
- Console : « Régler mon application » propose « Créer un nouveau mot de passe » (Popconfirm) ; le neuf s'affiche une fois, en mémoire.

**Preuve prod (30/11/2026, espace robertbrunon, accès de test partagé sur la boîte de Robert, révoqué ensuite)** :
- Avant (`acces-boite-audit.mjs`, version d'avant le changement) : réglages affichés, aucun mot de passe, texte « créez un nouvel accès ».
- Après : bouton « Créer un nouveau mot de passe » présent, aucun mot de passe affiché (`acces-boite-audit.mjs`).
- Deux régénérations successives (`acces-boite-regenerer.mjs`) : réglages lus à l'écran = IMAP `imap.veridian.site:443` SSL/TLS, SMTP `smtp.veridian.site:443` SSL/TLS, identifiant = l'adresse.
- Bastion (IMAP et SMTP, sans envoyer de mail) : mot de passe courant OK en IMAP et en SMTP ; mot de passe précédent refusé (IMAP AUTHENTICATIONFAILED, SMTP 535).
- Accès de test révoqué, fichiers de secrets effacés.

## Épreuves
`boxapi/setup_test.go` (dont le cas d'origine), `boxaccess/attempts_test.go`, `mailapi/export_test.go` : 19 sabotages vus rouges.

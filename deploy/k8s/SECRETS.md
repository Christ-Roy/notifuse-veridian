# Secrets de Notifuse : noms et clés, JAMAIS de valeur

Ce fichier liste, pour chaque Secret Kubernetes attendu, ses clés, la clé d'environnement qu'elle alimente et d'où elle vient
aujourd'hui (Variable Nomad, lue par le template du job). Les clés gardent le **nom de la Variable Nomad** ; le mappage vers le
nom de variable de l'application est fait dans `valeurs-<env>.yaml` (`envSecret`).
Les valeurs restent dans le coffre et dans les Variables Nomad. Elles ne passent ni par git, ni par ce fichier.

Le secret `ghcr` (`pullSecret`) est posé par la plateforme dans chaque namespace. Il n'est pas décrit ici.

## Production : namespace `notifuse`

### Secret `notifuse-app`

Source : Variable Nomad `nomad/jobs/notifuse` (sauf mention). Facultatif = la clé peut être absente, la variable d'environnement
est alors absente (comportement Nomad conservé par `facultatif: true`).

| Clé dans le Secret | Variable d'environnement | Source Nomad | Obligatoire | Rôle |
|---|---|---|---|---|
| `NOTIFUSE_SECRET_KEY` | `SECRET_KEY` | `nomad/jobs/notifuse` | oui | Chiffre en base les réglages secrets (certificat du relais, jeton Cloudflare). **Doit être identique à la bascule, sinon ces réglages deviennent illisibles.** |
| `NOTIFUSE_ROOT_EMAIL` | `ROOT_EMAIL` | `nomad/jobs/notifuse` | oui | Compte racine |
| `NOTIFUSE_HUB_WEBHOOK_SECRET` | `HUB_WEBHOOK_SECRET` | `nomad/jobs/notifuse` | oui | Signature du webhook Hub |
| `SMTP_HOST` | `SMTP_HOST` | `nomad/jobs/notifuse` | oui | Relais SMTP sortant (envoi du système) |
| `SMTP_PORT` | `SMTP_PORT` | `nomad/jobs/notifuse` | oui | Port du relais SMTP sortant |
| `SMTP_USER` | `SMTP_USERNAME` | `nomad/jobs/notifuse` | oui | Identifiant SMTP sortant |
| `SMTP_PASS` | `SMTP_PASSWORD` | `nomad/jobs/notifuse` | oui | Mot de passe SMTP sortant |
| `SMTP_ADMIN_EMAIL` | `SMTP_FROM_EMAIL` | `nomad/jobs/notifuse` | oui | Expéditeur des mails système |
| `SMTP_SENDER_NAME` | `SMTP_FROM_NAME` | `nomad/jobs/notifuse` | oui | Nom de l'expéditeur |
| `NOTIFUSE_HUB_MAIL_CLIENT_ID` | `HUB_MAIL_CLIENT_ID` | `nomad/jobs/notifuse` | non | Client OAuth Hub ↔ Mail |
| `NOTIFUSE_HUB_MAIL_CLIENT_SECRET` | `HUB_MAIL_CLIENT_SECRET` | `nomad/jobs/notifuse` | non | Secret du client OAuth Hub ↔ Mail |
| `CLASSIFIEUR_URL` | `CLASSIFIEUR_URL` | `nomad/jobs/notifuse` | non | Classifieur d'intérêt (fiche 104). Absente = fonction éteinte |
| `CLASSIFIEUR_TOKEN` | `CLASSIFIEUR_TOKEN` | `nomad/jobs/notifuse` | non | Jeton du classifieur |
| `HUB_INVITATION_SECRET_NOTIFUSE` | `HUB_INVITATION_SECRET_NOTIFUSE` | `nomad/jobs/notifuse/stack` | non | Invitation d'un membre par le Hub (fiches 46, 86). Absente = route 503 |
| `HUB_API_SECRET_COURANT` | `HUB_API_SECRET_COURANT` | `nomad/jobs/notifuse/stack/notifuse` | non dans le HCL | Secret Hub ↔ Mail courant (VER-283, étape c). Le HCL le pose si présent |
| `HUB_API_SECRET_NEXT` | `HUB_API_SECRET_NEXT` | `nomad/jobs/notifuse/stack/notifuse` | non | Secret neuf pendant une rotation (accepté en plus du courant) |
| `VERIDIAN_OIDC_CLIENT_ID` | `VERIDIAN_OIDC_CLIENT_ID` | `nomad/jobs/notifuse/stack/notifuse` | non | Client OIDC inscrit au Hub (fiche 109). Absent = module inactif |
| `VERIDIAN_OIDC_CLIENT_SECRET` | `VERIDIAN_OIDC_CLIENT_SECRET` | `nomad/jobs/notifuse/stack/notifuse` | non | Secret du client OIDC |

Note : dans le HCL, `HUB_API_SECRET` (clé `NOTIFUSE_HUB_API_SECRET`) a été retiré le 14/12 et ne doit pas revenir.

### Secret `notifuse-pg`

| Clé | Variable d'environnement | Source Nomad | Rôle |
|---|---|---|---|
| `PG_SAAS_PASSWORD` | `DB_PASSWORD` | `nomad/jobs/notifuse` | Mot de passe du rôle `notifuse` sur pg-saas |

### Secret `pg-saas-ca` (certificat, pas un secret)

| Clé | Monté en | Source | Rôle |
|---|---|---|---|
| `ca.crt` | `/ac/ca.crt` (variable `PGSSLROOTCERT`) | `pki/pg-saas-ac-publique`, clé `ca_crt` | AC de pg-saas pour `sslmode=verify-full` |

**Avant la bascule vers k3s, cette AC doit être celle de la grappe qui sert réellement la base.** Voir `BASES.md`.

## Staging : namespace `notifuse-staging`

### Secret `notifuse-staging-app`

| Clé dans le Secret | Variable d'environnement | Source Nomad | Obligatoire | Rôle |
|---|---|---|---|---|
| `NOTIFUSE_SECRET_KEY` | `SECRET_KEY` | `nomad/jobs/notifuse-staging` | oui | Chiffrement des réglages secrets |
| `NOTIFUSE_ROOT_EMAIL` | `ROOT_EMAIL` | `nomad/jobs/notifuse-staging` | oui | Compte racine |
| `HUB_API_SECRET` | `HUB_API_SECRET` | `nomad/jobs/notifuse-staging` | oui | Secret Hub ↔ Mail (staging) |
| `HUB_WEBHOOK_SECRET` | `HUB_WEBHOOK_SECRET` | `nomad/jobs/notifuse-staging` | oui | Signature du webhook |
| `SMTP_HOST` | `SMTP_HOST` | `nomad/jobs/notifuse-staging` | oui | Relais SMTP sortant |
| `SMTP_PORT` | `SMTP_PORT` | `nomad/jobs/notifuse-staging` | oui | Port du relais |
| `SMTP_USERNAME` | `SMTP_USERNAME` | `nomad/jobs/notifuse-staging` | oui | Identifiant SMTP |
| `SMTP_PASSWORD` | `SMTP_PASSWORD` | `nomad/jobs/notifuse-staging` | oui | Mot de passe SMTP |
| `SMTP_FROM_EMAIL` | `SMTP_FROM_EMAIL` | `nomad/jobs/notifuse-staging` | oui | Expéditeur |
| `SMTP_FROM_NAME` | `SMTP_FROM_NAME` | `nomad/jobs/notifuse-staging` | oui | Nom de l'expéditeur |
| `NOTIFUSE_HUB_MAIL_CLIENT_ID` | `HUB_MAIL_CLIENT_ID` | `nomad/jobs/notifuse-staging` | non | Client OAuth Hub ↔ Mail |
| `NOTIFUSE_HUB_MAIL_CLIENT_SECRET` | `HUB_MAIL_CLIENT_SECRET` | `nomad/jobs/notifuse-staging` | non | Secret du client |
| `CLASSIFIEUR_URL` | `CLASSIFIEUR_URL` | `nomad/jobs/notifuse-staging` | non | Classifieur (absente = éteint) |
| `CLASSIFIEUR_TOKEN` | `CLASSIFIEUR_TOKEN` | `nomad/jobs/notifuse-staging` | non | Jeton du classifieur |
| `HUB_INVITATION_SECRET_NOTIFUSE` | `HUB_INVITATION_SECRET_NOTIFUSE` | `nomad/jobs/notifuse-staging/stack` | non | Invitation par le Hub |
| `VERIDIAN_OIDC_CLIENT_ID` | `VERIDIAN_OIDC_CLIENT_ID` | `nomad/jobs/notifuse-staging/stack/notifuse-staging` | non | Client OIDC du Hub de staging (jamais celui de la prod) |
| `VERIDIAN_OIDC_CLIENT_SECRET` | `VERIDIAN_OIDC_CLIENT_SECRET` | `nomad/jobs/notifuse-staging/stack/notifuse-staging` | non | Secret du client OIDC de staging |

### Secret `notifuse-staging-pg`

| Clé | Variable d'environnement | Consommé par | Source Nomad |
|---|---|---|---|
| `POSTGRES_PASSWORD` | `DB_PASSWORD` (application) et `POSTGRES_PASSWORD` (composant `db`) | `notifuse` et `db` | `nomad/jobs/notifuse-staging` |

## Hors Secret : réglages chiffrés en base

Le certificat du relais SMTP (`encrypted_veridian_relay_bundle`) et le jeton DNS Cloudflare (`encrypted_veridian_relay_cf_token`)
ne sont PAS des Secrets Kubernetes. Ils vivent dans les réglages système de la base, chiffrés avec `SECRET_KEY`. Le jeton peut aussi
venir de la variable `CLOUDFLARE_DNS_API_TOKEN` (non posée dans les HCL actuels). Conséquence : une copie de la base vers k3s n'est
lisible que si `SECRET_KEY` est identique.

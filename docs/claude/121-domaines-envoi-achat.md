# 121 · Achat des domaines d'envoi (règles de Robert, 26/12/2026)

Outil : `scripts/domaines-envoi/domaines.py` (`verifier-nom`, `creneau`, `proposer`, `acheter`), journal `achats.tsv`,
domaines déjà en service `existants.tsv`. Tests : `python3 -m unittest scripts/domaines-envoi/test_domaines.py`
(chaque règle vue rouge par sabotage le 27/12).

Les trois règles (Robert, 26/12) :
1. **Jamais même date ni même heure** : un achat par jour au plus, 4 jours d'écart, 9 h à 19 h (Paris), jamais l'heure
   d'un des 8 derniers achats, jour de semaine différent du précédent. `proposer` tire un créneau au hasard.
2. **Rien en commun** : .com inventé de 6 à 12 lettres, sans chiffre, tiret ni mot du courrier, aucune suite de 4 lettres
   ni début ou fin de 3 lettres partagés avec un domaine existant ou acheté.
3. **Prix coûtant seulement** : tier `standard` (Cloudflare vend au coût), achat = renouvellement, plafond 11,50 $.
   Mesuré le 26/12 : .com à 11,17 $.

Achat : par le coffre, deux empreintes (lecture du prix, puis achat). Depuis le 27/12 (coffre `dc3bfd6b`), un achat
sonne toujours, même dans une suite ; avant, `obrilune.com` est passé sans sonner (premier achat, test manuel).
Un domaine acheté attend 30 jours avant le premier envoi (`veridian-cluster/docs/MTA-CLIENTS-PAYANTS.md`), puis chauffe.
## Mise en service (`domaines.py mettre-en-service <domaine> [relais]`, `service.py`)

Idempotente, dans l'ordre : domaine d'envoi Notifuse de `robertbrunon` (clé DKIM, fiche `97`) ; zone (DKIM, `v=spf1
include:_spf-envoi.veridian.site -all`, DMARC `p=none` avec rapports sur le domaine lui-même, MX `mx.veridian.site`) par
`ops lease … -p "DNS Write" -z <domaine>` ; compte SMTP propre au domaine sur le relais (`envoi-<nom>@<domaine du relais>`,
32 caractères, posé au coffre seul `relais-mail/SMTP_ENVOI_<NOM>`) ; profil `<nom>-1` HORS rotation et EN PAUSE ;
`valeurs-prod.yaml` : `VERIDIAN_MX_DOMAINS` (`<domaine>=robertbrunon`, sans quoi l'attrape-tout ne range rien) et
`DOMAINES_SURVEILLES` (`<domaine>:<sélecteur>`), commit du fichier seul. Le profil sort de pause à la main après 30 jours.
Page d'accueil : `sites/<nom>/` (Worker à fichiers statiques, `ops wrangler <nom> -- deploy`, workers.dev fermé).

## Achat planifié et veille

- `~/all-cron/domaines-envoi/tour.job` (bastion, 15 min) : n'achète que si un relais est sous sa cible (`parc.tsv`, fixée par
  Robert), au créneau tiré, le premier nom du `vivier.tsv` propre et libre ; l'achat sonne (go de Robert), puis mise en
  service. Silencieuse quand le parc est plein. Elle reste sur le bastion : coffre, kubectl exec, git.
- Pod `domaines-envoi` (cron du projet Notifuse, 8 h 17) : registre (expiration > 45 j), MX, SPF, DKIM, DMARC, page ; autotest
  (DKIM inventé vu absent) ; code 1 = écart, 2 = non abouti, alerte `vrd-k8s-tache-echoue`. Éprouvé vert, rouge et non abouti le 27/12.
- Non fait : `track.<domaine>` (le suivi par infra, fiche `11`, attend une route Traefik et un certificat) ; la prospection est en
  texte seul, sans pixel.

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
Reste à écrire : mise en service (MX, SPF, DKIM, DMARC, `track.<domaine>` aligné fiche `11`, page d'accueil),
déclencheur sur la capacité (`profiles:gaps`), tâche planifiée du créneau.

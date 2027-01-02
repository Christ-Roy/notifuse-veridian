# 113 : sceaux serveur, routes du planificateur et liens de suivi (21/12/2026)

Origine : audit blanc des apps du 21/12/2026 (`~/veridian/casa/CHASSE-TROUS-APPS-2026-12-21.md`, section Notifuse),
plus un trou que l'audit n'avait pas vu (le jeton `/r/`).

## Ce qui était ouvert (mesuré en prod le 21/12, avant correctif)

| Route | Avant | Après |
|---|---|---|
| `POST /api/tasks.execute` | 400 à la validation, sans authentification : lançait une tâche par `{workspace_id, id}` | 401 `tache_non_signee` |
| `GET /api/cron` | public, déclenchait les tâches dues | 401 |
| `GET /api/cron.status` | public, état du planificateur | 401 |
| `/visit?url=https://example.org/` | 303 vers example.org | 403 |
| `/r/<jeton forgé>` | 303 vers n'importe quel site | 403 |

Le jeton `/r/` de l'amont est chiffré en AES-GCM par une clé **écrite dans le code public**
(`pkg/crypto/crypto.go`, `trackingObfuscationKey`) : n'importe qui en fabrique un. Il ne prouve rien.

## Le mécanisme

- `pkg/sceau` (paquet feuille) : deux clés dérivées de `SECRET_KEY` (HMAC, usage séparé), posées par
  `WireVeridian` (`sceau.Poser`). Même secret sur les deux exemplaires, donc mêmes clés.
- **Planificateur** : `TaskService.newDispatchRequest` signe (`veridianSignerDispatch`, en-tête `X-Veridian-Tache:
  <unix>.<hmac>`) méthode, route logique, horodatage et empreinte du corps. Fenêtre 5 min. La garde
  `internal/veridian/sceaux.Taches` refuse en 401 tout le reste. Aucun appelant externe (mesuré : ni all-cron, ni job
  Nomad, ni console, ni Hub) ; le planificateur interne appelle `ExecutePendingTasks` en direct.
  La CLI les classe `auth=interne` (`cron:run`, `cron:status`, `tasks:execute`) : elle n'appelle pas, explique et
  sort en 2 ; pour agir sur une tâche, `tasks:trigger` / `tasks:reset`. Test : `skills/notifuse-cli/tests/test_routes_internes.py`.
- **Liens** : `GenerateEmailRedirectionEndpoint` ajoute `?s=<sceau>` au lien `/r/<jeton>` (et `&s=` au repli
  `/visit`). La garde `sceaux.Liens` (devant le mux, autour de `activite.WrapClicks`) sert un lien scellé ; refuse en
  403 un `/visit` sans `mid`/`wid` (l'amont n'en produit jamais) et toute destination non http(s).

## Les liens déjà envoyés (sans sceau) : tolérance choisie

Un lien sans sceau reste servi si :
1. la destination est chez nous : l'hôte qui sert le lien, le domaine de Mail (`API_ENDPOINT`) ou le domaine
   personnalisé de l'espace (désinscription, centre de préférences, rendus par Liquid, écrits dans aucun modèle) ;
2. sinon, le message existe dans l'espace **et** une version de son modèle (contenu ou traductions) porte un lien
   vers exactement cet hôte (motif borné `//hote` suivi d'une fin d'URL : `//veridian.s` ne couvre pas
   `//veridian.site`, `//client.fr.evil.com` n'est pas `//client.fr`).

C'est la « liste blanche des domaines des campagnes », par message. Un lien forgé ne peut viser que les sites
que la campagne visait déjà. Une base injoignable vaut refus (403), journalisé `lien de suivi refusé`.

Mesure de couverture (prod, 21/12) : un seul espace a des clics récents (`nkierikillian`, 112 en 90 jours) ; ses
modèles ne portent que des hôtes en dur (le site du client, sa maquette, `wa.me`) et
`{{ unsubscribe_url }}` (chez nous). Limite connue : un lien dont l'HÔTE est construit par Liquid à partir d'une
donnée du contact (`href="{{ contact.site }}"`) n'est pas toléré sans sceau. Aucun cas mesuré.

## Preuves

- Tests : `pkg/sceau`, `internal/veridian/sceaux` (dont `ancien_pg_test.go` sur un vrai PostgreSQL),
  `pkg/notifuse_mjml/veridian_sceau_liens_test.go`. Vus rouges par sabotage de chaque garde.
- Tests d'intégration : l'APIClient et les appels bruts signent (`testutil.SignerRequeteTache`, `GetSigne`).
- Prod : voir le tableau ci-dessus, relu après déploiement.

## Hors de ce lot

- `GET /api/version` reste public : version et SHA d'un code publié en AGPL, lu par des sondes.
- `console/certificates/` (certificat auto-signé `CN=localhost` de développement) sorti du dépôt ; le serveur de
  dev ne passe en HTTPS que si les fichiers existent localement.

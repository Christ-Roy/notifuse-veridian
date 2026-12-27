# notifuse-veridian — fork Veridian de Notifuse

Fork dur de Notifuse (Go 1.26 + Postgres 17
+ React 18 + Vite + Ant Design). Branche de travail : `veridian` (push direct, la CI déploie) ;
jamais de commit Veridian sur `main`. Stack : `README.md`.

Le détail vit dans `docs/claude/NN-sujet.md` : **lire la fiche avant de toucher au sujet** ;
une brique neuve = une fiche + une ligne d'index.

## Les règles qui ne se discutent pas

1. **Zéro contournement (règle d'or, Robert, 10/06).** Jamais de
   cron bricolé, de store parallèle ou de job maison pour éviter l'API/la DB réelle de
   l'app. Un blocage (accès, credential) se débloque via le lead, il ne se contourne
   pas. Détail : CLAUDE.md racine `veridian-platform`.
2. **Ne jamais patcher un fichier upstream Notifuse.** Tout code Veridian vit dans des
   fichiers `veridian_*.go` au même niveau que l'upstream (code existant). Un handler à
   étendre se wrappe, il ne se modifie pas en place. → `02`
   **Depuis le 29/10/2026 (L0), le code NEUF vit dans `internal/veridian/<module>/`, se câble
   par `internal/app/veridian_wiring.go`, migre par `internal/migrations/veridian/`. Fichiers
   gelés (app.go, worker.go…) : une ligne de branchement max, garde
   `scripts/veridian/frozen-files-check.sh`. → `docs/veridian/MODULARITE.md`**
   **Exception (07/10/2026) : la console React (`console/`) est la nôtre**, plus fusionnée
   depuis l'upstream (Go seulement). Nouvelles pages dans des `veridian_*.tsx`. → `53`
3. **Zéro mail cold réel en test.** Preuves par `cold-simulate` (403 `staging_only` hors staging) ou le sink
   `smtp-sink` ; un vrai envoi exige `--real-send` et le GO du lead. → `05`, `13`, `14`
4. **La cascade de protection réputation est un empilement de gates dans le worker**
   (pause profil → circuit breaker → exclusion → throttle minute → daily cap → per-sender cap →
   sending window → relais ZEN → étalement → pré-filtre → anti-hash), résolue `broadcast → infra → workspace →
   défaut`. Retirer ou réordonner un gate sans relire toute la cascade grille un
   domaine d'envoi. Les plafonds se résolvent UNE fois (`veridianResolveCapLimits`),
   partagée avec `VeridianEffectivePlan` (API `emailProfiles.overview`) : ne pas les
   recalculer ailleurs. Ces portes vivent en mémoire : seul l'exemplaire leader envoie (`101`).
   → index « Cold outbound » ci-dessous, et `54,56,100,101`
5. **`DROP DATABASE` toujours `WITH (FORCE)`, et le record système supprimé AVANT la
   base (record-first).** Sinon la base workspace se recrée toute seule dans la
   seconde (le worker ré-élit un record encore vivant). Staging uniquement ;
   `canary*` et clients réels toujours exclus. → `39`, `40`
6. **Une cellule de la matrice HMAC cross-app ne se modifie jamais sans lire le code
   des deux parties** (Notifuse ET Hub). Le canonical string diverge selon le sens du
   flux pour le même secret — une doc qui contredit le code a déjà coûté une session
   P0 (2026-05-25). → `46`
7. **Promotion prod : l'agent propriétaire de Notifuse tranche, pas Robert** (🟢 CI
   verte / 🟡 smoke staging / 🔴 E2E on-premise / 💀 irréversible = SEUL tier qui demande
   go/stop à Robert). Auto-promotion : `[risk:low]` en 1re ligne du commit, ou
   `workflow_dispatch deploy_prod=true`. Un job rouge d'infra se relance (`gh run rerun --failed`). → `48`
8. **Pricing : générosité maximale gravée par Robert — zéro mur béton, zéro compteur
   visible, zéro limite enforced, y compris sur Free.** Tout enforcement de dimension
   exige une validation explicite contre `PRICING-VERIDIAN.md` (Hub). → `47`
9. **Toute réponse API qui embarque un Workspace passe par la redaction exhaustive
   des credentials.** Ne jamais réintroduire un secret (IMAP, SMTP, FileManager,
   LLM…) en clair dans une réponse HTTP. Seule exception : l'export opérateur SMTP/IMAP,
   HMAC Hub seul, jamais de cache. → `10`, `76`
10. **Migrations en Expand & Contract strict.** Le tag Docker précédent doit tourner
    sur le schéma actuel ; `DROP COLUMN`/`NOT NULL` sur une table peuplée = deux PR
    sur deux déploiements. → `48`
11. **Le rate-limit global de l'API reste câblé sur `a.mux`** (OWASP API4:2023) ; un
    garde-fou Husky/CI bloque si dé-câblé. → `44`
12. **Tout cross-app (identité, membership, billing) passe par le Hub, jamais
    app→app direct.** Un `hub_user_id` n'est jamais réécrit sur un user existant sans
    audit ni migration ; un lien différent est refusé, un lien ne s'écrit que si le Hub atteste
    l'adresse. Un utilisateur ne se crée, modifie, supprime qu'au Hub. → `45`, `80`, `89`
13. **Toute route `/api/*` (et méthode) a une commande CLI, la CLI embarquée = son MANIFEST, `docs/API.md` est
   régénéré (`cli-coverage-check.sh --ecrire`).** Garde au pre-push et en CI. → `77`, `111`
14. **Connexions : `DB_MAX_CONNECTIONS=50` par exemplaire, × (exemplaires + 1) sous le `CONNECTION LIMIT 150`
    du rôle** (posé dans la base, `veridian-cluster/docs/BASES.md` §10 ; les deux changent ensemble).
    Aucune batterie qui crée des espaces contre la prod. → `81`
15. **Base : `notifuse-pg.bases.svc` sur k3s depuis le 23/12** (rôle `notifuse`). Chaque base workspace est
    fermée à PUBLIC dès sa création (testé). Aucun `REVOKE` sur des tables (panne du 21/12),
    nom de 20 caractères max. → `81`
16. **Toute chaîne neuve de la console** : `lingui extract` (catalogues `.po` à jour) ET un `msgstr` français non
    vide, sinon la CI refuse (`Console build`, puis 3 tests de complétude). Lancer par `lourd`, jamais sur app-01. → `83`
17. **Un appelant = un jeton en cache, jamais un provision par appel** (JWT propriétaire en cache disque 0600,
    30 min, invalidé sur 401 ; un provision épuisait le quota de codes du client le 10/11). → `80`, `83`

## Relever plutôt que croire

Commandes de vérité (cluster, dépôt, secrets) : fiche `72`.

## Index des fiches (`docs/claude/`)

**Branche & conventions de code**
- `01` branche · `02` convention `veridian_*.go` · `50` conventions clés · `51` pas d'auto-attribution

**Cross-app Hub (contrat, secrets HMAC, pricing)**
- `45` invariants CONTRAT-HUB v1.5
- `46` secrets HMAC cross-app (v1 refusée, 29/11)
- `47` pricing — source de vérité
- `108` **accès hors OAuth** : inventaire et remplaçants (Robert, 11/12)
- `98` **activité Mail vers le Hub** par lots signés (§5.25)

**CI, tests, déploiement**
- `48` constitution CI — règles non négociables (tiers de promotion prod)
- `71` relais SMTP de soumission, certificat géré
- `72` commandes de vérité (relever plutôt que croire)
- `49` commandes tests (Makefile, PostgreSQL `testpg`)
- `41` sync upstream
- `42` déploiement GitOps · `101` **deux exemplaires, un seul leader** ; Traefik : nom neuf · `103` **écarts réparés seuls**
- `43` tests E2E Veridian

**Sécurité & API**
- `10` redaction exhaustive des credentials workspace API
- `76` export opérateur SMTP/IMAP
- `77` couverture CLI embarquée (route `/api/*` = commande, MANIFEST), distribution
- `111` **CLI, API et doc alignées** : garde (méthodes, fuite, MCP), `docs/API.md` généré, `appliquer`
- `44` rate-limit global de l'API (OWASP API4:2023)
- `113` **sceaux serveur** : planificateur signé (`tasks.execute`, `cron`), liens de suivi scellés, tolérance des anciens
- `96` CSP de la console (`VERIDIAN_CSP_MODE`, rapports `csp_violation`)
- `109` **connexion par le Hub, OIDC** (client `huboidc`, bouton unique, `prompt=none`, back-channel)
- `99` **Mon IA, « Connecter Claude »** : seul point d'entrée IA, `data-mon-ia`
- `104` **intérêt des réponses** (classifieur) · `105` **entrants de prospect** (`scope`, origine)
- `106` **classe du fournisseur à l'écriture** (trigger V95, worker MX, invariant 6 détecteur seul)
- `61` nœud webhook des automations : garde SSRF, secret chiffré, HMAC
- `75` lot L4 : aperçu e-mail en bac à sable, Liquid des contacts, mutants
- `80` identité : Hub source, `hub_user_id`, lien unique, `/api/hub/*`, code local fermé si relié
- `82` essai du Hub (jamais appliqué), signal d'activité ; `90` Réglages > Plan
- `83` MCP derrière la porte du Hub (JWT ES256, outils filtrés), installation `99`
- `110` **jeton d'app du Hub au mux** (ES256 → natif, `/api/*`) : `hubapi`
- `84` **boîtes louées** : une porte, Notifuse, aucun tiers
- `97` **domaines d'envoi** : DKIM d=<domaine du client>, SPF `_spf-envoi.veridian.site`, `sendingDomains.*`
- `81` capacité base : connexions, incident du 07/11
- `92` régler sa boîte soi-même : profil Apple, test, export ; `93` ports standard (prêts, fermés)
- `91` **ce qui dure après un retrait** : accès de boîte, flux, gel (`standing`)
- `114` **espaces supprimés** hors de la liste (`workspaces.list`, `user.me`)
- `89` **une personne du Hub = son `hub_user_id`, jamais son adresse** (résolveur unique)
- `88` organisation poussée par le Hub, lien espace → tenant, abonnement aux réponses
- `87` actions d'une autre app (jeton `act`), « Envoyer vers Mail »
- `86` un membre ne s'ajoute qu'au Hub : routes fermées (403)
- `95` **admin d'un espace** (posé par le Hub) : `VeridianAdministers()`, jamais `Role == "owner"`
- `85` réservoirs, activation par lots, code mode ; `94` import relu dans l'espace
- `79` CLI utilisateur à parité : qui peut quoi

**Base de données workspace**
- `39`-`40` DROP DATABASE WITH (FORCE), wipe orphelin + GC, record-first
- `119` **base partagée** (RLS) : conception, étapes, risques ; dépilage borné
- `120` **contrat KumoMTA** : champs, retour, ce qui gêne
- `121` **achat des domaines d'envoi** : trois règles de Robert, `scripts/domaines-envoi/`
- `122` **parcours gratuit du Hub** : 30/jour, `reponse.interessee`

**Cold outbound — débit, caps, warmup (protection réputation)**
- `03` throttle par provider · `04` plafond journalier · `08` débits et plafonds par infra · `19` classe par MX réel
- `21` follow-up prioritaire · `22` multi-SMTP round-robin · `23` fenêtre d'envoi · `25` jitter du throttle
- `27` exclusion de classes · `28` cap par SENDER · `29`-`30` warmup (rampe, cap total par infra)
- `31` réservation atomique des quotas · `32` profils multi-intégrations · `38` cap par classe et infra

**Cold outbound — contenu & tracking**
- `05` pixel par classe · `11` domaine de suivi aligné · `15` spintax · `26` anti-hash par classe · `33` pixel par infra

**Cold outbound — IMAP, bounce, réponses**
- `16` IMAP self-service · `17` rebond NDR → suppression (garde : l'espace) · `18` réponse du prospect → sortie de séquence
- `78` redirection des réponses de prospects par profil (V69)
- `13` E2E lifecycle cold

**Cold outbound — pré-filtrage & preuve anti-cramage**
- `20` pré-filtrage des adresses · `14` batterie E2E anti-cramage · `24` hygiène et conformité cold

**Console assumée, vérité d'un profil**
- `53`-`56` profils d'envoi (vérité, page, assistant), transactionnel / commercial (V61)
- `102` **modes d'un modèle** changeables : Texte, Visuel, Code MJML (import MJML, confirmations)
- `57` tableau de bord de prospection (lot 5) : `prospection.stats`
- `58` dépilage équitable de `email_queue` : relances avant J0, tourniquet
- `59` automations observables (conception) · `60` capacité d'un profil
- `62` `queue.explain` · `116` pause par MX · `117` premier contact vérifié · `118` arrêt auto (117/118 éteintes, Robert)
- `100` **étalement** sur la fenêtre (`VERIDIAN_PACING=off`)
- `107` rythme des passerelles : jitter 0,60, `logs:alternance`
- `69` plafonds et débits par défaut des 25 classes
- `64` garde réseau partagée (`pkg/netguard`) · `115` **relais Google interdit**, TLS strict vers le public
- `67` hôtes internes de confiance, invitations · `68` self-service du propriétaire
- `65` relances dans le fil du J0 · `66` pas de relance si le J0 n'est pas livré
- `70` politique par classe en données (presets JSON), priorité, stock (V66)

**Cold outbound — UI console & self-service**
- `06` réglages cold · `07` contacts par classe · `09` Gmail, mot de passe d'app · `112` **Connecter Gmail** par le Hub, réponses sur notre domaine · `12` config cold et IMAP

**Cold outbound — KPI, dashboard, events**
- `34` events cold↔web → Hub · `35` KPI cold · `36` 500 `bounce_type` · `37` erreurs du wrapper analytics
- `52` rendu au dépilage des emails d'automation (le modèle courant fait foi)

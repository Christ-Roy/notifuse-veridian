# Rate-limit GLOBAL de l'API (OWASP API4:2023, 2026-06-15)

Le `pkg/ratelimiter` upstream n'était appliqué qu'À LA MAIN, handler par
handler, et UNIQUEMENT sur les endpoints publics non-auth (subscribe /
preferences). TOUS les endpoints JWT/HMAC (dont le custom Veridian cold :
breakdown, attach-member, sso, automations.*) étaient sans rate-limit → trou
API4:2023 (Unrestricted Resource Consumption), critique vu que Notifuse va être
peuplé en prod. Fermé par un middleware GLOBAL en defense-in-depth.

- **Fichier veridian** : `internal/http/middleware/veridian_rate_limit.go`
  (`VeridianAPIRateLimitMiddleware`). Wrappe le handler racine → couvre TOUTES
  les routes du mux `a.mux` par construction. Limite par 2 dimensions
  indépendantes : **IP** (X-Forwarded-For premier hop, défaut 300/min) +
  **identité authentifiée best-effort** (user_id décodé du Bearer JWT SANS
  valider la signature, ou `x-veridian-app`+workspace HMAC ; défaut 600/min).
  L'identité est une clé de bucketing, PAS une frontière de sécu (un user_id
  forgé se fait juste limiter sur une autre clé ; la dimension IP reste). 429 +
  header `Retry-After`. Réutilise le RateLimiter PARTAGÉ `a.rateLimiter` (pas de
  2e goroutine de cleanup). Best-effort : `rl==nil` ou désactivé = passthrough.
- **Exemptions** : `/api/health`, `/api/version`, `/api/tenants/{id}/health`
  (observabilité + smoke CI) + flux HMAC Hub (`X-Veridian-Hub-Signature`
  présent : déjà protégé signature+anti-replay, et le cron reconcile Hub fait
  des rafales légitimes — limite basse = faux positifs `tenant_missing_app`).
  Tout ce qui n'est pas sous `/api/` (console SPA, assets, `/subscribe`,
  `/preferences`, `/health`, `/healthz`) n'est pas inspecté.
- **Config** : ENV `VERIDIAN_API_RATE_LIMIT_{ENABLED,PER_IP,PER_IDENTITY}`, lue
  AU CÂBLAGE dans le middleware (pattern `VeridianSecurityHeadersMiddleware` qui
  lit `CORS_ALLOW_ORIGIN`) — **PAS** d'ajout au struct `config.Config` upstream.
  Défaut activé + seuils sains ; valeur invalide → défaut (best-effort boot).
- **Garde-fou Husky/CI** : `scripts/ci/check-rate-limit-coverage.sh` (appelé par
  `.husky/pre-push` + step CI dans le job `test-mapping`). BLOQUE si le
  middleware global est dé-câblé d'app.go (règle 1). ALERTE non bloquant sur un
  `http.NewServeMux()` hors allowlist (`app.go` + `pkg/tracing` metrics) — un mux
  parallèle servant de l'API la bypasserait. Le script documente honnêtement ses
  limites (pas d'analyse de flot, ne vérifie pas les seuils).

⚠️ **Diffs INLINE supplémentaires** (rate-limit global) :

| Fichier upstream | Diff Veridian |
|---|---|
| `internal/app/app.go` | +câblage `middleware.VeridianAPIRateLimitMiddleware(a.rateLimiter, ...)` dans `Start()`, entre graceful-shutdown et tracing (rejet 429 avant les lookups DB paywall/frozen) |
| `.husky/pre-push` | +étape appelant `check-rate-limit-coverage.sh` (câblage bloquant, mux parallèle informatif) |
| `.github/workflows/veridian-ci.yml` | +step `Run check-rate-limit-coverage.sh` dans le job `test-mapping` (transverse, tous events) |

---


## Ne croire que ce qui est signé (26/11/2026, chasse sécu lot A)

- L'exemption HMAC exigeait seulement la PRÉSENCE de `X-Veridian-Hub-Signature` : `X-Veridian-Hub-Signature: x` sortait
  n'importe qui de toute limite. Elle vérifie désormais la signature (`veridianHubSignatureValid`, sans la consommer).
- Le seau par identité lisait le `user_id` d'un JWT non vérifié : un jeton forgé au nom d'une victime vidait SON seau (429
  ciblé). Seul un JWT HS256 signé par la clé de l'app ouvre un seau ; sinon, dimension IP seule. Le seau `x-veridian-app`
  (en-tête qu'aucun appelant entrant ne pose) est retiré.
- Les deux secrets arrivent par `internal/app/veridian_rate_limit_config.go` (une ligne d'`app.go`).
- **Compte de service plateforme du Hub (14/12)** : un jeton ES256 du Hub VÉRIFIÉ (`hubapi.Gate.PlatformService` : signature,
  iss, aud, portée de la méthode, `veridian_sujet=service` sans `veridian_org`) sur une route d'administration est exempté comme
  l'HMAC : même appelant qu'admet `AdminOrHMAC`, autre preuve. Sans cela l'e2e staging au jeton prenait 429 (300/min par IP),
  et le rapprochement du Hub en prendrait autant à sa bascule. Branché par `veridian_rate_limit_config.go` ; route de données,
  compte d'organisation, personne, jeton altéré ou HS256 restent comptés (tests hubapi et middleware, mutant vu rouge).

## Taille des corps et délai des en-têtes (01/01/2027)

`internal/veridian/bodylimit`, posé sur le serveur lui-même (une ligne d'`app.go`), donc pour toute route présente ou à venir : 10 Mo sans en-tête
`Authorization`, 64 Mo avec (un import de 100 000 contacts fait une trentaine de Mo). Au-delà : 413 `VERIDIAN_CORPS_TROP_GRAND`, avant lecture si la taille est
annoncée, sinon à la borne. En-têtes : 20 s. Aucun délai sur le corps ni la réponse : un import peut être lent, un flux dure.

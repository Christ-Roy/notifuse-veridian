
### Codes de connexion du Hub (10/11/2026)

Le provisionnement idempotent du Hub (`/api/tenants/provision`, une vingtaine d appels en quelques secondes à chaque ouverture de Notifuse depuis le Hub) génère un code de connexion à chaque appel et consommait le quota `signin` (5 / 5 min) de l utilisateur : sa propre connexion et la vérification de son code étaient refusées (« too many magic-code requests », 29 refus en 5 min pour arnaud.capitaine07). Les codes du Hub ont maintenant leur namespace (`veridian-magic`, 60 / 5 min) : le quota humain n est plus touché. Cause amont à corriger côté Hub : `resolve-autologin` appelle `provisionWorkspace` à chaque résolution.

## Langue d'un compte né du Hub : français (27/12/2026)
`veridianNewPerson` (`internal/service/veridian_new_person.go`) est la seule fabrique d'une personne créée par le Hub, et pose
`language = fr` (défaut du contrat, §5.12). Avant, l'amont posait `en` et la console suit `users.language`, pas le navigateur : 72
comptes humains sur 77 en anglais en prod. Les comptes existants ne sont pas touchés. Quand le Hub enverra la `locale`, elle passe par
cette fabrique.

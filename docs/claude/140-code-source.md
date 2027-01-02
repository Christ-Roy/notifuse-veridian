# 140. Le code source offert aux utilisateurs (AGPL-3.0, article 13)

Notre version de Notifuse est modifiée et servie en ligne : chaque utilisateur doit se voir offrir, gratuitement, le code de la version qu'il utilise. L'obligation vient de
l'usage, pas de la visibilité du dépôt.

- **L'archive** se fabrique dans l'image (`Dockerfile`, étape `source-archive`), par `scripts/source/archive.sh`, sur les fichiers mêmes qui construisent l'application. Liste
  fermée : un dossier neuf n'y entre pas seul. Ni essais, ni `docs/`, `todo/`, `CLAUDE.md`, `deploy/`, ni historique.
- **Servie** à `/code-source.tar.gz`, annoncée par `source_url` dans `GET /api/veridian/mode`, lien « Code source » au pied de la console. Jamais un lien mort : sans archive,
  ni lien ni page.
- **Éteint sans `VERIDIAN_CODE_SOURCE=on`** : allumé en préproduction, en production après l'avis de Robert (les clients verront ce lien).
- **Aucun nom de client dans le code publié** : les commentaires disent « un espace client » ; la liste des espaces clients jamais effacés est en empreintes
  (`prefixesClientsProteges`). Nos propres espaces peuvent y figurer.
- **Reste** : trois adresses de relais dans `pkg/netguard`, à passer dans `NOTIFUSE_OUTBOUND_INTERNAL_ALLOW`, réglage scellé posé AVANT de les retirer du code (sinon la
  lecture des retours s'arrête sans bruit).

**Preuve** : `scripts/e2e/code-source.py` clique le lien en préproduction et compare l'archive reçue ; `scripts/source/eprouver.sh` reconstruit les deux interfaces et les deux programmes depuis l'archive seule. `internal/veridian/codesource/codesource_test.go`.

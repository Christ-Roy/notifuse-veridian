# 131 · Opposition « ne m'écrivez plus » (VER-329, 01/01/2027)

## Ce qui se passe
Une réponse humaine qui demande à ne plus être contactée (« ne m'écrivez plus », « retirez-moi de vos listes »,
« désinscrivez-moi », « RGPD, supprimez mes données », « stop », « unsubscribe ») pose une **opposition** sur le contact,
pour **tout l'espace** (toutes les listes, toutes les séquences, campagnes et relances déjà en file).

- Détection : `internal/veridian/opposition/detect.go`, **règles**, pas le classifieur (son contrat v1 à labels fixes ne se
  modifie pas depuis Mail). Le texte est coupé avant la citation (« a écrit : », « Message d'origine », en-tête De/Envoyé,
  signature, lignes « > ») : notre pied de page cité ne compte jamais. Chaque phrase est testée seule.
- Précision d'abord : « pas maintenant », « rappelez-moi », « pour le moment », « ne m'appelez pas » restent `pas_interesse`.
- Effet : table `veridian_contact_opposition` (V111), une ligne par contact. La garde de file
  (`internal/veridian/suppression`, motif `opposed`, donc `contact_opposed` au discard) la lit à chaque envoi commercial
  (séquence, campagne, relance en file).
- Pourquoi une table neuve : `contact_lists.status` est réécrit par un import et ne porte pas la trace de la phrase ;
  la garde de suppression existante la lit déjà, elle est simplement étendue.
- Pas de clé étrangère vers le mail : la rétention de la boîte ne doit ni bloquer ni effacer une opposition.
- Phrase gardée **chiffrée** comme le corps (`SealText`). Journal : identifiants et motifs, jamais le texte.
- Levée : `POST /api/veridian/contacts.annulerOpposition` (`confirme: true`, administrateur de l'espace, jamais une clé
  d'API). Trace : `annulee_at`, `annulee_par`. Annuler ne relance aucun envoi. Une NOUVELLE réponse rouvre le blocage
  (l'annulation précédente disparaît avec elle : seule la dernière opposition est gardée).
- Lecture : `GET /api/veridian/contacts.opposition?workspace_id=&email=`. Statut, date et motif : tout membre de l'espace.
  Phrase et `message_id` : seulement si la personne peut lire le message (`message_history:read`, même contrôle que
  `messages.get`) et n'est pas une clé d'API. Sinon la phrase n'est pas rendue.
- Effacement : quand un contact disparaît (suppression physique, `DeleteContact`), le worker vide la phrase gardée des
  oppositions orphelines, sur tous les espaces, détection allumée ou non. La LIGNE reste (un import ne doit pas recontacter
  la personne). Pas de déclencheur sur `contacts` : verrou DDL sur la table partagée. Délai : un tour du worker (une minute).
- Casse : Record écrit `lower(contact_email)`, la garde et le store normalisent en minuscules.
- Sans réglage, rien ne s'allume : la détection est éteinte. La garde et les routes sont toujours branchées mais ne
  trouvent rien tant qu'aucune opposition n'existe.

## Réglages
- `VERIDIAN_OPPOSITION=on` allume la détection (absent ou `off` = éteint).
- `VERIDIAN_OPPOSITION_WORKSPACES` : ids, préfixes `x*`, ou `*`. Obligatoire quand on allume.
- `VERIDIAN_OPPOSITION_DEPUIS=AAAA-MM-JJ` (ou RFC3339) : seules les réponses reçues à partir de cette date sont examinées.
  Obligatoire quand on allume. **Aucun rattrapage** : les réponses antérieures ne sont jamais relues.
- Éteindre : retirer `VERIDIAN_OPPOSITION` (ou le mettre à `off`) et redémarrer. Les oppositions déjà posées restent actives.

## Simulation du rattrapage (non livré)
Relire les réponses `reply_human` antérieures au déploiement, par lots, en ne touchant que `veridian_contact_opposition`
et `opposition_verifiee_at`, après une lecture complète du périmètre par clé (contact_email). À relire par Robert avant.

## Preuves
- Jeu inventé de plus de 80 cas (`detect_test.go`) : oppositions, refus simples, cas douteux, positifs contenant « stop » ou
  « désinscri », citations de notre pied. Les faux positifs et négatifs sont listés dans le rapport de livraison.
- Garde testée sur base réelle (`suppression_test.go`, `TestChecker_oppositionPrimeEtSeLeve`).
- Store et configuration (`store_test.go`) ; worker avec faux lecteur (`worker_test.go`).

## Pièges
- Lever une opposition ne touche pas `contact_lists`, ni `replystop` (la réponse reste « reçue »).
- Les routes sont en exemption CLI (`scripts/veridian/cli-route-exemptions.txt`) : la CLI distribuée vit hors dépôt.
  Console à faire (vue fiche contact, vue message, bouton annuler avec confirmation).

## Index (CLAUDE.md du dépôt, à ajouter par la parente)
`131` **opposition « ne m'écrivez plus »** : réponse humaine → opposition de tout l'espace (garde `opposed`), phrase chiffrée, levée par un administrateur avec trace, éteinte par défaut.

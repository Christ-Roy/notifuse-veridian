# 124. La liste commune des adresses mortes (28/12/2026)

**Origine** : Robert, 28/12/2026 : « une amélioration évidentes ce serais de noter les mails en hard bounces sur odh pour ne plus les
réimporter ». Mesuré : 866 adresses avaient rebondi ; 12 réimportées dans un autre espace après leur rebond, 98 déjà présentes ailleurs et
encore envoyables. **Portée** : tous les espaces, mails commerciaux. Le transactionnel n'est pas concerné.

**Ce que c'est** (`internal/veridian/adressesmortes`, table système `veridian_adresse_morte`, V104). Une adresse dont un serveur a dit
qu'elle n'existe pas, dans un espace, n'est plus écrite dans aucun autre. Seule l'EMPREINTE est gardée, jamais l'adresse ni l'espace.

- **Entrée**, toutes les 2 minutes, par la copie meneuse : le rapport complet du serveur est lu, et seul un motif QUALIFIÉ entre
  (`domain.VeridianBounceReasonOf`) : `boite_inexistante`, `domaine_sans_boite`. « Relay access denied » n'entre que s'il vient du serveur du
  destinataire. N'entrent jamais : refus de notre IP, boîte pleine ou fermée, « mailbox unavailable » sans précision, code nu, rapport qui
  parle d'une autre adresse (redirection chez le destinataire). Troisième motif, `piege`, déposé par ODH seul.
- **Effet** : la garde finale de la file (`suppression`) refuse le mail comme un rebond de l'espace ; une inscription NEUVE, d'où qu'elle
  vienne, passe « bounced ». Une inscription ancienne garde son statut : la garde suffit. `contacts.import` rend `report.hors_envoi`.
- **Sortie** : la personne répond, ouvre ou clique un mail parti après le constat, ou retrait à la main
  (`notifuse-admin admin:adresse-morte --data '{"adresse":"…","retirer":true}'`). Les inscriptions fermées par la liste rouvrent. Un piège
  ne sort que par ODH : ces boîtes ouvrent et cliquent.
- **Chez le client** : jamais chez qui on l'a appris, jamais le mot « piège » (`adresse_non_utilisable`).

**Contrat avec ODH** (validé par la session infra le 28/12). `GET /api/veridian/adresses-mortes?depuis=&curseur=&limite=` : `{adresses:
[{empreinte, motif, constate_le, maj_le, retiree}], curseur}`.
`POST` : `{lignes: [{genre, empreinte | domaine, motif: "piege", constate_le, retiree}]}`, 5 000 lignes au plus, tout ou rien. Réponse :
`{appliquees, retirees, inchangees, a_relire: [{domaine, raison, contacts}]}`.
- `genre: domaine` : en clair, minuscules et punycode ; bloque aussi les sous-domaines. Rendu `a_relire`, sans être appliqué :
  `messagerie_grand_public`, `suffixe_public_partage`, `trop_de_contacts` (plus de 20 déjà présents, tous espaces), `domaine_illisible`.
- Route INTERNE : nom du Service k3s et aucun en-tête de frontal, sinon 404 identique à une route inconnue.
- Un jeton par geste, dont l'app ne connaît que l'empreinte (`VERIDIAN_ADRESSES_MORTES_LECTURE_SHA256`, `…_PIEGES_SHA256`) ; variable absente :
  404. 60 appels par minute.
- Empreinte = SHA-256 hexadécimal de l'adresse en UTF-8, blancs retirés AUX BORDS seulement (espace, tabulation, CR, LF), puis minuscules.
  Exemples dans `store_test.go` : ne jamais les changer d'un seul côté.

**Au passage** : un refus de politique écrit sans code 5.7.x (« 554 your IP address has a bad reputation », « 501 Mail rejected. SPF »)
passait pour un rebond dur. 94 personnes écartées à tort (relevé du 28/12, aucune remise). `ClassifyBounce` le reconnaît maintenant à son
texte. Les refus « SPF » relevés venaient de la redirection du destinataire vers une autre messagerie, pas de nos domaines.

**Le texte décide, dans les deux sens (29/12/2026)**. Gmail pose « 5.7.0 » quand la réponse du serveur distant n'a pas de code à elle :
« 5.7.0 smtp; 550 no such address here » passait pour un refus de politique, et la personne restait envoyable. Une adresse inexistante
écrite en toutes lettres est maintenant un rebond dur, quel que soit le code 5.x ; une réponse 4xx reste temporaire, un code cité au passage
ne suffit pas. À l'inverse, un refus qui vise l'expéditeur ou le contenu (« Emetteur invalide », « Sender address rejected », « detected your
message as spam ») n'est plus une adresse morte, même sous 5.1.x. L'écran (`mailbox/dsn.go`) suit la même règle. Relevé du 29/12 sur 1 307
refus : 2 personnes dans le premier cas, 14 refus neufs dans l'autre, 25 textes coupés avant le motif (rapports d'avant le 24/12), donc non
jugés. **Ne pas y ajouter** « Requested action not taken: mailbox unavailable » d'IONOS : son lien porte `i=ip`, mais sa page dit
« inexistante, inactive ou bloquée ». Pour le passé : la réparation horaire (fiche 103, `envoye_livre`) rejoue
les rebonds durs non appliqués, donc ferme d'elle-même les 2 personnes du premier cas ; les 14 de l'autre ne bougent pas seules.

# 105. Entrants de prospect : la réception ne montre que les réponses de prospects, et dit à qui on avait écrit

**But (Robert, 02/12/2026)** : « on devrait pouvoir lire que les réponses des prospects et si possible à qui on a écrit […]
faut fix ça sans vrai négatif ». Le bruit (Instagram, Google, Microsoft, TikTok, Chronopost, Zoho…) sortait en `other` ; les
vraies réponses de prospects aussi (fil non rattaché), et la fiche 104 ne prenait que `kind = 'reply_human'`.

## La règle (une seule source : `internal/veridian/prospect/prospectsql`)

Un entrant est **entrant de prospect** si, au choix :

1. il est rattaché à un de nos envois (`link` renseigné : Message-ID ou expéditeur connu) ;
2. son expéditeur a déjà été écrit par l'espace (`message_history`, ou envoi enregistré dans `veridian_mail_message`) ;
3. son domaine n'est ni une messagerie grand public ni un domaine Veridian, et une adresse contactée a ce domaine
   (le collègue qui répond) ;
4. son objet commence par `Re:` (ou `Fwd:`, `Réponse automatique :`) et reprend l'objet d'un envoi de l'espace ;
5. son objet commence par `Re:` (ou équivalent) **et** il est adressé à une de nos adresses (domaines `OwnDomains`).

Le reste est **hors prospection** : rien n'est supprimé, tout reste lisible (`scope=hors_prospection`, filtre « Hors prospection »).
Les rebonds de nos envois et les réponses automatiques de nos contacts entrent par les branches 1 à 3 (leur expéditeur ou le
contact visé a été écrit). La cinquième branche répond au cas mesuré le 02/12 : les réponses « Gravure laser » arrivent dans
la boîte de l'espace `robertbrunon`, l'envoi a été fait depuis `greenbeamcraft` (autre espace, autre base : la règle ne voit
pas l'envoi, elle voit l'objet `Re:` et l'adresse de destination, `jean-claude.benard@messagerie-nord-776.fr`).

## Où ça vit

| Brique | Où |
|---|---|
| Règle SQL, fonctions `veridian_webmail_domain`, `veridian_own_domain`, `veridian_subject_key` | `internal/veridian/prospect/prospectsql/prospectsql.go` |
| Migration Expand V93 (colonne `prospect` nullable, index, rattrapage) | `internal/migrations/veridian/v93_prospect.go`, lot `Prosp` dans `spec.go` |
| Calcul à l'ingestion, périmètre, origine | `internal/veridian/mailbox/prospect.go`, `ingest.go` |
| Périmètre de liste (`scope`), priorités, boîte client | `store.go` (`Filter.Scope`), `mailapi/service.go` (défaut `prospect`), `interest.go`, `boxview.go` |
| Classifieur (fiche 104) : ne classe que les entrants de prospect | `interest.go` (`pendingScope`) |
| CLI | `~/.claude/skills/notifuse-cli/bin/notifuse_mail.py` (`mail:list --scope`, lignes « ↳ notre envoi »), copie `internal/http/agentcli` via `scripts/veridian/sync-agent-cli.sh` |
| MCP | `internal/veridian/mcp/tools_code.go` (`mail_list.scope`, `mail_priorities.origine`) |
| Console | `components/mail/veridian_mail_rules.ts` (`PerimetreFilter`, `scopeParam`, `NATURE_KINDS.reponses` = reply_human + other), `veridian_mail_filters.tsx` (pastilles Prospects / Hors prospection / Tout), `veridian_mail_list.tsx` (ligne « En réponse à notre message »), `pages/InboxPage.tsx` |

Défaut de l'API `mail.messages.list` : `scope=prospect` (sauf `all`). `mail.events` (flux CRM), `mail.messages.get` et les envois ne sont pas filtrés.
Une ligne NULL (pas encore calculée, historique avant V93 ou binaire antérieur) reste visible : aucun faux négatif par défaut.

## Origine (« à qui on a écrit »)

Chaque entrant de prospect porte `origine` : notre envoi rattaché (`mode: lien`), à défaut le dernier envoi à ce contact
(`mode: dernier_envoi`) ; champs `id`, `from`, `subject`, `occurred_at`, `lien` (`/inbox?message=<id>&onglet=conversation`).

## Mesure (02/12/2026, 90 jours, par l'API `notifuse-admin --env prod`, 10 espaces avec boîte)

Mesure faite par `mail:list` (liste sans `link`) : le rattachement est approximé (`kind` reply_human, bounce, dsn = rattaché),
« écrit » = destinataires des sorties de l'espace. Chiffres indicatifs ; le compte réel après bascule est donné en bas.

| Espace | Entrants 30 j | Prospect 30 j | Hors 30 j | Entrants 90 j | Prospect 90 j | Hors 90 j | other prospect 30 j |
|---|---|---|---|---|---|---|---|
| animalsd | 714 | 710 | 4 | 954 | 948 | 6 | 11 |
| arnaudcapitaine07 | 198 | 85 | 113 | 652 | 137 | 515 | 1 |
| greenbeamcraft | 510 | 506 | 4 | 510 | 506 | 4 | 6 |
| guilhemjacquet | 146 | 71 | 75 | 306 | 124 | 182 | 9 |
| ilumphotos | 50 | 47 | 3 | 50 | 47 | 3 | 2 |
| nkierikillian | 1585 | 1 | 1584 | 4745 | 4 | 4741 | 0 |
| robertbrunon | 492 | 296 | 196 | 2133 | 1441 | 692 | 171 |
| **Total** | **3695** | **1716** | **1979** | **9350** | **3207** | **6143** | **200** |

Avant : la réception « Réponses » ne montrait que `reply_human` (84 sur robertbrunon en 30 j). Après : `reply_human` + les `other`
de prospects (171 de plus sur robertbrunon en 30 j).

## Relecture des « hors prospection » sur 30 jours

Relu : les 1 527 lignes d'expéditeurs personnels ou webmail, une à une (expéditeur et objet) ; les ~450 autres, expéditeurs
génériques (noreply, news, info…), par domaine (SeLoger, LinkedIn, Google, Instagram, Microsoft DMARC, Airbnb, Uber, NBA…).
Aucun prospect identifié parmi elles. Cas douteux, laissés en « hors »,
lisibles d'un filtre, à trancher par Robert :

- `essai.quatre4@gmail.com` « Laser » (greenbeamcraft et robertbrunon, 22 j) : un mot, pas de `Re:` ;
- `contact@partenaire-essai.example` « Notre collaboration » (29 j) : humain, partenaire ;
- `rh-essai@organisme-essai.example` « CF - Ressource Handicap Formation », « Suite échange… » : humain, organisme ;
- `envoi.essai@em.example` « Demande de solution de location professionnelle » (espace nkierikillian, 13 j) : demande entrante ;
- `dt12345@location-essai.example` « Devis Sixt » (27 j) ;
- `m.martin@regie-essai.example` « Réponse automatique : Rénovation et dépannage… » (guilhemjacquet, 22 j) : auto-réponse à un envoi
  d'un autre espace (`reply_auto` hors liste de priorités) ;
- `contact@bbox.fr` « Réponse automatique » (greenbeamcraft, 1 j), `ecrire@mairie-essai.example`, `essai87@gmx.fr` :
  auto-réponses sans objet ni destinataire reconnu.

## Pièges relevés

- Une réponse peut arriver dans un espace dont l'envoi est dans un autre (cas Gravure laser) : la règle par espace ne voit pas
  l'envoi ; la branche 5 (objet `Re:` + adresse à nous) le rattrape. Un espace qui lit une boîte « replies » (fiche 91/boîte) ne
  stocke pas le courrier sans rattachement : ce cas reste hors de la règle, à traiter à part.
- Le schéma de test `message_history` ne porte que les colonnes du test : la fixture doit écrire `contact_email` (pas l'id).
- Les tests de boîte insèrent des expéditeurs inconnus : ils sont maintenant hors prospection, la fixture les pose `prospect = TRUE`.
- `mailboxtest.NewStore` : `search_path` dans le DSN (une connexion rouverte après un flux SSE annulé perdait le schéma).

## Épreuves

- Go PostgreSQL réel (`VERIDIAN_TEST_REQUIRE_PG=1`, base jetable, lancé par `lourd --go`) : `prospect_pg_test.go`
  (`TestProspect_Regle` : une cellule par branche, Instagram, Google, newsletter, webmail, collègue webmail ; `_Rattrapage` :
  migration V93 sur les lignes existantes, une sortie jamais calculée ; `_PerimetreEtOrigine` : défaut, hors, tout, priorités,
  origine lien et absente ; `_Mutants`).
- Mutants vus rouges (`TestProspect_*`) : sans webmail, sans Re:, sans contact écrit, sans lien, sans branche 5, priorités `reply_human` seul.
- Console : `veridian_mail_perimetre.test.ts`, `InboxPage.test.tsx` et `veridian_mail_rules.test.ts` mis à jour ; chaînes lingui
  et msgstr français ajoutés à `fr.po`.
- Non fait ici : capture de la console en prod (`scripts/e2e/csp-parcours-prod.py`) et compte réel après bascule.

## Lot (b) abandonné (02/12/2026)

Contrôle « expéditeur contacté depuis l'identité dans l'espace propriétaire » : abandonné. Sous la garde actuelle (adressé à une identité, expéditeur technique exclu), il ne retrouve aucun cas que la règle ne retient pas déjà ; il ne servirait que si la garde était resserrée, et Robert veut d'abord zéro faux négatif.

## Origine résolue par référence (02/12/2026)

Pour un entrant adressé à une identité, l'origine est retrouvée dans l'espace propriétaire de l'identité : notre envoi dont le
Message-ID est cité par In-Reply-To ou References (mode `reference`, avec sujet, date et adresse). Un envoi cité l'emporte sur
« dernier envoi à ce contact ». Absent : mode `identite` (adresse seule). Mutant « sans référence » vu rouge.

Preuve prod (02/12/2026, a452b27f servi) : `mail:get robertbrunon --id a127dc4b-501e-40bb-80a5-c953849885a8` affiche « ↳ notre envoi (reference) », sujet « Re: Cave de Saint Chinian : un graveur laser à Sèvres ? », 19/11/2026 13:26 ; capture de la liste Prospects filtrée sur « Chinian » : ligne en « En réponse à notre message » ; la fiche de la réponse affiche le même bloc (libellé « À qui on a écrit » absent de cette version prod). CI a452b27f : échec transitoire staging « redirect count exceeded », relancé.

## Envoi commercial et reclassement V96 (02/12/2026)

Règle : un prospect ne naît que d'un envoi commercial (campagne ou automation, lien `broadcast_id` / `automation_id`) ou d'une identité d'un profil d'usage commercial. Un envoi manuel, transactionnel ou logistique n'en crée jamais. Le registre d'identités ne retient que les profils commerciaux (`IdentityOwnersOf`). V96 (`Reclassement`, lot Prosp) recalcule tous les entrants dans les deux sens, amorce `IdentitesCommerciales` (16 adresses au 02/12).

Mesure prod, 30 jours depuis le 02/11, avant (fichiers du jour) / après (4ff02f46 servi) :
- animalsd : prospect 721 → 701, hors 12 → 32. Sortis 31 : fournisseurs et logistique ASD (asd38, alpina-savoie, petfood-concept, rpinformatique). Entrés 11 : rebonds et désabonnements de campagne.
- robertbrunon : prospect 311 → 313, hors 184 → 182. Sortis : une demande interne (identité `robert.brunon@veridian.site`, plus commerciale) et deux mails CRM internes.
- greenbeamcraft : prospect 521 → 522, hors 0.
- Preuves : « Gravure laser » et les autres réponses aux envois commerciaux restent prospects.

Bascule ASD Logistique (7d570cd3) : `profiles:set-usage --usage transactional` n'a pas seulement changé l'usage. Il a déplacé le rôle transactionnel de Brevo (9db409c1) vers Logistique et levé la pause. Brevo remis en transactionnel (`profiles:set-usage 9db409c1… --usage transactional`) ; état : Logistique `unassigned`, non en pause, pas de conflit. Retour à l'état d'origine (commercial, en pause) : `profiles:set-usage 7d570cd3… --usage commercial` puis `profiles:pause` (décision de main).

Épreuves : `lourd` ne transmet pas `VERIDIAN_TEST_POSTGRES_DSN` (les tests PG sont ignorés en silence) ; exécution réelle par conteneur Go sur un réseau Docker privé. Mutants vus rouges : envoi sans filtre commercial (M1), journal sans filtre (M2), registre sans filtre d'usage (M3), reclassement sans retrait (M4). Console : 77 tests verts, mutant de `excludeRefus` rouge puis restauré.

Écarts babacargarnie1e990 : les cartes « contacts classés aucune classe » du 01/12 21:07 restaient dans l'historique « Appliqué automatiquement » malgré V95 (a3ce8165 servi). Corrigé par b0d72362 (historique limité aux 24 h).

## Vue « Réponses » sans automatiques, seuil d'intérêt (03/12/2026)

Robert : « dans réponses ne pas afficher les automatiques » et « un paramètre pour filtrer les réponses sous un seuil
d'intérêt ». La vue « Réponses » écarte `pas_interesse` ET `auto_reponse` (`exclude_label=pas_interesse,auto_reponse`) ;
les boutons « Refus » et « Réponses automatiques » de Plus de filtres les réaffichent (URL `refus=oui`, `auto=oui`).
« Intérêt minimum » (Tous, 25+, 50+, 75+, URL `min`) envoie `interest_min` : un message pas encore noté (≈ 8 s après
l'ingestion) est masqué tant qu'un seuil est actif. Tri par défaut : date, le plus récent en haut (`sort` absent).
Règles : `vueListParams`, `interestListParams` (`console/src/components/mail/veridian_mail_rules.ts`).

## Le Gmail personnel d'un client (28/12/2026)

Robert, sur l'espace d'Arnaud : « pourquoi y'a des vieux mail […] faut que ce sois que la prospection ». Mesuré : 756 publicités (Temu,
LinkedIn, Boulanger…) marquées « réponse de prospect » chez `arnaudcapitaine07`, 6 601 chez `nkierikillian`.
- **Cause.** La branche « adressé à une identité commerciale » : quand cette identité est le Gmail d'une personne, tout son courrier y
  arrive. Désormais, une adresse de messagerie grand public exige en plus une marque de réponse (« Re: ») dans l'objet. V103 retire la
  marque aux lignes déjà rangées, à elles seules ; rien n'est supprimé.
- **Portée « replies » d'une boîte personnelle** (`InBoxScope`) : la réponse d'un contact écrite dans un mail neuf, sans référence à notre
  envoi, est gardée. Une boîte de service (`commerciale@`, `logistique@`) reste stricte.
- **Purge d'une boîte personnelle** (`PurgePersonalSQL`), seulement quand la portée est ÉCRITE sur le profil : elle ne retire que des
  `other` que rien ne relie à un envoi. Chez Arnaud : 893 retirés, les 132 réponses et rebonds restent (l'ancienne purge en perdait 19).
  Les mails restent dans Gmail : seule la copie de Notifuse part.

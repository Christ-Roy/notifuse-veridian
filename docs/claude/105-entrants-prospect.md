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

- `jacquesneyret4@gmail.com` « Laser » (greenbeamcraft et robertbrunon, 22 j) : un mot, pas de `Re:` ;
- `edalphin@langues-coaching.com` « Notre collaboration » (29 j) : humain, partenaire ;
- `rhf-ara@agefiph.asso.fr` « CF - Ressource Handicap Formation », « Suite échange… » : humain, organisme ;
- `beriza.belaid@em.com` « Demande de solution de location professionnelle » (espace nkierikillian, 13 j) : demande entrante ;
- `dt42347@sixt.com` « Devis Sixt » (27 j) ;
- `m.bendris@regiepedrini.fr` « Réponse automatique : Rénovation et dépannage… » (guilhemjacquet, 22 j) : auto-réponse à un envoi
  d'un autre espace (`reply_auto` hors liste de priorités) ;
- `contact@bbox.fr` « Réponse automatique » (greenbeamcraft, 1 j), `ecrire@mairie-saintgenislaval.fr`, `rocassjhb87@gmx.fr` :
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

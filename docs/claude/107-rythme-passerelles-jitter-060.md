# 107 · Rythme des passerelles anti-spam : jitter 0,60 (02/12/2026)

## Constat (mesuré, 01-02/12, robertbrunon)
Le 02/12, 18 envois à 37,0 min pile : la classe `security_gateway` (0,027/min, seau d'un jeton) libérait son jeton à
instant fixe, et le jitter ne dispersait que les re-contrôles. Fiches 25 et 100, et `veridian_provider_throttle.go`.
Correctif de code : commit `49778640` (retenue d'instant, éditeur de passerelle, tourniquet `VeridianRotateByKey`),
tests `8a93cd28`.

## Pourquoi 0,60
Avec ±35 %, le coefficient de variation des écarts reste autour de 0,20 (sous la cible de 0,25) et des écarts
identiques à la seconde apparaissent. À 0,60 : facteur de retenue dans [0,4 ; 1,6] × intervalle, seau rechargé à
(1 − 0,6) = 0,4 × intervalle. Aucune rafale : un second envoi de la classe ne part pas avant 0,4 × intervalle.

## Niveau où la valeur est posée
Cascade `broadcast → infra → workspace → défaut`. Sur les espaces cold, le 0,35 était posé au niveau **workspace**
(`settings.veridian_jitter_pct`), sans valeur au niveau infra ni broadcast. Pose à 0,60 par la commande :

    notifuse-admin settings:set <espace> veridian_jitter_pct 0.6

Espaces concernés : robertbrunon (0,35 → 0,6), ilumphotos (0,35 → 0,6), greenbeamcraft (absent, défaut 0,30 → 0,6).
guilhemjacquet et arnaudcapitaine07 ont 0,35 mais aucune classe bridée : jitter sans effet, non modifiés.

## Valeurs lues par API (`notifuse settings:get <espace>`)
| Espace | Avant | Après |
|---|---|---|
| robertbrunon | 0,35 | 0,6 |
| ilumphotos | 0,35 | 0,6 |
| greenbeamcraft | absent (défaut 0,30) | 0,6 |

## Commande de retour
    notifuse-admin settings:set robertbrunon veridian_jitter_pct 0.35
    notifuse-admin settings:set ilumphotos veridian_jitter_pct 0.35
    # greenbeamcraft n'avait pas de valeur : retour = retirer la clé (défaut 0,30), à confirmer avant emploi

## Simulation (journée de 18 envois passerelles, 20 graines, `TestClassRotationDay_At060_RuleAndMetrics`)
- CV des écarts : 0,246 à 0,398 (19 graines sur 20 au-dessus de 0,25).
- Écarts identiques à la seconde : au plus 1 par journée (1 graine).
- Plus longue série du même éditeur, tant que deux éditeurs restent : 1.
- Plus court écart : 14 min 53 s, plancher 0,4 × intervalle = 14 min 49 s : règle tenue.
- Mutant jitter 0,90 (ou 20 saisi en pourcentage, borné à 0,9) : 18 graines sur 20 descendent sous le plancher (rouge).

## Points ouverts
- `animalsd` porte `veridian_jitter_pct = 20` (valeur en pourcentage, non en fraction). Borné à 0,9 par le
  résolveur, il permet des écarts à 0,1 × intervalle : à corriger par décision (non modifié ici).
- Mesure réelle après 8a93cd28 : aucun envoi depuis le déploiement (22:09 UTC le 02/12), la fenêtre rouvre le
  03/12 à 07:00 UTC.

## Alternance des éditeurs : mémoire des envois PARTIS (11/12/2026)

Mesuré le 03/12 (robertbrunon, 10:54-12:22) : trois envois de suite vers Mailinblack alors que la file comptait dix
éditeurs. Cause : le tourniquet mémorisait la clé de la DERNIÈRE ENTRÉE DU LOT réordonné, souvent une entrée bridée
puis replanifiée, jamais celle de l'envoi parti ; et la fenêtre de 8 ne voyait pas les passerelles plus loin.

- Le lot garde la clé de chaque entrée (`veridianOrderBatch`) ; l'envoi réussi (`veridianObserveSent`) la relit
  (`veridianRememberSent`) et la mémorise, globalement et PAR CLASSE.
- `domain.VeridianPreferOtherKeyPerClass` : la première entrée de chaque classe ne repart pas de la clé du dernier
  envoi parti de cette classe si une autre clé de la même classe attend dans le palier (tout le palier, sans fenêtre).
  Jamais au travers d'un palier (priorité, relance).
- Épreuve : `TestClassRotationProdLoop_NoSameEditorTwiceInARow` rejoue la boucle de prod (une passerelle par lot,
  d'autres classes partent entre deux) ; rouge si la préférence par classe est neutralisée, rouge si le crochet
  d'envoi ne mémorise plus (`TestVeridianObserveSent_RemembersSentEditor`).
- Mesure réelle : plus longue série d'un même éditeur sur un jour d'envoi, tant qu'au moins deux éditeurs attendent.
  Commande : `notifuse logs:alternance <espace> --since <RFC3339> [--until …] [--json]` : l'éditeur vient de `trace.editor`,
  posé au dépilage depuis le 11/12 au soir (avant : « ? », lu alors au MX à la main).
  11/12 robertbrunon : avant correctif 12 envois, plus longue série 2 (deux fois) ; après (14:40-18:00 UTC)
  6 envois, 4 éditeurs, plus longue série 1. Échantillon court : relire la journée pleine du lundi 14/12.

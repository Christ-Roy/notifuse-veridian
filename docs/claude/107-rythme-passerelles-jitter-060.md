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

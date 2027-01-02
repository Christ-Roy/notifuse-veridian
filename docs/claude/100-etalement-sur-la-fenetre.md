# 100. Étalement des envois commerciaux sur la fenêtre (27/11/2026)

Demande de Robert (27/11) : « on devrait prendre la fenêtre de temps pour espacer le plus possible les mails ».

## Le constat mesuré

`greenbeamcraft`, 27/11 : 87 envois entre 07:00 et 10:41 UTC, écart médian 70 s, 42 envois à moins d'une minute du
précédent, pour une fenêtre de 8 h à 19 h (Paris). Les jours précédents, même forme : départ à 07:00 pile, médian de 2
à 6 min, des rafales à 10 s. Cause : les débits sont posés PAR CLASSE de fournisseur destinataire (ovh 0,15/min, orange
0,05/min…) ; vingt-cinq classes qui avancent chacune à son rythme font plus d'un envoi par minute pour le profil, et le
plafond du jour (chauffe 300) se vide le matin. Aucune porte ne répartissait ce qui reste à envoyer sur ce qui reste de
fenêtre.

## La règle (`internal/service/queue/veridian_pacing.go`)

Après un envoi commercial (séquence, campagne) d'un profil, le suivant attend

    intervalle = minutes d'ouverture restantes / (envois utiles restants + 1)

dispersé de ±30 % (même amplitude et même cascade que le jitter du débit de classe, fiche 25 ; `*0` = sans dispersion),
borné à 90 min. Les deux termes viennent du plan du profil (fiche 60 : somme des classes bornée par la chauffe, les
plafonds et le stock dû), c'est-à-dire du calcul que montre l'écran Profils d'envoi : aucun second calcul de capacité.
Le plan est relu toutes les 2 min par espace (`service.NewVeridianPacingPlanner` sur
`veridianComputeProfilesOverview`, le calcul de l'aperçu sans sa porte d'authentification) ; entre deux lectures, les
envois du processus sont décomptés. L'intervalle se recalcule à chaque examen : du stock qui arrive, ou du retard pris,
raccourcit l'attente.

- **Attente relue de près** (02/01/2027, mesuré par le Hub en prod : quatre mails dus en 15 min, pas de 6 min, le
  quatrième jamais parti). L'échelle de réveils du 25/12 donnait à chacun son heure d'avance, au pas du premier
  envoi : un plan lu pendant que le stock arrive, ou une dispersion longue, restait figé pour toutes. Les
  10 premières entrées d'un profil sont relues à leur créneau et au plus tard toutes les 2 min
  (`veridianWakeLadder.nextFor`) ; les suivantes gardent l'échelle. Un plan qui ne compte pas l'entrée présente vaut
  « 1 restant », jamais « pas d'étalement ». **Éteint sans `VERIDIAN_PACING_RELECTURE`** : `on` pour tous, ou une liste
  d'identifiants exacts (pas de préfixe : un client nomme son espace).

- **Dernières minutes** (02/01/2027, mesuré en prod du 16/12 au 01/01 : les derniers mails à dix secondes d'écart, parfois une). Quand débit × minutes
  restantes passe sous 1 pour chaque classe, le plan annonce zéro envoi utile et l'étalement s'effaçait. Le dernier rythme tient désormais jusqu'à la
  fermeture. Même réglage que la relecture de près. Simulé sur des réglages réels (`veridian_pacing_journee_test.go`) : rien de perdu, 41 s au moins.

- **Place dans la cascade** : porte `pacing`, la dernière, dans l'évaluation de chaque candidat du pool
  (`veridianEvaluateCandidate`). Elle est LUE avec les portes sans effet de bord ; le jeton de débit de classe n'est
  pris que si le créneau est libre, et le créneau n'est réservé que si la classe passe aussi. Un profil qui vient
  d'envoyer passe la main au suivant du pool ; tous occupés = report avec la raison `pacing` (fiche 62) et le délai du
  créneau le plus proche.
- **Ne gouverne pas** : le transactionnel et les mails écrits depuis la boîte, un profil sans fenêtre, une capacité
  illimitée ou non mesurée, un plan illisible (la porte laisse passer, les plafonds tiennent toujours).
- **Coupe-circuit** : `VERIDIAN_PACING=off` dans le job.
- **Créneau rendu si rien ne part** (27/11, mesuré en prod une heure après la mise en ligne) : greenbeamcraft n'envoyait
  plus rien, chaque créneau de 4 min étant pris par une entrée ensuite refusée par la réservation atomique du quota
  (`quota_denied`). Le créneau réservé à la sélection est rendu si l'entrée ne part pas (`PreRender`, `PreSend`, refus
  avant acceptation dans `Record`), sauf si un envoi suivant l'a déjà pris ; un refus ambigu après DATA le garde.
- **État en mémoire, par processus** : après un redémarrage, le premier envoi d'un profil part tout de suite ; deux
  allocations simultanées (canari) peuvent doubler le rythme quelques minutes.
- **Console** : raison « Étalé sur la fenêtre d'envoi », porte « Étalement » dans la trace (File d'envoi).

## Tests

`veridian_pacing_test.go` : formule (dont le cas greenbeamcraft : 157 restants pour 435 min = 2 min 45 s), créneau et
dispersion, ce que la porte ne gouverne pas, coupe-circuit, et dans la cascade réelle le pool qui passe la main puis
l'attente `pacing`. Vu rouge porte débranchée. `veridian_pacing_planner_test.go` : extraction du plan.
`veridian_wake_ladder_test.go` joue une fenêtre entière à la seconde, étalement et échelle réels : 4 mails en 15 min
quel que soit le premier plan, 300 mails en 10 h. Vu rouge avec l'échelle seule.
**Épreuve réelle** : `scripts/e2e/etalement.py`, préproduction (4 mails en 15 min ; file pleine, débits et plafonds par
fournisseur, redémarrage au milieu, doublons comptés au puits).

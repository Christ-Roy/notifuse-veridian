# 102. Modes d'un modèle : Texte, Visuel, Code MJML, bascule sur un modèle existant

Date : 29/11/2026. Demande de Robert (29/11) : deux modes éditables, le texte brut pour l'UI et le
constructeur visuel pour le joli ; un modèle écrit en MJML (par une IA) doit pouvoir être repris
dans le visuel, et un humain doit pouvoir tout éditer.

## Ce qui était faux

Le sélecteur de mode de `CreateTemplateDrawer.tsx` était verrouillé dès qu'un modèle existait
(`disabled={!!(template || fromTemplate)}`). Un modèle en MJML ne pouvait donc jamais être repris
dans le visuel.

## Règles

- Le mode se change sur un modèle existant. Le changement ne prend effet qu'à l'enregistrement.
- **Code vers Visuel** : le MJML est lu avec `importMjmlSource` (`mjml-converter/mjml-to-json-browser.ts`,
  port de l'amont fb9478d6 : htmlparser2, Liquid conservé). Une erreur de lecture bloque la bascule et
  l'affiche. Des passages Liquid entre les blocs deviennent des blocs `mj-liquid` (édités en code) :
  la bascule est alors confirmée, avec l'aperçu de ces passages, et annulable.
- **Visuel vers Code** : le MJML est généré par l'API `templates.compile` existante
  (`preserve_liquid: true`). Aucune route neuve. Si l'arbre n'a pas bougé depuis un import MJML, le MJML
  d'origine est rendu tel quel.
- **Texte vers Visuel ou Code** : le texte est enveloppé dans un seul `mj-text`
  (`veridian_mode_switch.ts`, fonctions pures : `textToTree`, `textToMjml`, `textToHtml`).
- **Riche vers Texte** : confirmation. Le visuel ou le MJML ne sera pas enregistré ; pour garder la
  version riche, dupliquer le modèle d'abord.
- Un aller-retour dans la même session retrouve ce qu'on a quitté (si le texte n'a pas changé entre-temps).
- À l'enregistrement, un modèle visuel ou code envoie `plain_text_only: false` (sinon un ancien texte
  restait marqué texte côté serveur).

## Fichiers

- `console/src/components/templates/CreateTemplateDrawer.tsx` : `changeEditorMode` et ses aides.
- `console/src/components/templates/veridian_mode_switch.ts` (+ `.test.ts`).
- `console/src/components/templates/CreateTemplateDrawer.modes.test.tsx` : sélecteur actif, confirmations, annulation.
- `console/src/components/mjml-converter/mjml-to-json-browser.ts` et `__tests__/` : port de l'amont.
- `pkg/notifuse_mjml/converter.go` : attributs triés (port de l'amont a1b0304f), test
  `converter_attribute_order_test.go`. Un MJML généré deux fois donne le même résultat.

## Non portés (volontairement)

- Les marques Liquid de l'export (`liquid_markers` sur `templates.compile`, amont). Elles font
  revenir les blocs `mj-liquid` et les conditions d'affichage à l'import d'un export. Sans elles, un
  aller-retour visuel vers code vers visuel rend les passages Liquid en blocs `mj-liquid` (rien n'est
  perdu, mais la condition d'affichage devient du Liquid brut). Porte de sortie : porter
  `liquid_markers.go` et le champ de requête, ce qui touche une route API (règle 13 : CLI et MANIFEST).
- `importTemplateFile.ts` de l'amont : notre import MJML reste dans `ImportExportButton.tsx`.

## Preuve

Voir le message de livraison du commit (vitest rouge puis vert, typecheck sans erreur neuve,
parcours Playwright `tests/e2e-veridian/modeles-modes.mjs` en lecture seule).

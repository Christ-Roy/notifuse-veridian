package notifuse_mjml

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// La seconde passe Liquid sur la chaîne entière (bloc mj-liquid du mode éditeur) ne voit jamais une valeur de donnée
// comme du modèle : la donnée reste du texte, même quand le modèle l'affiche dans un bloc mj-liquid.
func TestVeridianDonneeDansBlocLiquidNeSEvalueJamais(t *testing.T) {
	cas := map[string]string{
		"expression": "{{ contact.email }}",
		"secret":     "{{ secret_token }}",
		"boucle":     "{% for i in (1..3) %}B{{ i }}{% endfor %}",
	}
	for nom, valeur := range cas {
		t.Run(nom, func(t *testing.T) {
			html := veridianCompileHTML(t, CompileTemplateRequest{
				WorkspaceID:      "ws",
				MessageID:        "msg",
				VisualEditorTree: veridianLiquidTree("", "<mj-section><mj-column><mj-text>Bloc {{ contact.company }} fin</mj-text></mj-column></mj-section>"),
				TemplateData: MapOfAny{
					"contact":      map[string]interface{}{"company": valeur, "email": "victime@example.com"},
					"secret_token": "SECRET-A-NE-PAS-FUIR",
				},
				TrackingSettings: TrackingSettings{EnableTracking: false},
			})
			assert.NotContains(t, html, "SECRET-A-NE-PAS-FUIR", "la donnée a été évaluée dans le bloc mj-liquid")
			assert.NotContains(t, html, "victime@example.com", "la donnée a été évaluée dans le bloc mj-liquid")
			// Contrôle positif : le bloc bien formé est rendu, et la valeur y figure telle quelle (sans échappement).
			assert.Contains(t, html, "Bloc ", "contrôle positif : le bloc mj-liquid n'est pas rendu")
			assert.Contains(t, html, valeur, "la valeur doit apparaître telle quelle")
		})
	}
}

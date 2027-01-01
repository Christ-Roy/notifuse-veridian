package service

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Une valeur anonyme qui porte un modèle ou du balisage est refusée où qu'elle soit ; une valeur ordinaire passe telle quelle.
func TestVeridianChampsAnonymes(t *testing.T) {
	texte := func(v string) domain.Contact {
		return domain.Contact{Email: "a@exemple.test", FirstName: &domain.NullableString{String: v}}
	}
	imbrique := func(v interface{}) domain.Contact {
		return domain.Contact{Email: "a@exemple.test", CustomJSON1: &domain.NullableJSON{Data: v}}
	}
	for nom, c := range map[string]struct {
		contact domain.Contact
		refus   bool
	}{
		"prénom ordinaire":           {texte("Jean-François"), false},
		"raison sociale avec &":      {texte("Dupont & Fils"), false},
		"accolade seule":             {texte("{Jean}"), false},
		"variable de modèle":         {texte("{{ workspace.secret_key }}"), true},
		"instruction de modèle":      {texte("{% if true %}"), true},
		"balise":                     {texte("<img src=x>"), true},
		"dans un objet":              {imbrique(map[string]interface{}{"a": map[string]interface{}{"b": "{{x}}"}}), true},
		"dans une liste":             {imbrique([]interface{}{"sain", "<b>"}), true},
		"objet et nombre ordinaires": {imbrique(map[string]interface{}{"n": 3.0, "ok": true}), false},
	} {
		t.Run(nom, func(t *testing.T) {
			err := veridianChampsAnonymes(c.contact)
			if !c.refus {
				require.NoError(t, err)
				return
			}
			var refus *domain.ErrChampRefuse
			require.ErrorAs(t, err, &refus)
			require.Contains(t, refus.Champ, "contact.")
		})
	}
}

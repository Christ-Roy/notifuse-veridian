package reservoir

import (
	"encoding/json"
	"testing"
)

// Contrat public : le Hub lit cette réponse au lancement d'une campagne gratuite. Renommer un champ casserait son lancement en silence.
// « replayed » n'est rendu que s'il est vrai.
func TestActivateResult_ContratLuParLeHub(t *testing.T) {
	lire := func(r ActivateResult) map[string]json.RawMessage {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]json.RawMessage{}
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := lire(ActivateResult{Selected: 5, Enrolled: 3, Remaining: 2, Replayed: true})
	for champ, attendu := range map[string]string{"selected": "5", "enrolled": "3", "remaining": "2", "replayed": "true"} {
		if string(m[champ]) != attendu {
			t.Errorf("%s = %s, attendu %s", champ, m[champ], attendu)
		}
	}
	if _, ok := m["source"]; !ok {
		t.Error("source absent")
	}
	if _, ok := lire(ActivateResult{})["replayed"]; ok {
		t.Error("replayed rendu à faux : le contrat dit absent")
	}
}

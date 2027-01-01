package organisation

import "testing"

// Route d'abonnement (fiche 129) : message.classified est facultatif et éteint par défaut ; un appel qui ne le dit pas le retire.
func TestAbonnementEvenements_ChampFacultatif(t *testing.T) {
	cas := []struct {
		nom    string
		ev     []string
		valide bool
		voulu  []string
	}{
		{"absent : message.received seul", nil, true, []string{"message.received"}},
		{"les deux", []string{"message.received", "message.classified"}, true, []string{"message.received", "message.classified"}},
		{"classé sans reçu refusé", []string{"message.classified"}, false, nil},
		{"vide refusé", []string{}, false, nil},
		{"événement inconnu refusé", []string{"message.received", "email.sent"}, false, nil},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			if got := validEvents(c.ev); got != c.valide {
				t.Fatalf("validEvents = %v, attendu %v", got, c.valide)
			}
			if c.valide && !sameEvents(wantedEvents(c.ev), c.voulu) {
				t.Fatalf("événements voulus %v, attendu %v", wantedEvents(c.ev), c.voulu)
			}
		})
	}
	if sameEvents([]string{"message.received"}, []string{"message.received", "message.classified"}) {
		t.Fatal("un abonnement à un événement de plus n'est pas le même")
	}
	if !sameEvents([]string{"message.classified", "message.received"}, []string{"message.received", "message.classified"}) {
		t.Fatal("l'ordre ne compte pas")
	}
}

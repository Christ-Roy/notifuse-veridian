package organisation

import "testing"

// Route d'abonnement (fiche 129). Règle : champ absent = la liste d'un abonnement existant ne change pas ; à la création,
// message.received seul. Éteindre message.classified = envoyer explicitement ["message.received"].
func TestAbonnementEvenements_ChampAbsentNeChangeRien(t *testing.T) {
	cas := []struct {
		nom     string
		demande []string
		existe  bool
		actuels []string
		voulu   []string
	}{
		{"création sans champ : message.received seul", nil, false, nil, []string{"message.received"}},
		{"allumé puis appel sans champ : toujours allumé", nil, true, []string{"message.received", "message.classified"}, []string{"message.received", "message.classified"}},
		{"existant sans liste : message.received", nil, true, nil, []string{"message.received"}},
		{"existant à liste modifiée (événement inconnu) : message.received", nil, true, []string{"email.sent"}, []string{"message.received"}},
		{"liste explicite : éteint", []string{"message.received"}, true, []string{"message.received", "message.classified"}, []string{"message.received"}},
		{"liste explicite : allumé", []string{"message.received", "message.classified"}, true, []string{"message.received"}, []string{"message.received", "message.classified"}},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			if got := eventsVoulus(c.demande, c.existe, c.actuels); !sameEvents(got, c.voulu) {
				t.Fatalf("événements voulus %v, attendu %v", got, c.voulu)
			}
		})
	}
}

func TestAbonnementEvenements_ChampValide(t *testing.T) {
	cas := []struct {
		nom    string
		ev     []string
		valide bool
	}{
		{"absent", nil, true},
		{"les deux", []string{"message.received", "message.classified"}, true},
		{"reçu seul", []string{"message.received"}, true},
		{"classé sans reçu refusé", []string{"message.classified"}, false},
		{"vide refusé", []string{}, false},
		{"événement inconnu refusé", []string{"message.received", "email.sent"}, false},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			if got := validEvents(c.ev); got != c.valide {
				t.Fatalf("validEvents = %v, attendu %v", got, c.valide)
			}
		})
	}
	if sameEvents([]string{"message.received"}, []string{"message.received", "message.classified"}) {
		t.Fatal("un événement de plus n'est pas la même liste")
	}
	if !sameEvents([]string{"message.classified", "message.received"}, []string{"message.received", "message.classified"}) {
		t.Fatal("l'ordre ne compte pas")
	}
}

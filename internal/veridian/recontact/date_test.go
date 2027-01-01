package recontact

import (
	"testing"
	"time"
)

func TestSuggererDate(t *testing.T) {
	// Réponse reçue le 5 janvier 2027 (un mardi sans importance : seule la date compte).
	recu := time.Date(2027, time.January, 5, 10, 0, 0, 0, time.UTC)
	cas := []struct {
		nom     string
		texte   string
		recu    time.Time
		attendu time.Time
		ok      bool
	}{
		{"en_mars", "Rappelez-moi en mars, on verra.", recu, time.Date(2027, time.March, 1, 0, 0, 0, 0, time.UTC), true},
		{"en_mars_depuis_novembre", "Recontactez-nous en mars.", time.Date(2026, time.November, 20, 0, 0, 0, 0, time.UTC), time.Date(2027, time.March, 1, 0, 0, 0, 0, time.UTC), true},
		{"en_decembre_mois_en_cours_ambigu", "On en reparle en décembre.", time.Date(2027, time.December, 3, 0, 0, 0, 0, time.UTC), time.Time{}, false},
		{"a_la_rentree", "Revenez à la rentrée.", recu, time.Date(2027, time.September, 1, 0, 0, 0, 0, time.UTC), true},
		{"a_la_rentree_apres_aout", "Rappelez-moi à la rentrée.", time.Date(2026, time.October, 2, 0, 0, 0, 0, time.UTC), time.Date(2027, time.September, 1, 0, 0, 0, 0, time.UTC), true},
		{"a_la_rentree_en_septembre_ambigu", "Rappelez-moi à la rentrée.", time.Date(2026, time.September, 10, 0, 0, 0, 0, time.UTC), time.Time{}, false},
		{"dans_deux_mois", "Dans deux mois, peut-être.", recu, time.Date(2027, time.March, 5, 0, 0, 0, 0, time.UTC), true},
		{"dans_3_semaines", "Dans 3 semaines ça ira mieux.", recu, time.Date(2027, time.January, 26, 0, 0, 0, 0, time.UTC), true},
		{"dans_un_an", "Dans un an.", recu, time.Date(2028, time.January, 5, 0, 0, 0, 0, time.UTC), true},
		{"le_mois_prochain", "Le mois prochain, merci.", recu, time.Date(2027, time.February, 1, 0, 0, 0, 0, time.UTC), true},
		{"l_an_prochain", "On verra l'an prochain.", recu, time.Date(2028, time.January, 1, 0, 0, 0, 0, time.UTC), true},
		{"deux_dates_doute", "Plutôt en mars ou en juin, je ne sais pas.", recu, time.Time{}, false},
		{"date_ecrite_en_plus", "En mars, le 12 mars précisément.", recu, time.Time{}, false},
		{"saison_vague", "Au printemps peut-être.", recu, time.Time{}, false},
		{"pas_maintenant_sans_repere", "Pas maintenant, merci.", recu, time.Time{}, false},
		{"rien_de_temporel", "Pas intéressés.", recu, time.Time{}, false},
		{"nombre_inconnu", "Dans quelques mois.", recu, time.Time{}, false},
	}
	for _, c := range cas {
		got, ok := SuggererDate(c.texte, c.recu)
		if ok != c.ok || (ok && !got.Equal(c.attendu)) {
			t.Errorf("%s : reçu (%v, %v), attendu (%v, %v)", c.nom, got, ok, c.attendu, c.ok)
		}
	}
}

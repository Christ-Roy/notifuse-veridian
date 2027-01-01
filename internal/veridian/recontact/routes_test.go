package recontact

import (
	"testing"
	"time"
)

// Le jour de la liste est le jour dans le fuseau de l'espace ; UTC si le fuseau est vide ou invalide.
func TestJourDeLEspace(t *testing.T) {
	soir := time.Date(2026, time.December, 31, 23, 30, 0, 0, time.UTC)
	cas := map[string]string{
		"Europe/Paris":     "2027-01-01", // 00 h 30 le lendemain à Paris
		"UTC":              "2026-12-31",
		"":                 "2026-12-31", // vide : UTC
		"Fuseau/Inconnu":   "2026-12-31", // invalide : UTC
		"America/New_York": "2026-12-31",
	}
	for fuseau, attendu := range cas {
		if got := JourDeLEspace(soir, fuseau).Format("2006-01-02"); got != attendu {
			t.Errorf("fuseau %q : reçu %s, attendu %s", fuseau, got, attendu)
		}
	}
}

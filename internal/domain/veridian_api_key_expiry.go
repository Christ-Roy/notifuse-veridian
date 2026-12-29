package domain

import "fmt"

// VeridianAPIKeyMaxDays : la plus longue durée qu'on peut demander pour une clé d'espace, celle d'une clé sans durée (10 ans).
const VeridianAPIKeyMaxDays = 3650

// VeridianCheckAPIKeyDays refuse une durée demandée hors de 1 à VeridianAPIKeyMaxDays jours.
func VeridianCheckAPIKeyDays(days int) error {
	if days < 1 || days > VeridianAPIKeyMaxDays {
		return fmt.Errorf("expires_in_days must be between 1 and %d", VeridianAPIKeyMaxDays)
	}
	return nil
}

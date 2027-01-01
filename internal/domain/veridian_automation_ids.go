package domain

import (
	"errors"
	"regexp"
)

// veridianIDFormat : le format des identifiants qui entrent dans le nom ou le corps d'un déclencheur PostgreSQL. Ces textes ne peuvent pas être
// des paramètres : seuls des lettres, des chiffres, des tirets et des soulignés y passent.
var veridianIDFormat = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ErrVeridianIDFormat : identifiant refusé avant toute requête.
var ErrVeridianIDFormat = errors.New("identifiant refusé : lettres, chiffres, tirets et soulignés seulement, 64 au plus / invalid identifier: letters, digits, hyphens and underscores only, 64 at most")

// VeridianCheckIDs refuse le premier identifiant hors format.
func VeridianCheckIDs(ids ...string) error {
	for _, id := range ids {
		if !veridianIDFormat.MatchString(id) {
			return ErrVeridianIDFormat
		}
	}
	return nil
}

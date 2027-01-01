package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Le refus nomme le champ, jamais la valeur reçue.
func TestErrChampRefuse_NommeLeChamp(t *testing.T) {
	err := error(&ErrChampRefuse{Champ: "contact.first_name"})
	require.Contains(t, err.Error(), "contact.first_name")
}

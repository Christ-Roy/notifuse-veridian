package veridian

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// V110 est enregistrée sous son lot réservé et reste additive (pas de DROP, pas de NOT NULL sur une table peuplée).
func TestV110_EvenementsHub_RegistreeEtAdditive(t *testing.T) {
	var found *Spec
	for _, s := range Default.List() {
		if s.Number == 110 {
			sp := s
			found = &sp
		}
	}
	require.NotNil(t, found, "V110 doit être enregistrée")
	assert.Equal(t, "EvHub", found.Lot)
	require.NotEmpty(t, found.Workspace)
	for _, st := range found.Workspace {
		assert.NoError(t, CheckExpandOnly(st))
	}
}

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// Non branché, rien ne se passe ; branché, l'espace né est passé tel quel ; un échec se journalise et ne remonte pas (l'inscription tient).
func TestConfigureBirthDefaults(t *testing.T) {
	svc, _ := newVeridianService(t)
	require.NotPanics(t, func() { svc.applyBirthDefaults(context.Background(), "ws-neuf") })

	var nes []string
	svc.ConfigureBirthDefaults(func(_ context.Context, id string) error {
		nes = append(nes, id)
		return errors.New("base occupée")
	})
	require.NotPanics(t, func() { svc.applyBirthDefaults(context.Background(), "ws-neuf") })
	require.Equal(t, []string{"ws-neuf"}, nes)
}

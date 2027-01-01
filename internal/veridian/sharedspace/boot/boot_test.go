package boot

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// Reprise sur verrou (fiche 119, voisins) : un 55P03 est rejoué, une autre erreur ne l'est pas, et l'épuisement garde la cause.
func TestAvecReprise_VerrouRejoueApresAttente(t *testing.T) {
	oldN, oldA := tentativesVerrou, attenteVerrou
	tentativesVerrou, attenteVerrou = 5, time.Millisecond
	t.Cleanup(func() { tentativesVerrou, attenteVerrou = oldN, oldA })

	verrou := &pq.Error{Code: pq.ErrorCode("55P03")}
	essais := 0
	err := avecReprise(context.Background(), "test", func() error {
		essais++
		if essais < 3 {
			return verrou
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 3, essais)
}

func TestAvecReprise_AutreErreurNeRejouePas(t *testing.T) {
	essais := 0
	autre := errors.New("colonne introuvable")
	err := avecReprise(context.Background(), "test", func() error {
		essais++
		return autre
	})
	require.ErrorIs(t, err, autre)
	require.Equal(t, 1, essais)
}

func TestAvecReprise_EpuisementGardeLaCause(t *testing.T) {
	oldN, oldA := tentativesVerrou, attenteVerrou
	tentativesVerrou, attenteVerrou = 3, time.Millisecond
	t.Cleanup(func() { tentativesVerrou, attenteVerrou = oldN, oldA })

	verrou := &pq.Error{Code: pq.ErrorCode("55P03")}
	essais := 0
	err := avecReprise(context.Background(), "test", func() error {
		essais++
		return verrou
	})
	require.Equal(t, 3, essais)
	require.ErrorIs(t, err, verrou)
}

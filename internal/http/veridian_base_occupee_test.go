package http

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
)

// Limite de la base partagée (fiche 119, point 4) : 503, code stable, phrase claire ; l'erreur brute du pilote n'est jamais renvoyée.
func TestVeridianBaseOccupee_Traduit503SansErreurBrute(t *testing.T) {
	brute := "pq: canceling statement due to statement timeout (SQLSTATE 57014)"
	cas := []struct {
		nom  string
		err  error
		code string
	}{
		{"délai de requête", fmt.Errorf("%w: %s", tenantdb.ErrRequeteTropLongue, brute), ErrCodeRequeteTropLongue},
		{"verrou", fmt.Errorf("%w: pq: lock not available", tenantdb.ErrVerrouTropLong), ErrCodeVerrouTropLong},
		{"pool épuisé", tenantdb.ErrPoolExhausted, ErrCodeBaseOccupee},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			rec := httptest.NewRecorder()
			WriteAuthAwareErrorCode(rec, c.err, "VERIDIAN_INTERNE", "erreur interne", 500, nil)
			require.Equal(t, 503, rec.Code)
			var corps VeridianErrorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &corps))
			require.Equal(t, c.code, corps.Code)
			require.NotEmpty(t, corps.Message)
			require.False(t, strings.Contains(rec.Body.String(), "pq:"), "l'erreur brute ne doit jamais sortir : %s", rec.Body.String())
			require.False(t, strings.Contains(rec.Body.String(), "SQLSTATE"))
		})
	}
}

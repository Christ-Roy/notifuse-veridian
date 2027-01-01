package http

import (
	"errors"
	"net/http"

	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
)

// Codes stables de la base partagée (fiche 119, point 4). Jamais l'erreur brute du pilote : une phrase claire, un code, un 503.
const (
	ErrCodeRequeteTropLongue = tenantdb.CodeRequeteTropLongue
	ErrCodeVerrouTropLong    = tenantdb.CodeVerrouTropLong
	ErrCodeBaseOccupee       = "VERIDIAN_BASE_OCCUPEE"
)

// veridianWriteSharedLimit traduit une limite de la base partagée en 503 : code stable, phrase française et anglaise, et
// Retry-After quand un nouvel essai a une chance. Rend true si l'erreur était de cette famille.
func veridianWriteSharedLimit(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, tenantdb.ErrRequeteTropLongue):
		WriteJSONErrorCode(w, ErrCodeRequeteTropLongue,
			"Votre demande a dépassé la durée autorisée et a été arrêtée. Réduisez la période ou le nombre d'éléments, puis réessayez. / Your request exceeded the allowed time and was stopped. Narrow the period or the number of items, then retry.",
			http.StatusServiceUnavailable, nil)
		return true
	case errors.Is(err, tenantdb.ErrVerrouTropLong):
		w.Header().Set("Retry-After", "60")
		WriteJSONErrorCode(w, ErrCodeVerrouTropLong,
			"Ces données sont momentanément verrouillées par une opération de maintenance. Réessayez dans une minute. / This data is briefly locked by a maintenance operation. Retry in a minute.",
			http.StatusServiceUnavailable, nil)
		return true
	case errors.Is(err, tenantdb.ErrPoolExhausted):
		w.Header().Set("Retry-After", "5")
		WriteJSONErrorCode(w, ErrCodeBaseOccupee,
			"Le service est très sollicité en ce moment. Réessayez dans quelques secondes. / The service is very busy right now. Retry in a few seconds.",
			http.StatusServiceUnavailable, nil)
		return true
	}
	return false
}

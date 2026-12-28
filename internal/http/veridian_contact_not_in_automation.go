package http

import (
	"errors"
	"net/http"

	"github.com/Notifuse/notifuse/internal/domain"
)

// veridianWriteContactNotInAutomation : sortir ou relancer quelqu'un qui n'est pas dans la séquence est un 404 lisible, pas
// une panne (28/12/2026).
func veridianWriteContactNotInAutomation(w http.ResponseWriter, err error) bool {
	var absent *domain.ErrNotFound
	if !errors.As(err, &absent) {
		return false
	}
	WriteJSONError(w, "This contact is not in this automation", http.StatusNotFound)
	return true
}

package app

import (
	"net/http"

	"github.com/Notifuse/notifuse/internal/veridian/bodylimit"
)

// veridianDurcirServeur borne la taille des corps et le temps des en-têtes, pour toutes les routes (fiche 44).
func veridianDurcirServeur(s *http.Server) { bodylimit.Durcir(s) }

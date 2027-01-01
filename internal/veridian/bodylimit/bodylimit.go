// Package bodylimit borne la taille des corps reçus par le serveur HTTP, et le temps laissé aux en-têtes (fiche 44).
//
// Plusieurs gestionnaires lisent le corps en entier. Une borne unique, posée tout dehors, vaut pour toute route, présente ou à venir.
package bodylimit

import (
	"net/http"
	"time"
)

const (
	// Anonyme : sans identité présentée (formulaires publics, webhooks des fournisseurs, appels signés du Hub). Leurs corps font quelques Ko.
	Anonyme int64 = 10 << 20
	// Identifie : imports de contacts et pièces jointes. 100 000 contacts font une trentaine de Mo.
	Identifie int64 = 64 << 20

	entetes = 20 * time.Second  // pour recevoir les en-têtes d'une requête
	repos   = 180 * time.Second // connexion inactive ; plus long que l'entrée du cluster (90 s), qui ferme donc la première
)

// Durcir pose la borne et les délais sur le serveur. Aucun délai sur le corps ni sur la réponse : un import peut être lent, un flux dure.
func Durcir(s *http.Server) {
	s.ReadHeaderTimeout, s.IdleTimeout = entetes, repos
	s.Handler = Borner(s.Handler)
}

// Borner refuse en 413 un corps trop grand : tout de suite si sa taille est annoncée, sinon à la lecture.
func Borner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		max := Anonyme
		if r.Header.Get("Authorization") != "" {
			max = Identifie
		}
		if r.ContentLength > max {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = w.Write([]byte(`{"code":"VERIDIAN_CORPS_TROP_GRAND","error":"Envoi trop volumineux. Découpez-le en plusieurs envois. / Request body too large. Split it into several requests."}`))
			return
		}
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = http.MaxBytesReader(w, r.Body, max)
		}
		next.ServeHTTP(w, r)
	})
}

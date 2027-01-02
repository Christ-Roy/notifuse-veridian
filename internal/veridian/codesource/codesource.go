// Package codesource offre à chaque utilisateur le code de la version servie (AGPL-3.0, article 13 ; fiche 140). L'archive est fabriquée dans l'image
// par scripts/source/archive.sh, sur les fichiers mêmes qui ont construit l'application. Éteint sans VERIDIAN_CODE_SOURCE=on.
package codesource

import (
	"net/http"
	"os"
	"strings"

	"github.com/Notifuse/notifuse/internal/buildinfo"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
)

const (
	// Chemin : l'adresse publique de l'archive.
	Chemin = "/code-source.tar.gz"
	// Env ouvre le lien et l'archive.
	Env = "VERIDIAN_CODE_SOURCE"
)

var fichier = "/app/source/code-source.tar.gz"

// Lien rend l'adresse de l'archive, vide si elle est éteinte ou absente de l'image : jamais un lien mort.
func Lien() string {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv(Env)), "on") {
		return ""
	}
	if i, err := os.Stat(fichier); err != nil || i.IsDir() || i.Size() == 0 {
		return ""
	}
	return Chemin
}

func servir(w http.ResponseWriter, r *http.Request) {
	if Lien() == "" {
		http.NotFound(w, r)
		return
	}
	version := strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-' {
			return c
		}
		return -1
	}, strings.ToLower(buildinfo.Tag))
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="notifuse-veridian-`+version+`.tar.gz"`)
	w.Header().Set("Cache-Control", "no-cache") // même adresse à chaque version
	http.ServeFile(w, r, fichier)
}

func init() {
	platform.Register(platform.Capability{
		Name: "codesource",
		Wire: func(h platform.Host) error {
			if h.Mux() != nil {
				h.Mux().HandleFunc("GET "+Chemin, servir)
			}
			return nil
		},
	})
}

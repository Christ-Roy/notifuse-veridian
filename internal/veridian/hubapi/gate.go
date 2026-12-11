package hubapi

import (
	"database/sql"
	"net/http"
	"os"
	"sync"

	"github.com/Notifuse/notifuse/internal/veridian/mcp"
)

// defaultAPIAudience : clé de Mail dans le registre du Hub (contrat CLI §2, aud = notifuse). Surchargeable par
// VERIDIAN_API_AUDIENCE, pour une préproduction seulement.
const defaultAPIAudience = "notifuse"

var (
	apiVerifierOnce sync.Once
	apiVerifier     *mcp.Verifier
)

// NewGate construit le garde des routes /api/* à partir de l'environnement. db peut être nil pour le seul garde admin
// (qui ne lit pas la base). hmac est le garde HMAC existant (repli des routes admin).
func NewGate(db *sql.DB, hmac func(http.Handler) http.Handler) *Gate {
	apiVerifierOnce.Do(func() {
		apiVerifier = mcp.NewHubVerifier(envOr("VERIDIAN_API_AUDIENCE", defaultAPIAudience))
	})
	g := &Gate{Verifier: apiVerifier, HMAC: hmac}
	if db != nil {
		g.Users = SQLUsers{DB: db}
		g.Sessions = SQLSessions{DB: db}
	}
	return g
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

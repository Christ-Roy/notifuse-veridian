package hubapi

import (
	"database/sql"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/Notifuse/notifuse/internal/veridian/mcp"
)

// defaultAPIAudience : clé de Mail dans le registre du Hub (contrat CLI §2, aud = notifuse). Surchargeable par
// VERIDIAN_API_AUDIENCE, pour une préproduction seulement.
const defaultAPIAudience = "notifuse"

// defaultPlatformAdmin : PLATFORM_ADMINS du Hub (lib/admin/liste-admins.ts). Repli local tant que le Hub n'a pas montré
// le claim veridian_role dans un JWT réel. Surchargeable par VERIDIAN_PLATFORM_ADMIN_HUB_USER_IDS (liste à virgules).
const defaultPlatformAdmin = "53245ae1-6bf8-4ec6-870f-32d75b7c0281"

// parseAdmins lit une liste de hub_user_id séparés par des virgules (identifiants, jamais des adresses).
func parseAdmins(list string) map[string]bool {
	out := map[string]bool{}
	for _, id := range strings.Split(list, ",") {
		if id = strings.ToLower(strings.TrimSpace(id)); id != "" {
			out[id] = true
		}
	}
	return out
}

var (
	apiVerifierOnce sync.Once
	apiVerifier     *mcp.Verifier
)

// NewGate construit le garde des routes /api/* à partir de l'environnement. db peut être nil pour le seul garde admin
// (qui ne lit pas la base). hmac est le garde HMAC existant (repli des routes admin).
func NewGate(db *sql.DB, native NativeTokens, hmac func(http.Handler) http.Handler) *Gate {
	apiVerifierOnce.Do(func() {
		apiVerifier = mcp.NewHubVerifier(envOr("VERIDIAN_API_AUDIENCE", defaultAPIAudience))
	})
	g := &Gate{
		Verifier: apiVerifier,
		HMAC:     hmac,
		Native:   native,
		Admins:   parseAdmins(envOr("VERIDIAN_PLATFORM_ADMIN_HUB_USER_IDS", defaultPlatformAdmin)),
	}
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

// Package rebond garde l'entrée de Mail par le rebond signé du Hub (POST /api/sso/issue-magic-link) après la bascule
// OIDC (CONTRAT-HUB §6bis.8.3, « Emprunt après la coupure du rebond », 12/12/2026). Mail est dans APPS_OIDC du Hub :
// une entrée ordinaire passe par /veridian/oidc/start (fiche 109). La route ne sert plus qu'à l'emprunt (assistance
// d'un administrateur de plateforme, `hub open`), qui porte un champ `emprunt` valide. Sans lui : 410 rebond_coupe.
package rebond

import (
	"errors"
	"strings"
	"time"
)

var (
	// ErrCoupe : corps signé sans emprunt, le rebond ordinaire est coupé (410 rebond_coupe).
	ErrCoupe = errors.New("rebond_coupe")
	// ErrExpire : emprunt incomplet, expire_le illisible ou passé (400 emprunt_expire).
	ErrExpire = errors.New("emprunt_expire")
)

// Emprunt : champ du corps signé par le Hub quand un administrateur entre chez un client (§6bis.8.3, VER-263).
// hub_user_id et email restent ceux du CLIENT ; `Par` est l'humain devant l'écran.
type Emprunt struct {
	ID       string `json:"id"`        // ligne du journal du Hub
	Par      string `json:"par"`       // hub_user_id de l'administrateur, ou cle:ADMIN_SECRET
	ExpireLe string `json:"expire_le"` // ISO 8601
}

// Verifier rend la fin de l'emprunt, ou ErrCoupe (aucun emprunt) / ErrExpire (emprunt invalide).
func Verifier(e *Emprunt, now time.Time) (time.Time, error) {
	if e == nil {
		return time.Time{}, ErrCoupe
	}
	if strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.Par) == "" {
		return time.Time{}, ErrExpire
	}
	fin, err := time.Parse(time.RFC3339, strings.TrimSpace(e.ExpireLe))
	if err != nil || !fin.After(now) {
		return time.Time{}, ErrExpire
	}
	return fin, nil
}

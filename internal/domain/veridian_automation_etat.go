package domain

import "errors"

// Erreurs d'état d'une séquence, distinctes d'une panne (Hub, 01/01/2027 : devant « Failed to pause automation » pour un identifiant
// inconnu, une IA conseillait de réessayer plus tard). Les textes sont ceux de l'upstream.
var (
	ErrVeridianAutomationDejaActive  = errors.New("automation is already live")
	ErrVeridianAutomationDejaEnPause = errors.New("automation is not live: already paused")
	ErrVeridianAutomationPasActive   = errors.New("automation is not live")
)

// VeridianErrPasActive : pourquoi une séquence qui n'est pas active ne peut pas être mise en pause.
func VeridianErrPasActive(statut AutomationStatus) error {
	if statut == AutomationStatusPaused {
		return ErrVeridianAutomationDejaEnPause
	}
	return ErrVeridianAutomationPasActive
}

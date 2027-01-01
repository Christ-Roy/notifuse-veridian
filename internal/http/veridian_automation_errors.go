package http

import (
	"errors"
	"net/http"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Codes d'état d'une séquence : ce qu'une IA doit distinguer d'une panne (internal_error), où seul un nouvel essai a un sens.
const (
	ErrCodeAutomationNotFound = "automation_not_found"
	ErrCodeAlreadyPaused      = "already_paused"
	ErrCodeAlreadyLive        = "already_live"
	ErrCodeAutomationNotLive  = "automation_not_live"
)

// veridianWriteAutomation écrit un 404 ou un 409 nommé si err décrit l'état d'une séquence, et rend true ; sinon n'écrit rien.
func veridianWriteAutomation(w http.ResponseWriter, err error) bool {
	var absente *domain.ErrAutomationNotFound
	switch {
	case errors.As(err, &absente):
		WriteJSONErrorCode(w, ErrCodeAutomationNotFound, "automation not found: no automation has this id in this workspace, list them with automations.list", http.StatusNotFound, nil)
	case errors.Is(err, domain.ErrVeridianAutomationDejaEnPause):
		WriteJSONErrorCode(w, ErrCodeAlreadyPaused, "automation is already paused: nothing to do", http.StatusConflict, nil)
	case errors.Is(err, domain.ErrVeridianAutomationDejaActive):
		WriteJSONErrorCode(w, ErrCodeAlreadyLive, "automation is already live: nothing to do", http.StatusConflict, nil)
	case errors.Is(err, domain.ErrVeridianAutomationPasActive):
		WriteJSONErrorCode(w, ErrCodeAutomationNotLive, "automation is not live: only a live automation can be paused", http.StatusConflict, nil)
	default:
		return false
	}
	return true
}

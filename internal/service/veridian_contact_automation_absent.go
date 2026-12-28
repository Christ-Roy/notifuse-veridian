package service

import (
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
)

// veridianContactAutomationAbsent type l'erreur « ce contact n'est pas dans la séquence » : le dépôt amont la rend en texte
// (« contact automation not found… »), indiscernable d'une panne, et l'API répondait 500 (28/12/2026). Toute autre erreur
// passe telle quelle.
func veridianContactAutomationAbsent(err error, id string) error {
	if err != nil && strings.HasPrefix(err.Error(), "contact automation not found") {
		return &domain.ErrNotFound{Entity: "contact automation", ID: id}
	}
	return err
}

package service

import (
	"time"

	"github.com/google/uuid"

	"github.com/Notifuse/notifuse/internal/domain"
)

// veridianNewPersonLanguage : langue de la console et des mails système d'une personne créée par le Hub. Le contrat dit « locale, fr par
// défaut » (CONTRAT-HUB §5.12) ; sans elle, l'amont pose l'anglais, et la console suit cette valeur même si le navigateur est en
// français : 72 comptes sur 77 étaient en anglais le 27/12/2026. La personne change de langue dans la console (user.updateLanguage).
const veridianNewPersonLanguage = "fr"

// veridianNewPerson : la seule fabrique d'un compte humain né du Hub (provision, transfert, membre, copropriétaire).
func veridianNewPerson(email string, hubUserID *string) *domain.User {
	now := time.Now().UTC()
	return &domain.User{ID: uuid.New().String(), Email: email, Type: domain.UserTypeUser, Language: veridianNewPersonLanguage,
		HubUserID: hubUserID, CreatedAt: now, UpdatedAt: now}
}

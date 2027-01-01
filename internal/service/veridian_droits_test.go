package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	domainmocks "github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
)

// Le même contrôle pour une personne, une IA et une clé : le droit porté par le compte décide, rien d'autre.
func TestVeridianExigeDroit(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	lecture := &domain.UserWorkspace{Permissions: domain.UserPermissions{
		domain.PermissionResourceBroadcasts: {Read: true, Write: false},
	}}
	ecriture := &domain.UserWorkspace{Permissions: domain.UserPermissions{
		domain.PermissionResourceBroadcasts: {Read: true, Write: true},
	}}

	cas := []struct {
		nom     string
		uw      *domain.UserWorkspace
		authErr error
		type_   domain.PermissionType
		attendu string // "" = accepté ; sinon le type d'erreur attendu
	}{
		{"écriture accordée", ecriture, nil, domain.PermissionTypeWrite, ""},
		{"lecture seule refusée en écriture", lecture, nil, domain.PermissionTypeWrite, "permission"},
		{"lecture seule acceptée en lecture", lecture, nil, domain.PermissionTypeRead, ""},
		{"sans droit sur la ressource", &domain.UserWorkspace{}, nil, domain.PermissionTypeRead, "permission"},
		{"identité absente, sans droit", nil, nil, domain.PermissionTypeRead, "permission"},
		{"échec d'authentification", nil, errors.New("clé révoquée"), domain.PermissionTypeWrite, "auth"},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			auth := domainmocks.NewMockAuthService(ctrl)
			auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws").
				Return(context.Background(), &domain.User{ID: "u"}, c.uw, c.authErr)

			_, err := veridianExigeDroit(context.Background(), auth, "ws", domain.PermissionResourceBroadcasts, c.type_)
			switch c.attendu {
			case "":
				if err != nil {
					t.Fatalf("accepté attendu, erreur : %v", err)
				}
			case "permission":
				var perm *domain.PermissionError
				if !errors.As(err, &perm) {
					t.Fatalf("refus de droit attendu, reçu : %v", err)
				}
			case "auth":
				if err == nil {
					t.Fatalf("erreur d'authentification attendue")
				}
				var perm *domain.PermissionError
				if errors.As(err, &perm) {
					t.Fatalf("une erreur d'authentification ne doit pas être un refus de droit")
				}
			}
		})
	}
}

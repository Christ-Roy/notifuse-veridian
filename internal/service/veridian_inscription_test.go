package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"
)

// Inscription publique (fiche 113 et chantier d'inscription) : un lien signé n'ouvre que le centre de préférences.
func TestVeridianInscriptionPublique(t *testing.T) {
	const secret = "test-secret-key"
	const email = "personne@exemple.test"
	workspace := &domain.Workspace{ID: "ws1", Settings: domain.WorkspaceSettings{SecretKey: secret}}
	nouvelle := domain.ContactListStatusActive

	type deps struct {
		lists       *mocks.MockListRepository
		workspaces  *mocks.MockWorkspaceRepository
		contactList *mocks.MockContactListRepository
		contacts    *mocks.MockContactRepository
	}
	nouveau := func(t *testing.T) (*ListService, deps) {
		ctrl := gomock.NewController(t)
		d := deps{
			lists:       mocks.NewMockListRepository(ctrl),
			workspaces:  mocks.NewMockWorkspaceRepository(ctrl),
			contactList: mocks.NewMockContactListRepository(ctrl),
			contacts:    mocks.NewMockContactRepository(ctrl),
		}
		log := pkgmocks.NewMockLogger(ctrl)
		log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
		log.EXPECT().Error(gomock.Any()).AnyTimes()
		svc := NewListService(d.lists, d.workspaces, d.contactList, d.contacts, nil, mocks.NewMockAuthService(ctrl), nil, log, "https://api.example.com", nil)
		return svc, d
	}
	signee := func(liste string) *domain.SubscribeToListsRequest {
		return &domain.SubscribeToListsRequest{
			WorkspaceID: "ws1",
			Contact:     domain.Contact{Email: email, EmailHMAC: domain.ComputeEmailHMAC(email, secret)},
			ListIDs:     []string{liste},
		}
	}

	t.Run("lien signé : fiche connue jamais réécrite", func(t *testing.T) {
		svc, d := nouveau(t)
		d.workspaces.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
		d.lists.EXPECT().GetLists(gomock.Any(), "ws1").Return([]*domain.List{{ID: "l1", IsPublic: true}}, nil)
		d.contacts.EXPECT().GetContactByEmail(gomock.Any(), "ws1", email).Return(&domain.Contact{Email: email}, nil)
		// Aucun UpsertContact : gomock échoue si la fiche est réécrite.
		d.contactList.EXPECT().GetContactListByIDs(gomock.Any(), "ws1", email, "l1").Return(nil, &domain.ErrContactListNotFound{})
		d.contactList.EXPECT().AddContactToList(gomock.Any(), "ws1", gomock.Any()).Return(nil)
		workspace.Settings.MarketingEmailProviderID = ""
		require.NoError(t, svc.SubscribeToLists(context.Background(), signee("l1"), false))
	})

	t.Run("lien signé : liste privée où la personne n'a jamais été, refusée", func(t *testing.T) {
		svc, d := nouveau(t)
		d.workspaces.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
		d.lists.EXPECT().GetLists(gomock.Any(), "ws1").Return([]*domain.List{{ID: "privee", IsPublic: false}}, nil)
		d.contactList.EXPECT().GetContactListByIDs(gomock.Any(), "ws1", email, "privee").Return(nil, &domain.ErrContactListNotFound{})
		// Aucun AddContactToList ni UpsertContact attendus.
		err := svc.SubscribeToLists(context.Background(), signee("privee"), false)
		require.EqualError(t, err, "list is not public")
	})

	t.Run("lien signé : liste privée où la personne figure déjà, acceptée", func(t *testing.T) {
		svc, d := nouveau(t)
		d.workspaces.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
		d.lists.EXPECT().GetLists(gomock.Any(), "ws1").Return([]*domain.List{{ID: "privee", IsPublic: false}}, nil)
		d.contacts.EXPECT().GetContactByEmail(gomock.Any(), "ws1", email).Return(&domain.Contact{Email: email}, nil)
		d.contactList.EXPECT().GetContactListByIDs(gomock.Any(), "ws1", email, "privee").
			Return(&domain.ContactList{Email: email, ListID: "privee", Status: nouvelle}, nil)
		// Déjà active : no-op idempotent, la porte est passée sans nouvelle écriture.
		require.NoError(t, svc.SubscribeToLists(context.Background(), signee("privee"), false))
	})

	t.Run("anonyme : un modèle dans le prénom est refusé avant tout stockage", func(t *testing.T) {
		svc, d := nouveau(t)
		d.workspaces.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
		req := &domain.SubscribeToListsRequest{
			WorkspaceID: "ws1",
			Contact: domain.Contact{
				Email:     email,
				FirstName: &domain.NullableString{String: "{{ contact.email }}"},
			},
			ListIDs: []string{"l1"},
		}
		err := svc.SubscribeToLists(context.Background(), req, false)
		var refus *domain.ErrChampRefuse
		require.True(t, errors.As(err, &refus), "refus de champ attendu, reçu : %v", err)
	})

	t.Run("anonyme : une balise dans un champ personnalisé est refusée", func(t *testing.T) {
		svc, d := nouveau(t)
		d.workspaces.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
		req := &domain.SubscribeToListsRequest{
			WorkspaceID: "ws1",
			Contact: domain.Contact{
				Email:         email,
				CustomString1: &domain.NullableString{String: "<img src=x>"},
			},
			ListIDs: []string{"l1"},
		}
		err := svc.SubscribeToLists(context.Background(), req, false)
		var refus *domain.ErrChampRefuse
		require.True(t, errors.As(err, &refus), "refus de champ attendu, reçu : %v", err)
	})
}

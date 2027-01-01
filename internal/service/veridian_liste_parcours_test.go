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

// Chaque test a son propre contrôleur gomock : aucune attente partagée entre sous-tests.
const (
	veridianWS    = "ws1"
	veridianEmail = "personne@exemple.test"
	veridianCle   = "cle-test-liste"
)

type atelierListe struct {
	liste    *mocks.MockListRepository
	ws       *mocks.MockWorkspaceRepository
	cl       *mocks.MockContactListRepository
	contacts *mocks.MockContactRepository
	log      *pkgmocks.MockLogger
	svc      *ListService
}

func nouvelAtelierListe(t *testing.T) *atelierListe {
	t.Helper()
	ctrl := gomock.NewController(t)
	a := &atelierListe{
		liste:    mocks.NewMockListRepository(ctrl),
		ws:       mocks.NewMockWorkspaceRepository(ctrl),
		cl:       mocks.NewMockContactListRepository(ctrl),
		contacts: mocks.NewMockContactRepository(ctrl),
		log:      pkgmocks.NewMockLogger(ctrl),
	}
	// Journaux d'information sans effet sur le contrat testé ; les erreurs, elles, sont attendues une à une.
	a.log.EXPECT().Info(gomock.Any()).AnyTimes()
	a.log.EXPECT().Debug(gomock.Any()).AnyTimes()
	a.log.EXPECT().Warn(gomock.Any()).AnyTimes()
	a.svc = NewListService(a.liste, a.ws, a.cl, a.contacts, nil, mocks.NewMockAuthService(ctrl), nil, a.log, "https://api.exemple.test", nil)
	return a
}

func (a *atelierListe) espace() *domain.Workspace {
	return &domain.Workspace{ID: veridianWS, Settings: domain.WorkspaceSettings{SecretKey: veridianCle}}
}

// demandeSignee : la requête que porte le centre de préférences, avec le lien signé de la personne.
func demandeSignee(listes ...string) *domain.SubscribeToListsRequest {
	return &domain.SubscribeToListsRequest{
		WorkspaceID: veridianWS,
		Contact:     domain.Contact{Email: veridianEmail, EmailHMAC: domain.ComputeEmailHMAC(veridianEmail, veridianCle)},
		ListIDs:     listes,
	}
}

// Une lecture de fiche en panne n'est pas « personne inconnue » : rien n'est écrit, l'erreur remonte et est journalisée.
func TestVeridianListe_LectureFicheEnPanneNEcritRien(t *testing.T) {
	a := nouvelAtelierListe(t)
	a.ws.EXPECT().GetByID(gomock.Any(), veridianWS).Return(a.espace(), nil)
	a.liste.EXPECT().GetLists(gomock.Any(), veridianWS).Return([]*domain.List{{ID: "l1", IsPublic: true}}, nil)
	a.contacts.EXPECT().GetContactByEmail(gomock.Any(), veridianWS, veridianEmail).Return(nil, errors.New("connexion perdue"))
	a.log.EXPECT().WithField("email", veridianEmail).Return(a.log)
	a.log.EXPECT().Error(gomock.Any())
	// Aucun UpsertContact : gomock échoue à la moindre écriture.

	err := a.svc.SubscribeToLists(context.Background(), demandeSignee("l1"), false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to read contact")
	require.False(t, errors.Is(err, domain.ErrContactNotFound), "une panne ne doit pas se lire comme une fiche absente")
}

// Un échec d'écriture de la fiche est journalisé, et l'erreur remonte.
func TestVeridianListe_EchecEcritureFicheEstJournalise(t *testing.T) {
	a := nouvelAtelierListe(t)
	a.ws.EXPECT().GetByID(gomock.Any(), veridianWS).Return(a.espace(), nil)
	a.liste.EXPECT().GetLists(gomock.Any(), veridianWS).Return([]*domain.List{{ID: "l1", IsPublic: true}}, nil)
	a.contacts.EXPECT().GetContactByEmail(gomock.Any(), veridianWS, veridianEmail).Return(nil, domain.ErrContactNotFound)
	a.contacts.EXPECT().UpsertContact(gomock.Any(), veridianWS, gomock.Any()).Return(false, errors.New("écriture refusée"))
	a.log.EXPECT().WithField("email", veridianEmail).Return(a.log)
	a.log.EXPECT().Error(gomock.Any())

	err := a.svc.SubscribeToLists(context.Background(), demandeSignee("l1"), false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to upsert contact")
}

// Parcours 1 : désinscription d'une liste privée, puis retour avec le même lien. Le retour passe par une double
// inscription forcée (statut pending), jamais par un état actif.
func TestVeridianListe_ParcoursDesinscriptionPuisRetour(t *testing.T) {
	a := nouvelAtelierListe(t)
	listePrivee := &domain.List{ID: "privee", IsPublic: false}
	ctx := context.Background()

	// 1. Désinscription par le lien signé.
	a.ws.EXPECT().GetByID(gomock.Any(), veridianWS).Return(a.espace(), nil)
	a.liste.EXPECT().GetLists(gomock.Any(), veridianWS).Return([]*domain.List{listePrivee}, nil)
	a.cl.EXPECT().UpdateContactListStatus(gomock.Any(), veridianWS, veridianEmail, "privee", domain.ContactListStatusUnsubscribed).Return(nil)
	err := a.svc.UnsubscribeFromLists(ctx, &domain.UnsubscribeFromListsRequest{
		WorkspaceID: veridianWS,
		Email:       veridianEmail,
		EmailHMAC:   domain.ComputeEmailHMAC(veridianEmail, veridianCle),
		ListIDs:     []string{"privee"},
	}, false)
	require.NoError(t, err)

	// 2. Retour avec le même lien : la personne est connue, la liste privée est à « unsubscribed ».
	a.ws.EXPECT().GetByID(gomock.Any(), veridianWS).Return(a.espace(), nil)
	a.contacts.EXPECT().GetContactByEmail(gomock.Any(), veridianWS, veridianEmail).Return(&domain.Contact{Email: veridianEmail}, nil)
	a.liste.EXPECT().GetLists(gomock.Any(), veridianWS).Return([]*domain.List{listePrivee}, nil)
	a.cl.EXPECT().GetContactListByIDs(gomock.Any(), veridianWS, veridianEmail, "privee").
		Return(&domain.ContactList{Email: veridianEmail, ListID: "privee", Status: domain.ContactListStatusUnsubscribed}, nil)
	a.cl.EXPECT().AddContactToList(gomock.Any(), veridianWS, gomock.Any()).
		Do(func(_ context.Context, _ string, cl *domain.ContactList) {
			require.Equal(t, domain.ContactListStatusPending, cl.Status, "le retour doit repasser par la double inscription")
		}).Return(nil)
	require.NoError(t, a.svc.SubscribeToLists(ctx, demandeSignee("privee"), false))
}

// Parcours 2 : confirmation d'une double inscription, pending vers active, sans nouvel email.
func TestVeridianListe_ParcoursConfirmationDoubleInscription(t *testing.T) {
	a := nouvelAtelierListe(t)
	ctx := context.Background()
	a.ws.EXPECT().GetByID(gomock.Any(), veridianWS).Return(a.espace(), nil)
	a.contacts.EXPECT().GetContactByEmail(gomock.Any(), veridianWS, veridianEmail).Return(&domain.Contact{Email: veridianEmail}, nil)
	a.liste.EXPECT().GetLists(gomock.Any(), veridianWS).Return([]*domain.List{{ID: "doi", IsPublic: true, IsDoubleOptin: true}}, nil)
	a.cl.EXPECT().GetContactListByIDs(gomock.Any(), veridianWS, veridianEmail, "doi").
		Return(&domain.ContactList{Email: veridianEmail, ListID: "doi", Status: domain.ContactListStatusPending}, nil)
	a.cl.EXPECT().AddContactToList(gomock.Any(), veridianWS, gomock.Any()).
		Do(func(_ context.Context, _ string, cl *domain.ContactList) {
			require.Equal(t, domain.ContactListStatusActive, cl.Status)
		}).Return(nil)
	// Aucun SendEmailForTemplate : aucun mail de confirmation n'est renvoyé à la confirmation.
	require.NoError(t, a.svc.SubscribeToLists(ctx, demandeSignee("doi"), false))
}

// Parcours 3 : une adresse rebondie n'est jamais réinscrite par le lien.
func TestVeridianListe_ParcoursRebondNeSeReinscritPas(t *testing.T) {
	a := nouvelAtelierListe(t)
	a.ws.EXPECT().GetByID(gomock.Any(), veridianWS).Return(a.espace(), nil)
	a.contacts.EXPECT().GetContactByEmail(gomock.Any(), veridianWS, veridianEmail).Return(&domain.Contact{Email: veridianEmail}, nil)
	a.liste.EXPECT().GetLists(gomock.Any(), veridianWS).Return([]*domain.List{{ID: "l1", IsPublic: true}}, nil)
	a.cl.EXPECT().GetContactListByIDs(gomock.Any(), veridianWS, veridianEmail, "l1").
		Return(&domain.ContactList{Email: veridianEmail, ListID: "l1", Status: domain.ContactListStatusBounced}, nil)
	// Aucun AddContactToList : gomock échoue si l'adresse rebondie est réinscrite.
	require.NoError(t, a.svc.SubscribeToLists(context.Background(), demandeSignee("l1"), false))
}

// Liste privée jamais rejointe : refus avant toute écriture de fiche.
func TestVeridianListe_ListePriveeJamaisRejointeRefusee(t *testing.T) {
	a := nouvelAtelierListe(t)
	a.ws.EXPECT().GetByID(gomock.Any(), veridianWS).Return(a.espace(), nil)
	a.liste.EXPECT().GetLists(gomock.Any(), veridianWS).Return([]*domain.List{{ID: "privee", IsPublic: false}}, nil)
	a.cl.EXPECT().GetContactListByIDs(gomock.Any(), veridianWS, veridianEmail, "privee").Return(nil, &domain.ErrContactListNotFound{Message: "not found"})
	err := a.svc.SubscribeToLists(context.Background(), demandeSignee("privee"), false)
	require.EqualError(t, err, "list is not public")
}

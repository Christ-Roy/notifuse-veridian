package repository

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Le type d'événement gardé en base est celui que contact_timeline porte : un événement à nom propre y est suffixé.
func TestVeridianPoserPartage_TypeDEvenement(t *testing.T) {
	nom := "achat"
	for attendu, regle := range map[string]func(*domain.Automation){
		"custom_event.achat": func(a *domain.Automation) { a.Trigger.EventKind, a.Trigger.CustomEventName = "custom_event", &nom },
		"contact.created":    func(a *domain.Automation) { a.Trigger.EventKind = "contact.created" },
	} {
		db, mock, repo := setupAutomationMock(t)
		repo.workspaceRepo = placement{shared: true}
		a := createTestAutomation("auto-1", "ws")
		regle(a)
		mock.ExpectExec(`SELECT \(.*\) FROM \(SELECT \(NULL::contact_timeline\)`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO veridian_automation_declencheur`).
			WithArgs("auto-1", attendu, sqlmock.AnyArg(), a.RootNodeID, string(a.Trigger.Frequency)).WillReturnResult(sqlmock.NewResult(0, 1))
		done, err := repo.veridianPoserPartage(context.Background(), db, "ws", a)
		require.NoError(t, err, attendu)
		require.True(t, done)
		require.NoError(t, mock.ExpectationsWereMet(), attendu)
		_ = db.Close()
	}
}

// Placement illisible : on s'arrête. Créer un déclencheur de base dédiée dans la base partagée le ferait partir pour tous les espaces.
func TestVeridianPartage_PlacementIllisible(t *testing.T) {
	db, mock, repo := setupAutomationMock(t)
	defer func() { _ = db.Close() }()
	panne := errors.New("base système muette")
	repo.workspaceRepo = placement{err: panne}
	require.ErrorIs(t, repo.CreateAutomationTrigger(context.Background(), "ws", createTestAutomation("auto-1", "ws")), panne)
	require.ErrorIs(t, repo.DropAutomationTrigger(context.Background(), "ws", "auto-1"), panne)
	require.NoError(t, mock.ExpectationsWereMet(), "aucun DDL n'est parti")
}

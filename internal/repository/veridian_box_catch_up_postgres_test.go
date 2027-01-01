package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// La requête elle-même est éprouvée sur un vrai PostgreSQL (internal/service/queue, essai de bout en bout). Ici : les dates lues,
// l'effacement, et l'erreur qui remonte (une base muette ne doit pas passer pour « aucune boîte n'attend »).
func TestVeridianBoxCatchUpRepo_LitLesAttentes(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	depuis := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`FROM veridian_box_catch_up`).
		WillReturnRows(sqlmock.NewRows([]string{"integration_id", "depuis"}).AddRow("boite", depuis))
	got, err := NewVeridianBoxCatchUpRepositoryWithDB(db).BoxesAwaitingCatchUp(context.Background(), "ws")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, depuis, got["boite"])
}

func TestVeridianBoxCatchUpRepo_EffaceLAttente(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.ExpectExec(`DELETE FROM veridian_box_catch_up WHERE integration_id = \$1`).WithArgs("boite").WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, NewVeridianBoxCatchUpRepositoryWithDB(db).ClearCatchUp(context.Background(), "ws", "boite"))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestVeridianBoxCatchUpRepo_LErreurRemonte(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.ExpectQuery(`FROM veridian_box_catch_up`).WillReturnError(errors.New("base muette"))
	_, err = NewVeridianBoxCatchUpRepositoryWithDB(db).BoxesAwaitingCatchUp(context.Background(), "ws")
	require.Error(t, err)
}

// Sans base de l'espace (constructeur de production), l'erreur de connexion remonte.
func TestVeridianBoxCatchUpRepo_SansConnexionLErreurRemonte(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	wsRepo.EXPECT().GetConnection(gomock.Any(), "ws").Return(nil, errors.New("pas de base")).Times(2)
	_, err := NewVeridianBoxCatchUpRepository(wsRepo).BoxesAwaitingCatchUp(context.Background(), "ws")
	require.Error(t, err)
	require.Error(t, NewVeridianBoxCatchUpRepository(wsRepo).ClearCatchUp(context.Background(), "ws", "boite"))
}

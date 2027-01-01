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

// La requête elle-même est éprouvée sur un vrai PostgreSQL : internal/veridian/boxpassword/refus_depuis_pg_test.go.
// Ici : la date lue, et l'erreur qui remonte (une base muette ne doit pas passer pour « aucune boîte refusée »).
func TestVeridianBoxRefusalRepo_LitLesDatesPresentes(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	since := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`FROM veridian_box_refusal WHERE first_refused_at IS NOT NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"integration_id", "first_refused_at"}).AddRow("boite", since))
	got, err := NewVeridianBoxRefusalRepositoryWithDB(db).BoxRefusedSince(context.Background(), "ws")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, since, got["boite"])
}

func TestVeridianBoxRefusalRepo_LErreurRemonte(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.ExpectQuery(`FROM veridian_box_refusal`).WillReturnError(errors.New("base muette"))
	_, err = NewVeridianBoxRefusalRepositoryWithDB(db).BoxRefusedSince(context.Background(), "ws")
	require.Error(t, err)
}

// Sans base de l'espace (constructeur de production), l'erreur de connexion remonte : aucune boîte n'est réputée saine.
func TestVeridianBoxRefusalRepo_SansConnexionLErreurRemonte(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	wsRepo.EXPECT().GetConnection(gomock.Any(), "ws").Return(nil, errors.New("pas de base"))
	_, err := NewVeridianBoxRefusalRepository(wsRepo).BoxRefusedSince(context.Background(), "ws")
	require.Error(t, err)
}

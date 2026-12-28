package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// La requête elle-même est éprouvée sur un vrai PostgreSQL, avec ce que la relève écrit : internal/veridian/boxpassword/inboxsync_pg_test.go.
// Ici : les dates absentes, et l'erreur qui remonte (sinon une base muette passerait pour « aucune boîte en panne »).
func TestVeridianInboxSyncRepo_DatesAbsentes(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ran := time.Date(2026, 12, 28, 19, 0, 0, 0, time.UTC)
	ok := ran.Add(-time.Hour)
	mock.ExpectQuery(`FROM veridian_mail_sync_state`).WillReturnRows(sqlmock.NewRows([]string{"integration_id", "last_run_at", "last_ok_at", "last_error"}).
		AddRow("lue", ran, ok, "").AddRow("jamais-lue", ran, nil, "refus").AddRow("jamais-relevee", nil, nil, ""))
	got, err := NewVeridianInboxSyncRepositoryWithDB(db).InboxSyncs(context.Background(), "ws")
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, ran, *got["lue"].LastRunAt)
	assert.Equal(t, ok, *got["lue"].LastOKAt)
	assert.Nil(t, got["jamais-lue"].LastOKAt)
	assert.Equal(t, "refus", got["jamais-lue"].LastError)
	assert.Nil(t, got["jamais-relevee"].LastRunAt)
}

func TestVeridianInboxSyncRepo_LErreurRemonte(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.ExpectQuery(`FROM veridian_mail_sync_state`).WillReturnError(errors.New("base injoignable"))
	got, err := NewVeridianInboxSyncRepositoryWithDB(db).InboxSyncs(context.Background(), "ws")
	require.ErrorContains(t, err, "base injoignable")
	assert.Nil(t, got)

	mock.ExpectQuery(`FROM veridian_mail_sync_state`).WillReturnRows(sqlmock.NewRows([]string{"integration_id", "last_run_at", "last_ok_at", "last_error"}).
		AddRow("a", nil, nil, "").RowError(0, errors.New("flux coupé")))
	_, err = NewVeridianInboxSyncRepositoryWithDB(db).InboxSyncs(context.Background(), "ws")
	require.ErrorContains(t, err, "flux coupé")
}

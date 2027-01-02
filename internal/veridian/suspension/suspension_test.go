package suspension

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestLecteur(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	l, ctx := &Lecteur{DB: db}, context.Background()

	mock.ExpectQuery("veridian_plan").WithArgs("a").WillReturnRows(sqlmock.NewRows([]string{"s"}).AddRow(true))
	for range 2 { // la seconde lecture ne touche pas la base
		s, err := l.Suspended(ctx, "a")
		require.NoError(t, err)
		require.True(t, s)
	}
	mock.ExpectQuery("veridian_plan").WithArgs("sans-plan").WillReturnRows(sqlmock.NewRows([]string{"s"}))
	s, err := l.Suspended(ctx, "sans-plan")
	require.NoError(t, err)
	require.False(t, s)

	// Une panne n'est jamais prise pour « ouvert », ni gardée en mémoire.
	mock.ExpectQuery("veridian_plan").WithArgs("b").WillReturnError(errors.New("panne"))
	_, err = l.Suspended(ctx, "b")
	require.Error(t, err)
	mock.ExpectQuery("veridian_plan").WithArgs("b").WillReturnRows(sqlmock.NewRows([]string{"s"}).AddRow(false))
	s, err = l.Suspended(ctx, "b")
	require.NoError(t, err)
	require.False(t, s)

	// Passé le délai, l'état est relu : une reprise se voit.
	l.connu["a"] = etat{suspendu: true, jusqu: time.Now().Add(-time.Second)}
	mock.ExpectQuery("veridian_plan").WithArgs("a").WillReturnRows(sqlmock.NewRows([]string{"s"}).AddRow(false))
	s, err = l.Suspended(ctx, "a")
	require.NoError(t, err)
	require.False(t, s)
	require.NoError(t, mock.ExpectationsWereMet())
}

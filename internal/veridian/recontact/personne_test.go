package recontact

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

type ouvreurFixe struct {
	texte string
	err   error
}

func (o ouvreurFixe) OpenText(string, string) (string, error) { return o.texte, o.err }

// Le SQL est éprouvé sur une vraie base dans sharedspace/boot (TestHTTP_UnePersonne) ; ici, ce que Personne fait de sa ligne.
func TestPersonne(t *testing.T) {
	recue := time.Date(2026, time.December, 20, 9, 0, 0, 0, time.UTC)
	posee := time.Date(2027, time.June, 10, 0, 0, 0, 0, time.UTC)
	colonnes := []string{"reponse_le", "recontact_a", "pose_par", "pose_par_genre", "id", "body_text", "interet"}

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectQuery("veridian_contact_recontact").WithArgs("a@exemple.test").
		WillReturnRows(sqlmock.NewRows(colonnes).AddRow(recue, posee, "r@exemple.test", "personne", "m1", "x", "plus_tard"))
	p, err := Personne(context.Background(), db, "ws", ouvreurFixe{err: errors.New("clé changée")}, " A@Exemple.test ")
	require.NoError(t, err)
	require.Equal(t, "2027-06-10", *p.DatePosee, "un texte illisible n'empêche pas de montrer la date posée")
	require.Nil(t, p.Reponse)
	require.Nil(t, p.Suggestion)

	mock.ExpectQuery("veridian_contact_recontact").WillReturnRows(sqlmock.NewRows(colonnes))
	p, err = Personne(context.Background(), db, "ws", nil, "inconnue@exemple.test")
	require.NoError(t, err)
	require.Nil(t, p)

	mock.ExpectQuery("veridian_contact_recontact").WillReturnError(errors.New("base en panne"))
	_, err = Personne(context.Background(), db, "ws", nil, "a@exemple.test")
	require.Error(t, err, "une panne n'est jamais « aucune date »")
}

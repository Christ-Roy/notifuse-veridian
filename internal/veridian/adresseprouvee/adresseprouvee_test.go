package adresseprouvee

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// L'adresse est gardée en empreinte, sans casse ni blancs, et rien ne s'écrit sans personne ou sans adresse.
func TestNoter(t *testing.T) {
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	require.NoError(t, Noter(ctx, nil, "u", "a@societe.example"))
	require.NoError(t, Noter(ctx, db, "", "a@societe.example"))
	require.NoError(t, Noter(ctx, db, "u", "  "))
	h := sha256.Sum256([]byte("paul@societe.example"))
	m.ExpectExec(`INSERT INTO veridian_adresse_prouvee`).WithArgs("u", hex.EncodeToString(h[:])).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, Noter(ctx, db, "u", " Paul@Societe.example "))
	require.NoError(t, m.ExpectationsWereMet())
}

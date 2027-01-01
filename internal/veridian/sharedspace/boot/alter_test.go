package boot

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// ALTER bloqué en vrai (fiche 119, point 4) : un ALTER qui attend un verrou tenu par une requête de client rend 55P03 à son
// délai (lock_timeout du propriétaire), la reprise le reconnaît, et il passe quand le verrou est libéré.
func TestAlterBloque_VraiVerrouReprisUneFois(t *testing.T) {
	db := testpg.System(t, func(db *sql.DB) error {
		_, err := db.Exec(`CREATE TABLE verrou_essai (id INT)`)
		return err
	})
	ctx := context.Background()

	// Une requête de client tient la table (ACCESS SHARE d'une lecture ouverte, dans une transaction).
	tenu, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tenu.ExecContext(ctx, `LOCK TABLE verrou_essai IN ACCESS SHARE MODE`)
	require.NoError(t, err)

	// Le propriétaire : même délai que la production (3 s), sur sa propre connexion.
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	_, err = conn.ExecContext(ctx, `SET lock_timeout = '300ms'`)
	require.NoError(t, err)

	_, err = conn.ExecContext(ctx, `ALTER TABLE verrou_essai ADD COLUMN x INT`)
	require.Error(t, err)
	require.True(t, verrouTropLong(err), "le 55P03 réel doit être reconnu : %v", err)

	require.NoError(t, tenu.Rollback())
	_, err = conn.ExecContext(ctx, `ALTER TABLE verrou_essai ADD COLUMN x INT`)
	require.NoError(t, err, "une fois libérée, la table accepte l'ALTER")
}

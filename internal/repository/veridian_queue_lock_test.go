package repository

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// Base dédiée : les verrous de table de l'amont. Base partagée : jamais la table, un verrou sur l'espace. Placement illisible : on s'arrête.
// L'effet sur les autres clients se prouve sur un vrai serveur (sharedspace/boot, chemins_hors_web_test.go).
func TestVeridianLockQueue(t *testing.T) {
	panne := errors.New("base système muette")
	for nom, c := range map[string]struct {
		p        placement
		exclusif bool
		attendu  string
	}{
		"dédiée, mise en file":   {placement{}, false, `^LOCK TABLE email_queue IN ROW EXCLUSIVE MODE$`},
		"dédiée, suppression":    {placement{}, true, `^LOCK TABLE email_queue IN SHARE MODE$`},
		"partagée, mise en file": {placement{shared: true}, false, `pg_advisory_xact_lock_shared`},
		"partagée, suppression":  {placement{shared: true}, true, `pg_advisory_xact_lock\(`},
		"illisible":              {placement{err: panne}, true, ``},
	} {
		t.Run(nom, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			mock.ExpectBegin()
			if c.attendu != "" {
				e := mock.ExpectExec(c.attendu)
				if c.p.shared {
					e.WithArgs("ws")
				}
				e.WillReturnResult(sqlmock.NewResult(0, 0))
			}
			tx, err := db.Begin()
			require.NoError(t, err)
			err = (&EmailQueueRepository{workspaceRepo: c.p}).veridianLockQueue(context.Background(), tx, "ws", c.exclusif)
			if c.attendu == "" {
				require.ErrorIs(t, err, panne)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

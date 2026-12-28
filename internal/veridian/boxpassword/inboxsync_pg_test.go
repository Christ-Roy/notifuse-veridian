package boxpassword

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// syncTable : l'ordre de création de la table, pris dans le schéma du module (les autres tables ne servent pas ici).
func syncTable(t *testing.T) string {
	for _, q := range mailbox.AllSchemaStatements() {
		if strings.Contains(q, "CREATE TABLE IF NOT EXISTS veridian_mail_sync_state") {
			return q
		}
	}
	t.Fatal("table veridian_mail_sync_state absente du schéma")
	return ""
}

// La vue des profils lit l'état que la relève écrit ici : même table, vrais messages d'erreur (fiche 123).
func TestInboxSyncs_LitCeQueLaReleveEcrit(t *testing.T) {
	db := testpg.System(t, func(db *sql.DB) error {
		_, err := db.Exec(syncTable(t))
		return err
	})
	s := mailbox.NewStore(func(context.Context, string) (*sql.DB, error) { return db, nil }, func(context.Context, string) (string, error) { return "cle-de-test", nil })
	ctx := context.Background()
	refused := "authentification IMAP: imap: NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)"
	require.NoError(t, s.SaveSync(ctx, "ws", "lue", "INBOX", 1, 10, "", true, "", 3))
	require.NoError(t, s.SaveSync(ctx, "ws", "refusee", "INBOX", 1, 10, "", true, "", 3))
	require.NoError(t, s.SaveSync(ctx, "ws", "refusee", "INBOX", 1, 10, "", false, refused, 0))
	require.NoError(t, s.SaveSync(ctx, "ws", "deplacee", "INBOX", 1, 10, "", false, refused, 0))
	_, err := db.Exec(`UPDATE veridian_mail_sync_state SET last_run_at = now() - interval '3 days' WHERE integration_id = 'deplacee'`)
	require.NoError(t, err)
	require.NoError(t, s.SaveSync(ctx, "ws", "deplacee", "Prospects", 1, 1, "", true, "", 0))
	require.NoError(t, s.SaveSync(ctx, "ws", "__history__", "message_history", 0, 0, "x", true, "", 0))

	got, err := repository.NewVeridianInboxSyncRepositoryWithDB(db).InboxSyncs(ctx, "ws")
	require.NoError(t, err)
	require.Len(t, got, 3, "le repère interne de l'historique n'est pas une boîte")
	require.Empty(t, got["lue"].LastError)
	require.Empty(t, got["deplacee"].LastError, "le dossier relevé en dernier fait foi")
	require.Equal(t, refused, got["refusee"].LastError)
	require.NotNil(t, got["refusee"].LastOKAt, "un refus n'efface pas la date de la dernière lecture")
	require.True(t, domain.VeridianIMAPAuthRefused(got["refusee"].LastError))
	require.WithinDuration(t, time.Now(), *got["refusee"].LastRunAt, time.Minute)
}

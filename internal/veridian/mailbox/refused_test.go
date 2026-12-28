package mailbox

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/pkg/logger"
)

// Le refus d'un identifiant prévient ce qui répare, une fois le refus écrit ; une panne de réseau ne prévient personne (fiche 123).
func TestSetRefusedHandler_SeulementUnRefusDIdentifiant(t *testing.T) {
	s, _ := testStore(t)
	ws, integ := testWorkspace()
	b := newFakeBox()
	var calls []string
	var written string
	SetRefusedHandler(func(ctx context.Context, workspaceID, integrationID string) {
		calls = append(calls, workspaceID+"/"+integrationID)
		st, err := s.ListSync(ctx, workspaceID)
		require.NoError(t, err)
		written = st[integrationID].LastError
	})
	t.Cleanup(func() { SetRefusedHandler(nil) })
	sync := NewSyncer(s, testIngestor(s), b, nil, logger.NewLoggerWithLevel("disabled"))

	b.dialErr = errors.New("connexion IMAP h:993: i/o timeout")
	sync.SyncBox(context.Background(), ws, integ)
	require.Empty(t, calls)

	b.dialErr = errors.New("authentification IMAP: imap: NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)")
	sync.SyncBox(context.Background(), ws, integ)
	require.Equal(t, []string{"ws1/imap1"}, calls)
	require.Contains(t, written, "AUTHENTICATIONFAILED")

	b.dialErr = nil
	sync.SyncBox(context.Background(), ws, integ)
	require.Len(t, calls, 1)

	SetRefusedHandler(nil) // sans module branché, la relève continue comme avant
	b.dialErr = errors.New("authentification IMAP: imap: NO LOGIN failed")
	sync.SyncBox(context.Background(), ws, integ)
	require.Len(t, calls, 1)
}

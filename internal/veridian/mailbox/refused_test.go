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

// Refus constaté par l'autre lecteur : écrit et réparé sans se connecter, sans perdre le repère ni la date de dernière lecture.
func TestSyncer_BoxRefused(t *testing.T) {
	s, _ := testStore(t)
	ws, integ := testWorkspace()
	b := newFakeBox()
	b.msgs[1], b.msgs[2] = replyN(1), replyN(2)
	sync := NewSyncer(s, testIngestor(s), b, nil, logger.NewLoggerWithLevel("disabled"))
	sync.SyncBox(context.Background(), ws, integ)
	before, err := s.ListSync(context.Background(), ws.ID)
	require.NoError(t, err)
	require.EqualValues(t, 2, before["imap1"].LastUID)

	var calls []string
	SetRefusedHandler(func(_ context.Context, workspaceID, integrationID string) {
		calls = append(calls, workspaceID+"/"+integrationID)
	})
	t.Cleanup(func() { SetRefusedHandler(nil) })
	b.dialErr = errors.New("personne ne doit se connecter ici")
	sync.BoxRefused(context.Background(), ws, integ, "authentification IMAP: imap: NO LOGIN failed")
	after, err := s.ListSync(context.Background(), ws.ID)
	require.NoError(t, err)
	require.Equal(t, "authentification IMAP: imap: NO LOGIN failed", after["imap1"].LastError)
	require.Equal(t, before["imap1"].LastUID, after["imap1"].LastUID)
	require.Equal(t, before["imap1"].UIDValidity, after["imap1"].UIDValidity)
	require.Equal(t, before["imap1"].LastOKAt, after["imap1"].LastOKAt, "« plus lue depuis » ne bouge pas")
	require.Equal(t, []string{"ws1/imap1"}, calls)

	sync.BoxRefused(context.Background(), nil, integ, "x")
	sync.BoxRefused(context.Background(), ws, nil, "x")
	require.Len(t, calls, 1)
}

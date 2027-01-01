package mailbox_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailboxtest"
)

// Count rend le total du filtre, pas la taille d'une page.
func TestCount_TotalDuFiltrePasDeLaPage(t *testing.T) {
	store, _ := mailboxtest.NewStore(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("m%d", i)
		_, err := store.InsertInbound(ctx, &mailbox.Message{ID: id, WorkspaceID: "ws1", Direction: mailbox.DirectionIn, Kind: mailbox.KindReplyHuman,
			MessageID: "<" + id + "@x.test>", ThreadID: id, ContactEmail: id + "@x.test", FromAddr: id + "@x.test", Subject: "Re", OccurredAt: time.Now().UTC()})
		require.NoError(t, err)
	}
	f := mailbox.Filter{Kinds: []mailbox.Kind{mailbox.KindReplyHuman}, Limit: 1, ExcludeLabels: []string{mailbox.LabelAuto}}
	l, next, err := store.List(ctx, "ws1", f)
	require.NoError(t, err)
	assert.Len(t, l, 1)
	assert.NotEmpty(t, next)
	n, err := store.Count(ctx, "ws1", f)
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	n, err = store.Count(ctx, "ws1", mailbox.Filter{Labels: []string{"rdv"}})
	require.NoError(t, err)
	assert.Zero(t, n, "filtre d'intérêt seul : clause bien formée")
}

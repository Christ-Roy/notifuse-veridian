package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

type gardienDeTest struct {
	err    error
	statut domain.ContactListStatus
}

func (g gardienDeTest) Retenir(context.Context, string, string) error { return g.err }
func (g gardienDeTest) Inscription(context.Context, string, string, string) (domain.ContactListStatus, error) {
	return g.statut, g.err
}

func TestVeridianRefus_Gardien(t *testing.T) {
	ctx := context.Background()
	t.Cleanup(func() { SetVeridianGardienRefus(nil) })

	SetVeridianGardienRefus(nil)
	require.NoError(t, veridianRetenirRefus(ctx, "ws", "a@x.fr"))
	cl, err := veridianRefusInscription(ctx, "ws", "a@x.fr", "l")
	require.NoError(t, err)
	require.Nil(t, cl)

	SetVeridianGardienRefus(gardienDeTest{err: errors.New("panne")})
	require.ErrorContains(t, veridianRetenirRefus(ctx, "ws", "a@x.fr"), "panne")
	_, err = veridianRefusInscription(ctx, "ws", "a@x.fr", "l")
	require.ErrorContains(t, err, "panne")

	SetVeridianGardienRefus(gardienDeTest{statut: domain.ContactListStatusUnsubscribed})
	cl, err = veridianRefusInscription(ctx, "ws", "a@x.fr", "l")
	require.NoError(t, err)
	require.Equal(t, domain.ContactListStatusUnsubscribed, cl.Status)
}

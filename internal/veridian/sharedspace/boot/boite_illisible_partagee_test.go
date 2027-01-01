package boot_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/veridian/boxpassword"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Fiche 134 dans la base partagée : l'attente de rattrapage s'écrit au refus, se lit par l'espace seul, et s'efface par le rattrapage, le tout
// avec le rôle applicatif (celui de la production).
func TestBoiteIllisible_AttenteDansLaBasePartagee(t *testing.T) {
	m := monter(t)
	ctx := context.Background()
	m.naitre(t, "alpha")
	m.naitre(t, "beta")

	p := boxpassword.Pace{
		DB:     func(c context.Context, ws string) (*sql.DB, error) { return m.espace.GetConnection(c, ws) },
		Secret: "k",
		Log:    logger.NewLoggerWithLevel("disabled"),
	}
	b := &domain.Integration{ID: "boite-1", UpdatedAt: time.Now().Add(-time.Hour),
		IMAPSettings: &domain.IMAPSettings{Host: "imap.gmail.com", Port: 993, Username: "a@exemple.fr", Password: "x"}}
	before := time.Now().Add(-time.Minute)
	p.Refused(ctx, "alpha", b)

	store := repository.NewVeridianBoxCatchUpRepository(m.espace)
	got, err := store.BoxesAwaitingCatchUp(ctx, "alpha")
	require.NoError(t, err)
	require.Contains(t, got, "boite-1")
	require.True(t, got["boite-1"].After(before), "l'attente part du refus, écrite avec le rôle applicatif")

	other, err := store.BoxesAwaitingCatchUp(ctx, "beta")
	require.NoError(t, err)
	require.NotContains(t, other, "boite-1", "l'espace voisin n'attend pas ce rattrapage")

	require.Equal(t, 1, un(t, m.admin, `SELECT COUNT(*) FROM veridian_box_catch_up WHERE integration_id = 'boite-1'`), "la base partagée porte la ligne")

	require.NoError(t, store.ClearCatchUp(ctx, "alpha", "boite-1"))
	require.Equal(t, 0, un(t, m.admin, `SELECT COUNT(*) FROM veridian_box_catch_up WHERE integration_id = 'boite-1'`), "le rattrapage l'efface")
}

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

// Fiche 134 dans la base partagée : la date du premier refus s'écrit avec le rôle applicatif (comme les autres écritures de boîte),
// reste dans l'espace, et se relit par l'espace seul.
func TestBoiteIllisible_PremierRefusDansLaBasePartagee(t *testing.T) {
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

	got, err := repository.NewVeridianBoxRefusalRepository(m.espace).BoxRefusedSince(ctx, "alpha")
	require.NoError(t, err)
	require.Contains(t, got, "boite-1")
	require.True(t, got["boite-1"].After(before), "date du premier refus écrite avec le rôle applicatif")

	other, err := repository.NewVeridianBoxRefusalRepository(m.espace).BoxRefusedSince(ctx, "beta")
	require.NoError(t, err)
	require.NotContains(t, other, "boite-1", "l'espace voisin ne voit pas ce refus")

	require.Equal(t, 1, un(t, m.admin, `SELECT COUNT(*) FROM veridian_box_refusal WHERE first_refused_at IS NOT NULL`),
		"la base partagée porte la colonne")
}

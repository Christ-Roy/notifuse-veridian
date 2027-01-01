package boxpassword

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Fiche 134 : la date du PREMIER refus (V114) est celle qui dit depuis quand une boîte est refusée. Elle tient pendant les refus suivants
// d'un même mot de passe, et repart à zéro après une acceptation ou un nouveau mot de passe. Éprouvé sur un vrai PostgreSQL.
func migratedRefus(t *testing.T) *sql.DB {
	t.Helper()
	return testpg.System(t, func(db *sql.DB) error {
		for _, spec := range veridian.Default.List() {
			if spec.Number != 106 && spec.Number != 114 {
				continue
			}
			for _, q := range spec.Workspace {
				if _, err := db.Exec(q); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func paceRefus(db *sql.DB) Pace {
	return Pace{DB: func(context.Context, string) (*sql.DB, error) { return db, nil }, Secret: "k", Log: logger.NewLoggerWithLevel("disabled")}
}

func boiteRefus() *domain.Integration {
	return &domain.Integration{ID: "boite", UpdatedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		IMAPSettings: &domain.IMAPSettings{Host: "imap.gmail.com", Port: 993, Username: "a@exemple.fr", Password: "ancien"}}
}

func premierRefusDe(t *testing.T, db *sql.DB, id string) time.Time {
	t.Helper()
	var since time.Time
	require.NoError(t, db.QueryRow(`SELECT first_refused_at FROM veridian_box_refusal WHERE integration_id = $1`, id).Scan(&since))
	return since
}

func TestRefusDepuis_PremierRefusDurable(t *testing.T) {
	ctx := context.Background()
	db := migratedRefus(t)
	p := paceRefus(db)
	b := boiteRefus()

	// Premier refus : la date est celle de maintenant.
	before := time.Now().Add(-time.Minute)
	p.Refused(ctx, "ws", b)
	require.True(t, premierRefusDe(t, db, b.ID).After(before))

	// Deux heures plus tard, le même mot de passe est encore refusé : la date de début ne bouge pas (la date de dernier refus, elle, avance).
	_, err := db.Exec(`UPDATE veridian_box_refusal SET first_refused_at = first_refused_at - interval '2 hours', refused_at = refused_at - interval '2 hours', next_try_at = next_try_at - interval '2 hours'`)
	require.NoError(t, err)
	start := premierRefusDe(t, db, b.ID)
	p.Refused(ctx, "ws", b)
	require.Equal(t, start.UnixMicro(), premierRefusDe(t, db, b.ID).UnixMicro(), "même mot de passe : le refus a commencé au premier passage")

	// Le lecteur la rend : la boîte est refusée depuis plus d'une heure.
	got, err := repository.NewVeridianBoxRefusalRepositoryWithDB(db).BoxRefusedSince(ctx, "ws")
	require.NoError(t, err)
	require.True(t, time.Since(got[b.ID]) > time.Hour, "depuis 2 h")

	// Acceptation : la ligne disparaît. Un refus plus tard repart d'aujourd'hui.
	p.Accepted(ctx, "ws", b)
	got, err = repository.NewVeridianBoxRefusalRepositoryWithDB(db).BoxRefusedSince(ctx, "ws")
	require.NoError(t, err)
	require.Empty(t, got)
	p.Refused(ctx, "ws", b)
	require.True(t, time.Since(premierRefusDe(t, db, b.ID)) < time.Minute)

	// Nouveau mot de passe refusé : un nouveau refus, qui repart de zéro.
	_, err = db.Exec(`UPDATE veridian_box_refusal SET first_refused_at = first_refused_at - interval '3 hours'`)
	require.NoError(t, err)
	b.IMAPSettings.Password = "neuf"
	p.Refused(ctx, "ws", b)
	require.True(t, time.Since(premierRefusDe(t, db, b.ID)) < time.Minute, "nouveau mot de passe : nouvelle date")
}

// Une boîte déjà refusée avant V114 : la migration date son refus au dernier passage. La retenue peut donc commencer, au plus tard une
// heure après le démarrage (et non jamais).
func TestRefusDepuis_RefusAnterieurReprisAuDernierPassage(t *testing.T) {
	ctx := context.Background()
	db := testpg.System(t, func(db *sql.DB) error {
		for _, spec := range veridian.Default.List() {
			if spec.Number != 106 {
				continue
			}
			for _, q := range spec.Workspace {
				if _, err := db.Exec(q); err != nil {
					return err
				}
			}
		}
		_, err := db.Exec(`INSERT INTO veridian_box_refusal (integration_id, fingerprint, refusals, refused_at, next_try_at)
			VALUES ('ancienne', REPEAT('a', 64), 3, clock_timestamp() - interval '10 minutes', clock_timestamp() + interval '50 minutes')`)
		if err != nil {
			return err
		}
		for _, spec := range veridian.Default.List() {
			if spec.Number != 114 {
				continue
			}
			for _, q := range spec.Workspace {
				if _, err := db.Exec(q); err != nil {
					return err
				}
			}
		}
		return nil
	})
	var since, last time.Time
	require.NoError(t, db.QueryRow(`SELECT first_refused_at, refused_at FROM veridian_box_refusal WHERE integration_id = 'ancienne'`).Scan(&since, &last))
	require.Equal(t, last.UnixMicro(), since.UnixMicro(), "reprise au dernier passage")
	got, err := repository.NewVeridianBoxRefusalRepositoryWithDB(db).BoxRefusedSince(ctx, "ws")
	require.NoError(t, err)
	require.Contains(t, got, "ancienne")
}

// Une ligne sans date (écrite sans la colonne, ou par un ancien binaire) n'est jamais rendue : dans le doute, aucune retenue.
func TestRefusDepuis_LigneSansDateNonRendue(t *testing.T) {
	ctx := context.Background()
	db := migratedRefus(t)
	_, err := db.Exec(`INSERT INTO veridian_box_refusal (integration_id, fingerprint, refusals, next_try_at)
		VALUES ('sans-date', REPEAT('b', 64), 2, clock_timestamp() + interval '1 hour')`)
	require.NoError(t, err)
	got, err := repository.NewVeridianBoxRefusalRepositoryWithDB(db).BoxRefusedSince(ctx, "ws")
	require.NoError(t, err)
	require.NotContains(t, got, "sans-date")
}

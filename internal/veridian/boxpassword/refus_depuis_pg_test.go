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

// Fiche 134 : l'attente de rattrapage (V114) part du PREMIER refus. Elle ne bouge plus tant qu'un cycle « rattrapé » ne l'a pas levée :
// ni un nouveau mot de passe refusé, ni une acceptation, ni un redémarrage ne la remettent à zéro. Éprouvé sur un vrai PostgreSQL.
func migratedRefus(t *testing.T, numbers ...int) *sql.DB {
	t.Helper()
	return testpg.System(t, func(db *sql.DB) error {
		for _, spec := range veridian.Default.List() {
			for _, n := range numbers {
				if spec.Number != n {
					continue
				}
				for _, q := range spec.Workspace {
					if _, err := db.Exec(q); err != nil {
						return err
					}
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

func attenteDe(t *testing.T, db *sql.DB, id string) (time.Time, bool) {
	t.Helper()
	var depuis time.Time
	err := db.QueryRow(`SELECT depuis FROM veridian_box_catch_up WHERE integration_id = $1`, id).Scan(&depuis)
	if err == sql.ErrNoRows {
		return time.Time{}, false
	}
	require.NoError(t, err)
	return depuis, true
}

func TestRefusDepuis_AttenteDuPremierRefusResisteAuxRefusSuivants(t *testing.T) {
	ctx := context.Background()
	db := migratedRefus(t, 106, 114)
	p := paceRefus(db)
	b := boiteRefus()
	store := repository.NewVeridianBoxCatchUpRepositoryWithDB(db)

	before := time.Now().Add(-time.Minute)
	p.Refused(ctx, "ws", b)
	depuis, ok := attenteDe(t, db, b.ID)
	require.True(t, ok)
	require.True(t, depuis.After(before), "l'attente part du premier refus")

	// Deux heures plus tard, même refus : la date ne bouge pas.
	_, err := db.Exec(`UPDATE veridian_box_catch_up SET depuis = depuis - interval '2 hours'`)
	require.NoError(t, err)
	vieux, _ := attenteDe(t, db, b.ID)
	p.Refused(ctx, "ws", b)
	again, _ := attenteDe(t, db, b.ID)
	require.Equal(t, vieux.UnixMicro(), again.UnixMicro(), "même mot de passe : l'attente ne repart pas de zéro")

	// Nouveau mot de passe, lui aussi refusé : l'attente ne repart pas non plus (le trou du code précédent).
	b.IMAPSettings.Password = "neuf"
	p.Refused(ctx, "ws", b)
	withNew, _ := attenteDe(t, db, b.ID)
	require.Equal(t, vieux.UnixMicro(), withNew.UnixMicro(), "nouveau mot de passe refusé : l'attente reste datée du premier refus")

	// Acceptation : la ligne de refus disparaît, l'attente de rattrapage reste.
	p.Accepted(ctx, "ws", b)
	_, still := attenteDe(t, db, b.ID)
	require.True(t, still, "accepté n'efface pas l'attente : seul un cycle rattrapé le fait")

	// Le lecteur la rend, et seul l'effacement par le rattrapage la lève.
	got, err := store.BoxesAwaitingCatchUp(ctx, "ws")
	require.NoError(t, err)
	require.Contains(t, got, b.ID)
	require.NoError(t, store.ClearCatchUp(ctx, "ws", b.ID))
	_, still = attenteDe(t, db, b.ID)
	require.False(t, still)
}

// Une boîte déjà refusée avant V114 : la migration date son attente à son dernier passage, et la retenue peut commencer au plus tard une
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
	var depuis, last time.Time
	require.NoError(t, db.QueryRow(`SELECT depuis FROM veridian_box_catch_up WHERE integration_id = 'ancienne'`).Scan(&depuis))
	require.NoError(t, db.QueryRow(`SELECT refused_at FROM veridian_box_refusal WHERE integration_id = 'ancienne'`).Scan(&last))
	require.Equal(t, last.UnixMicro(), depuis.UnixMicro(), "reprise au dernier passage")
	got, err := repository.NewVeridianBoxCatchUpRepositoryWithDB(db).BoxesAwaitingCatchUp(ctx, "ws")
	require.NoError(t, err)
	require.Contains(t, got, "ancienne")
}

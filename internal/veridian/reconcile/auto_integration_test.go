package reconcile

import (
	"context"
	"database/sql"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Passage automatique sur un vrai PostgreSQL, même jeu de données que TestIntegration_DetectAndRepairEveryInvariant.
// Se lance avec VERIDIAN_TEST_POSTGRES_DSN ; sans elle, il est ignoré.

func itService(t *testing.T, db *sql.DB) *Service {
	ctrl := gomock.NewController(t)
	wr := mocks.NewMockWorkspaceRepository(ctrl)
	wr.EXPECT().GetConnection(gomock.Any(), "ws").Return(db, nil).AnyTimes()
	return &Service{
		Conn:  wr,
		Stats: repository.NewVeridianProspectionStatsRepository(wr),
		Log:   logger.NewLoggerWithLevel("error"),
		Pause: 0,
	}
}

func itFindings(t *testing.T, db *sql.DB, includeResolved bool) []Finding {
	fs, err := ListFindings(context.Background(), db, ListOptions{IncludeResolved: includeResolved, Limit: 500})
	require.NoError(t, err)
	return fs
}

func TestIntegration_AutoRepairAppliesOnlySafeFindings(t *testing.T) {
	db := itDB(t)
	itSeed(t, db)
	ctx := context.Background()
	svc := itService(t, db)

	res, err := svc.AutoRepair(ctx, "ws")
	require.NoError(t, err)
	assert.Zero(t, res.Failed, "aucune réparation sûre ne doit échouer")
	assert.Zero(t, res.Residual, "tout ce qui est réparé disparaît au rejeu")
	assert.Equal(t, res.Applied, res.Verified, "chaque réparation est vérifiée par le rejeu du contrôle")
	assert.Positive(t, res.Applied)
	assert.Positive(t, res.Manual, "les écarts à jugement restent à la main")

	// Ce qui est réparé est clos par « auto », trace applied_auto ; le reste reste ouvert.
	applied := 0
	for _, f := range itFindings(t, db, true) {
		switch f.SubjectRef {
		case "replied_enrolled:seq", "excluded_enrolled:seq", "file_deja_envoye:seq":
			assert.Nil(t, f.ResolvedAt, "à la main, reste ouvert : %s", f.SubjectRef)
			continue
		}
		if f.ResolvedAt != nil && f.ResolvedBy == "auto" && f.Resolution["how"] == "applied_auto" {
			applied++
			assert.NotEmpty(t, f.Resolution["action"], f.SubjectRef)
		}
	}
	assert.Equal(t, res.Applied, applied, "le journal (écarts clos par auto) et le compte rendu concordent")

	// Les effets réels.
	var st, reason string
	require.NoError(t, db.QueryRow(`SELECT status, exit_reason FROM contact_automations WHERE id = 'ca-bnc'`).Scan(&st, &reason))
	assert.Equal(t, "exited", st, "rebondi encore inscrit : sorti")
	var inQueue int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_queue WHERE id = 'q-bnc'`).Scan(&inQueue))
	assert.Zero(t, inQueue, "son envoi en file est retiré")
	var tag string
	require.NoError(t, db.QueryRow(`SELECT custom_string_5 FROM contacts WHERE email = 'a@orange.fr'`).Scan(&tag))
	assert.Equal(t, "orange", tag, "classe reprise du domaine certain")

	// Ce qui dépend d'un jugement n'est pas touché.
	require.NoError(t, db.QueryRow(`SELECT status FROM contact_automations WHERE id = 'ca-rep'`).Scan(&st))
	assert.Equal(t, "active", st, "a répondu : la classification de la réponse reste à la main")
	require.NoError(t, db.QueryRow(`SELECT status FROM contact_automations WHERE id = 'ca-exc'`).Scan(&st))
	assert.Equal(t, "active", st, "liste d'exclusion repérée à son nom : à la main")
	var inQueueDup int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_queue WHERE id = 'q-dup'`).Scan(&inQueueDup))
	assert.Equal(t, 1, inQueueDup, "envoi déjà reçu : à la main")

	// Rejeu : plus aucun écart réparable ; les jugements restent ouverts.
	rep, err := itEngine(t, db).Run(ctx, nil)
	require.NoError(t, err)
	assert.NotNil(t, findingByRef(rep.Findings, "replied_enrolled:seq"))
	assert.NotNil(t, findingByRef(rep.Findings, "excluded_enrolled:seq"))
	assert.Nil(t, findingByRef(rep.Findings, "terminal_enrolled:seq"))
	assert.Nil(t, findingByRef(rep.Findings, "classe:freemail_fr->orange"))
}

// Un écart réparé auto qui revient après un résidu (le rejeu le montrait encore) n'est pas refait
// pendant la fenêtre de garde : il reste ouvert, à la main.
func TestIntegration_AutoRepairDoesNotLoopOnAResidual(t *testing.T) {
	db := itDB(t)
	itSeed(t, db)
	ctx := context.Background()
	svc := itService(t, db)

	_, err := svc.AutoRepair(ctx, "ws")
	require.NoError(t, err)

	// L'écart clos porte la marque de résidu, et la donnée est redevenue fausse.
	itExec(t, db, `UPDATE veridian_reconcile_finding SET resolution = resolution || '{"residual": true}'::jsonb
		WHERE subject_ref = 'classe:freemail_fr->orange'`)
	itExec(t, db, `UPDATE contacts SET custom_string_5 = 'freemail_fr' WHERE email = 'a@orange.fr'`)

	res, err := svc.AutoRepair(ctx, "ws")
	require.NoError(t, err)
	assert.Equal(t, 1, res.Skipped, "le résidu n'est pas réparé une seconde fois")

	var tag string
	require.NoError(t, db.QueryRow(`SELECT custom_string_5 FROM contacts WHERE email = 'a@orange.fr'`).Scan(&tag))
	assert.Equal(t, "freemail_fr", tag, "aucune réparation auto sur ce résidu")
	f := findingByRef(itFindings(t, db, false), "classe:freemail_fr->orange")
	require.NotNil(t, f, "le résidu reste ouvert, à la main")
	assert.NotNil(t, f.ProposedAction, "il garde son action : un clic suffit")
}

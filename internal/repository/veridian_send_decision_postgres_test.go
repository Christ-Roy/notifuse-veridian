package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/journaldecisions"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testDecision(id string, at time.Time, email, outcome, reason string) *domain.VeridianSendDecision {
	return &domain.VeridianSendDecision{
		ID: id, At: at, EntryID: "e-" + id, MessageID: "m-" + id, ContactEmail: email,
		AutomationID: "autoA", NodeID: "j0a", Outcome: outcome, Reason: reason, ProfileID: "nord",
		Trace: &domain.VeridianSendTrace{
			Class: "google", Level: "full",
			Candidates: []domain.VeridianCandidateTrace{{
				Profile: "nord", Outcome: "blocked",
				Gates: []domain.VeridianGateRecord{{Gate: "window", Verdict: "block", Value: "sam 12:03", Limit: "lun-ven 08:00-19:00", DelayS: 165600}},
			}},
			Decision: domain.VeridianTraceDecision{Outcome: outcome, Reason: reason},
		},
	}
}

func TestVeridianSendDecisionRepository_RoundTripFiltersAndCursor(t *testing.T) {
	db := lot1TestDB(t)
	repo := NewVeridianSendDecisionRepositoryWithDB(db)
	ctx := context.Background()
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)

	for i := 0; i < 5; i++ {
		d := testDecision(fmt.Sprintf("d%d", i), base.Add(time.Duration(i)*time.Minute), "lead@x.fr", "deferred", "window_closed")
		require.NoError(t, repo.Insert(ctx, "ws", d))
	}
	other := testDecision("z", base.Add(10*time.Minute), "other@x.fr", "sent", "")
	other.AutomationID, other.NodeID = "autoB", "j4"
	require.NoError(t, repo.Insert(ctx, "ws", other))

	list, next, err := repo.List(ctx, "ws", domain.VeridianSendDecisionFilter{Email: "LEAD@x.fr ", Limit: 2, WithTrace: true})
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "d4", list[0].ID, "le plus recent d'abord")
	require.NotNil(t, list[0].Trace)
	assert.Equal(t, "block", list[0].Trace.Candidates[0].Gates[0].Verdict)
	assert.Equal(t, "sam 12:03", list[0].Trace.Candidates[0].Gates[0].Value)
	require.NotEmpty(t, next)

	page2, next2, err := repo.List(ctx, "ws", domain.VeridianSendDecisionFilter{Email: "lead@x.fr", Limit: 2, Cursor: next})
	require.NoError(t, err)
	require.Len(t, page2, 2)
	assert.Equal(t, "d2", page2[0].ID)
	assert.Nil(t, page2[0].Trace, "la trace n'est lue que sur demande")
	page3, next3, err := repo.List(ctx, "ws", domain.VeridianSendDecisionFilter{Email: "lead@x.fr", Limit: 2, Cursor: next2})
	require.NoError(t, err)
	assert.Len(t, page3, 1)
	assert.Empty(t, next3, "fin de liste")

	for name, f := range map[string]domain.VeridianSendDecisionFilter{
		"outcome": {Outcome: "sent"}, "node": {NodeID: "j4"}, "automation": {AutomationID: "autoB"},
		"entry": {EntryID: "e-z"},
	} {
		got, _, err := repo.List(ctx, "ws", f)
		require.NoError(t, err, name)
		require.Len(t, got, 1, name)
		assert.Equal(t, "z", got[0].ID, name)
	}
	byReason, _, err := repo.List(ctx, "ws", domain.VeridianSendDecisionFilter{Reason: "window_closed"})
	require.NoError(t, err)
	assert.Len(t, byReason, 5)
	since := base.Add(150 * time.Second)
	recent, _, err := repo.List(ctx, "ws", domain.VeridianSendDecisionFilter{Since: &since, Email: "lead@x.fr"})
	require.NoError(t, err)
	assert.Len(t, recent, 2, "d3 et d4 seulement")

	_, _, err = repo.List(ctx, "ws", domain.VeridianSendDecisionFilter{Cursor: "%%%"})
	assert.Error(t, err)
}

// Conservation par semaine (25/12/2026) : la passe retire d'un coup la semaine échue, garde la récente, et ne tourne
// qu'une fois par période et par workspace.
func TestVeridianSendDecisionRepository_MaintainDropsExpiredWeeksOncePerPeriod(t *testing.T) {
	db := lot1TestDB(t)
	clock := time.Now().UTC()
	r := &veridianSendDecisionRepository{db: db, now: func() time.Time { return clock }}
	ctx := context.Background()
	old := clock.Add(-45 * 24 * time.Hour)
	require.NoError(t, journaldecisions.Ensure(ctx, db, old, 1))
	require.NoError(t, r.Insert(ctx, "ws", testDecision("old45", old, "a@x.fr", "deferred", "capacity")))
	require.NoError(t, r.Insert(ctx, "ws", testDecision("fresh", clock, "a@x.fr", "sent", "")))

	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM veridian_send_journal WHERE id='old45'`).Scan(&n))
	assert.Equal(t, 0, n, "la semaine de 45 jours est retirée à la première écriture")
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM pg_class WHERE relname = $1`, journaldecisions.PartitionName(journaldecisions.WeekStart(old))).Scan(&n))
	assert.Equal(t, 0, n, "la partition elle-même est partie (la place revient au disque)")
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM veridian_send_journal WHERE id='fresh'`).Scan(&n))
	assert.Equal(t, 1, n)

	// Une semaine échue recréée tout de suite après : la passe ne revient qu'après 6 h.
	require.NoError(t, journaldecisions.Ensure(ctx, db, old, 1))
	require.NoError(t, r.Insert(ctx, "ws", testDecision("old45b", old, "a@x.fr", "deferred", "capacity")))
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM veridian_send_journal WHERE id='old45b'`).Scan(&n))
	assert.Equal(t, 1, n, "pas de seconde passe dans la même période")
	clock = clock.Add(veridianDecisionMaintainEvery + time.Minute)
	require.NoError(t, r.Insert(ctx, "ws", testDecision("later", clock, "a@x.fr", "sent", "")))
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM veridian_send_journal WHERE id='old45b'`).Scan(&n))
	assert.Equal(t, 0, n, "la période passée, la passe revient")
}

func TestVeridianSendDecisionTrace_NeverCarriesSecrets(t *testing.T) {
	b, err := json.Marshal(testDecision("x", time.Now(), "a@x.fr", "sent", ""))
	require.NoError(t, err)
	for _, forbidden := range []string{"password", "secret", "api_key", "html", "subject", "token"} {
		assert.NotContains(t, strings.ToLower(string(b)), forbidden)
	}
}

func TestVeridianSendDecisionCursor_RoundTripAndRejectsGarbage(t *testing.T) {
	at := time.Date(2026, 10, 10, 12, 0, 0, 123456000, time.UTC)
	c := encodeDecisionCursor(at, "id-1")
	gotAt, gotID, err := decodeDecisionCursor(c)
	require.NoError(t, err)
	assert.True(t, at.Equal(gotAt))
	assert.Equal(t, "id-1", gotID)
	for _, bad := range []string{"", "%%%", "YWJj"} {
		_, _, err := decodeDecisionCursor(bad)
		assert.Error(t, err, bad)
	}
}

func TestVeridianSendDecisionRepository_InsertSQLUsesNullsForEmptyFields(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectExec(`INSERT INTO veridian_send_journal`).
		WithArgs("d1", sqlmock.AnyArg(), nil, nil, "a@x.fr", nil, nil, "sent", nil, nil, nil, nil, false, nil).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.MatchExpectationsInOrder(true)
	err = (&veridianSendDecisionRepository{db: db, maintained: map[string]time.Time{"ws": time.Now()}}).Insert(context.Background(), "ws",
		&domain.VeridianSendDecision{ID: "d1", At: time.Now(), ContactEmail: "a@x.fr", Outcome: "sent"})
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestNewVeridianSendDecisionRepository_Constructor(t *testing.T) {
	assert.NotNil(t, NewVeridianSendDecisionRepository(nil))
}

// Base partagée (fiche 119) : retirer une semaine du journal la retirerait à TOUS les espaces. La passe d'un espace n'y touche donc jamais ;
// placement illisible, elle s'abstient aussi.
func TestVeridianSendDecisionRepository_MaintainNeverTouchesSharedPartitions(t *testing.T) {
	db := lot1TestDB(t)
	clock := time.Now().UTC()
	old := clock.Add(-45 * 24 * time.Hour)
	ctx := context.Background()
	require.NoError(t, journaldecisions.Ensure(ctx, db, old, 1))
	partition := journaldecisions.PartitionName(journaldecisions.WeekStart(old))
	reste := func() (n int) {
		require.NoError(t, db.QueryRow(`SELECT count(*) FROM pg_class WHERE relname = $1`, partition).Scan(&n))
		return n
	}
	for nom, p := range map[string]placement{"partagé": {shared: true}, "illisible": {err: errors.New("panne")}} {
		(&veridianSendDecisionRepository{workspaceRepo: p, now: func() time.Time { return clock }}).maintain(ctx, "ws", db)
		assert.Equal(t, 1, reste(), nom)
	}
	(&veridianSendDecisionRepository{workspaceRepo: placement{}, now: func() time.Time { return clock }}).maintain(ctx, "ws", db)
	assert.Equal(t, 0, reste(), "base dédiée : la passe retire la semaine échue, comme avant")
}

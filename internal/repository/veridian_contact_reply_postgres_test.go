package repository

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupContactReplyTest(t *testing.T) (*mocks.MockWorkspaceRepository, *veridianContactReplyRepository, sqlmock.Sqlmock, *sql.DB, func()) {
	ctrl := gomock.NewController(t)
	mockWorkspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)

	repo := NewVeridianContactReplyRepository(mockWorkspaceRepo)

	cleanup := func() {
		_ = db.Close()
		ctrl.Finish()
	}
	return mockWorkspaceRepo, repo.(*veridianContactReplyRepository), mock, db, cleanup
}

func TestNewVeridianContactReplyRepository_Constructor(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	repo := NewVeridianContactReplyRepository(mocks.NewMockWorkspaceRepository(ctrl))
	require.NotNil(t, repo)
	var _ domain.VeridianContactReplyRepository = repo
}

func TestVeridianContactReplyRepository_MarkReplied(t *testing.T) {
	ctx := context.Background()
	const ws = "ws1"
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)

	t.Run("insert with matched message id, email lowercased", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()

		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		mock.ExpectExec(`(?s)INSERT INTO veridian_contact_reply .*ON CONFLICT ON CONSTRAINT veridian_contact_reply_pkey`).
			WithArgs("prospect@acme.fr", now, "message_id", sql.NullString{String: "msg-1", Valid: true}, "human").
			WillReturnResult(sqlmock.NewResult(1, 1))

		err := repo.MarkReplied(ctx, ws, &domain.VeridianContactReply{
			ContactEmail:     "Prospect@Acme.FR",
			RepliedAt:        now,
			MatchType:        domain.VeridianReplyMatchMessageID,
			MatchedMessageID: "msg-1",
		})
		require.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fallback match: matched_message_id NULL", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()

		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		mock.ExpectExec(`(?s)INSERT INTO veridian_contact_reply .*ON CONFLICT ON CONSTRAINT veridian_contact_reply_pkey`).
			WithArgs("a@b.io", now, "sender_fallback", sql.NullString{}, "human").
			WillReturnResult(sqlmock.NewResult(1, 1))

		err := repo.MarkReplied(ctx, ws, &domain.VeridianContactReply{
			ContactEmail: "a@b.io",
			RepliedAt:    now,
			MatchType:    domain.VeridianReplyMatchSenderFallback,
		})
		require.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("idempotent: ON CONFLICT DO NOTHING (0 rows affected) is not an error", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()

		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		mock.ExpectExec(`(?s)INSERT INTO veridian_contact_reply .*ON CONFLICT ON CONSTRAINT veridian_contact_reply_pkey`).
			WithArgs("a@b.io", now, "message_id", sql.NullString{String: "x", Valid: true}, "human").
			WillReturnResult(sqlmock.NewResult(0, 0))

		err := repo.MarkReplied(ctx, ws, &domain.VeridianContactReply{
			ContactEmail:     "a@b.io",
			RepliedAt:        now,
			MatchType:        domain.VeridianReplyMatchMessageID,
			MatchedMessageID: "x",
		})
		require.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("auto reply stored with its type, promotion clause present", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()

		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		// Le conflit n'ecrase la ligne existante que pour PROMOUVOIR auto/challenge en human.
		mock.ExpectExec(`ON CONFLICT ON CONSTRAINT veridian_contact_reply_pkey DO UPDATE SET .* WHERE veridian_contact_reply\.reply_type <> 'human' AND EXCLUDED\.reply_type = 'human'`).
			WithArgs("a@b.io", now, "message_id", sql.NullString{String: "x", Valid: true}, "auto").
			WillReturnResult(sqlmock.NewResult(1, 1))

		err := repo.MarkReplied(ctx, ws, &domain.VeridianContactReply{
			ContactEmail:     "a@b.io",
			RepliedAt:        now,
			MatchType:        domain.VeridianReplyMatchMessageID,
			MatchedMessageID: "x",
			ReplyType:        domain.VeridianReplyTypeAuto,
		})
		require.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("nil reply rejected without query", func(t *testing.T) {
		_, repo, _, _, cleanup := setupContactReplyTest(t)
		defer cleanup()
		err := repo.MarkReplied(ctx, ws, nil)
		require.Error(t, err)
	})

	t.Run("empty email rejected without query", func(t *testing.T) {
		_, repo, _, _, cleanup := setupContactReplyTest(t)
		defer cleanup()
		err := repo.MarkReplied(ctx, ws, &domain.VeridianContactReply{ContactEmail: "   "})
		require.Error(t, err)
	})

	t.Run("connection error surfaced", func(t *testing.T) {
		wsRepo, repo, _, _, cleanup := setupContactReplyTest(t)
		defer cleanup()
		wsRepo.EXPECT().GetConnection(ctx, ws).Return(nil, errors.New("boom"))
		err := repo.MarkReplied(ctx, ws, &domain.VeridianContactReply{
			ContactEmail: "a@b.io", RepliedAt: now, MatchType: domain.VeridianReplyMatchMessageID,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "workspace connection")
	})
}

func TestVeridianContactReplyRepository_HasReplied(t *testing.T) {
	ctx := context.Background()
	const ws = "ws1"

	t.Run("exists true (email lowercased)", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()

		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		// Seule une reponse HUMAINE compte : un auto-repondeur ne sort pas de sequence.
		mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM veridian_contact_reply WHERE contact_email = \$1 AND reply_type = 'human'\)`).
			WithArgs("prospect@acme.fr").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

		ok, err := repo.HasReplied(ctx, ws, "Prospect@ACME.fr")
		require.NoError(t, err)
		assert.True(t, ok)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("exists false", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()

		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		mock.ExpectQuery(`SELECT EXISTS`).
			WithArgs("a@b.io").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

		ok, err := repo.HasReplied(ctx, ws, "a@b.io")
		require.NoError(t, err)
		assert.False(t, ok)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty email short-circuits to false without query", func(t *testing.T) {
		_, repo, _, _, cleanup := setupContactReplyTest(t)
		defer cleanup()
		ok, err := repo.HasReplied(ctx, ws, "   ")
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("query error surfaced", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()
		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		mock.ExpectQuery(`SELECT EXISTS`).
			WithArgs("a@b.io").
			WillReturnError(errors.New("db down"))
		ok, err := repo.HasReplied(ctx, ws, "a@b.io")
		require.Error(t, err)
		assert.False(t, ok)
	})
}

// Le prédicat d'arrêt : ce qu'il rend décide si un mail part. Une base muette rend « bloqué » ET l'erreur. Les règles elles-mêmes
// (levée, opposition, réponse plus récente) se jouent sur une vraie base : internal/veridian/sharedspace/boot.
func TestVeridianContactReplyRepository_Bloque(t *testing.T) {
	ctx := context.Background()
	const ws = "ws1"

	for _, attendu := range []bool{true, false} {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		mock.ExpectQuery(regexp.QuoteMeta(RequeteBloque())).WithArgs("prospect@acme.fr").
			WillReturnRows(sqlmock.NewRows([]string{"bloque"}).AddRow(attendu))
		ok, err := repo.Bloque(ctx, ws, " Prospect@ACME.fr ")
		require.NoError(t, err)
		assert.Equal(t, attendu, ok)
		assert.NoError(t, mock.ExpectationsWereMet())
		cleanup()
	}

	t.Run("requête en échec : bloqué, et l'erreur remonte", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()
		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		mock.ExpectQuery(`SELECT`).WillReturnError(errors.New("db down"))
		ok, err := repo.Bloque(ctx, ws, "a@b.io")
		require.Error(t, err)
		assert.True(t, ok, "une base muette ne laisse jamais partir un mail")
	})

	t.Run("espace injoignable : bloqué, et l'erreur remonte", func(t *testing.T) {
		wsRepo, repo, _, _, cleanup := setupContactReplyTest(t)
		defer cleanup()
		wsRepo.EXPECT().GetConnection(ctx, ws).Return(nil, errors.New("injoignable"))
		ok, err := repo.Bloque(ctx, ws, "a@b.io")
		require.Error(t, err)
		assert.True(t, ok)
	})
}

// Une opposition passe avant toute levée : elle est la première branche du prédicat, et le seul paramètre est l'adresse.
func TestRequeteBloque_LOppositionPasseAvantLaLevee(t *testing.T) {
	q := RequeteBloque()
	opposition, levee := strings.Index(q, "veridian_contact_opposition"), strings.Index(q, "veridian_contact_levee")
	require.Positive(t, opposition)
	require.Positive(t, levee)
	assert.Less(t, opposition, levee, "une levée ne doit jamais l'emporter sur « ne m'écrivez plus »")
	assert.Contains(t, q, "o.annulee_at IS NULL", "une opposition annulée ne bloque plus")
	assert.NotContains(t, q, "$2")
}

func TestVeridianContactReplyRepository_CountRepliedSince(t *testing.T) {
	ctx := context.Background()
	const ws = "ws1"
	since := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, 6, 16, 0, 0, 0, 0, time.UTC)

	t.Run("both bounds -> COUNT with two predicates", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()

		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM veridian_contact_reply WHERE replied_at >= \$1 AND replied_at < \$2`).
			WithArgs(since, until).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(7))

		n, err := repo.CountRepliedSince(ctx, ws, since, until)
		require.NoError(t, err)
		assert.Equal(t, 7, n)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("human only -> reply_type predicate added", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()

		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM veridian_contact_reply WHERE reply_type = \$1 AND replied_at >= \$2 AND replied_at < \$3`).
			WithArgs("human", since, until).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(5))

		n, err := repo.CountHumanRepliedSince(ctx, ws, since, until)
		require.NoError(t, err)
		assert.Equal(t, 5, n)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no bounds -> COUNT over all history (no WHERE)", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()

		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM veridian_contact_reply$`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(42))

		n, err := repo.CountRepliedSince(ctx, ws, time.Time{}, time.Time{})
		require.NoError(t, err)
		assert.Equal(t, 42, n)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("only since -> single lower bound predicate", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()

		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM veridian_contact_reply WHERE replied_at >= \$1$`).
			WithArgs(since).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))

		n, err := repo.CountRepliedSince(ctx, ws, since, time.Time{})
		require.NoError(t, err)
		assert.Equal(t, 3, n)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("connection error surfaced", func(t *testing.T) {
		wsRepo, repo, _, _, cleanup := setupContactReplyTest(t)
		defer cleanup()
		wsRepo.EXPECT().GetConnection(ctx, ws).Return(nil, errors.New("no conn"))
		n, err := repo.CountRepliedSince(ctx, ws, since, until)
		require.Error(t, err)
		assert.Equal(t, 0, n)
	})

	t.Run("query error surfaced", func(t *testing.T) {
		wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
		defer cleanup()
		wsRepo.EXPECT().GetConnection(ctx, ws).Return(db, nil)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM veridian_contact_reply`).
			WithArgs(since, until).
			WillReturnError(errors.New("db down"))
		n, err := repo.CountRepliedSince(ctx, ws, since, until)
		require.Error(t, err)
		assert.Equal(t, 0, n)
	})
}

func TestVeridianContactReplyRepository_CountHumanRepliedSince(t *testing.T) {
	ctx := context.Background()
	wsRepo, repo, mock, db, cleanup := setupContactReplyTest(t)
	defer cleanup()

	wsRepo.EXPECT().GetConnection(ctx, "ws1").Return(db, nil)
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM veridian_contact_reply WHERE reply_type = \$1$`).
		WithArgs("human").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(5))

	n, err := repo.CountHumanRepliedSince(ctx, "ws1", time.Time{}, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, 5, n)
}

// Fiche 136 : un refus gardé après l'effacement passe avant la levée, et aucune comparaison de l'adresse ne passe par lower(), qui priverait la
// base partagée de ses index.
func TestRequeteBloque_RefusGardeEtIndex(t *testing.T) {
	q := RequeteBloque()
	assert.Less(t, strings.Index(q, "veridian_refus"), strings.Index(q, "veridian_contact_levee"))
	assert.Contains(t, q, "m.from_addr = $1")
	assert.NotContains(t, q, "lower(m.")
}

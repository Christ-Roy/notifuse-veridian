package seqcap

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

type oneDB struct{ db *sql.DB }

func (o oneDB) GetConnection(context.Context, string) (*sql.DB, error) { return o.db, nil }

type planFixe struct {
	plan string
	err  error
}

func (p *planFixe) Get(context.Context, string) (*domain.VeridianPlan, error) {
	if p.err != nil {
		return nil, p.err
	}
	return &domain.VeridianPlan{Plan: p.plan}, nil
}

func workspaceDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := testpg.DSN(t, "VERIDIAN_SEQCAP_TEST_DSN")
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	name := fmt.Sprintf("seqcap_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + pq.QuoteIdentifier(name))
	require.NoError(t, err)
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	u.Path = "/" + name
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	db.SetMaxOpenConns(10)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE " + pq.QuoteIdentifier(name) + " WITH (FORCE)")
		_ = admin.Close()
	})
	require.NoError(t, database.InitializeWorkspaceDatabase(db))
	_, err = veridianmig.Default.ApplyWorkspace(context.Background(), db, "ws")
	require.NoError(t, err)
	for _, id := range []string{"seq", "autre"} {
		_, err = db.Exec(`INSERT INTO automations (id, workspace_id, name, trigger_config) VALUES ($1, 'ws', $1, '{}')`, id)
		require.NoError(t, err)
	}
	return db
}

func envoi(t *testing.T, db *sql.DB, id, seq string, at time.Time, echec bool) {
	t.Helper()
	var failed interface{}
	if echec {
		failed = at
	}
	_, err := db.Exec(`INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, automation_id, sent_at, failed_at)
		VALUES ($1, $2, 't', 1, 'email', '{}', $3, $4, $5)`, id, id+"@x.fr", seq, at, failed)
	require.NoError(t, err)
}

var jour = domain.VeridianDayAt(time.Date(2026, 12, 28, 11, 0, 0, 0, time.UTC), time.UTC)

// Trente veut dire trente : 40 envois simultanés, 4 déjà partis aujourd'hui, 26 places et pas une de plus.
func TestReserve_ConcurrentNeverExceedsCap(t *testing.T) {
	db, ctx := workspaceDB(t), context.Background()
	s := &Store{WS: oneDB{db}, Plans: &planFixe{plan: "free"}}
	require.NoError(t, s.Set(ctx, "ws", "seq", 30, "hub"))
	for i := 0; i < 4; i++ {
		envoi(t, db, fmt.Sprintf("deja%d", i), "seq", jour.Start.Add(time.Hour), false)
	}
	envoi(t, db, "hier", "seq", jour.Start.Add(-time.Minute), false)
	envoi(t, db, "echec", "seq", jour.Start.Add(time.Hour), true)
	envoi(t, db, "ailleurs", "autre", jour.Start.Add(time.Hour), false)

	var pris atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, err := s.Reserve(ctx, "ws", "seq", fmt.Sprintf("m%d", i), jour)
			assert.NoError(t, err)
			assert.True(t, r.Applies)
			if r.Reserved {
				pris.Add(1)
			}
		}(i)
	}
	wg.Wait()
	assert.EqualValues(t, 26, pris.Load(), "4 déjà partis + 26 = 30 ; hier, l'échec et l'autre séquence ne comptent pas")
	today, err := s.Today(ctx, "ws", "seq", jour)
	require.NoError(t, err)
	assert.Equal(t, 30, today.Used)

	demain := domain.VeridianDayAt(jour.End.Add(time.Hour), time.UTC)
	r, err := s.Reserve(ctx, "ws", "seq", "m0", demain)
	require.NoError(t, err)
	assert.True(t, r.Reserved, "le surplus part le lendemain, même pour un message qui avait déjà pris une place la veille")
	assert.Equal(t, 1, r.Used)
}

func TestReserve_SameMessageTakesOnePlace(t *testing.T) {
	db, ctx := workspaceDB(t), context.Background()
	s := &Store{WS: oneDB{db}, Plans: &planFixe{plan: "free"}}
	require.NoError(t, s.Set(ctx, "ws", "seq", 1, "hub"))
	for i := 0; i < 2; i++ {
		r, err := s.Reserve(ctx, "ws", "seq", "m", jour)
		require.NoError(t, err)
		assert.True(t, r.Reserved)
		assert.Equal(t, i == 1, r.AlreadyReserved)
		assert.Equal(t, 1, r.Used)
	}
	r, err := s.Reserve(ctx, "ws", "seq", "n", jour)
	require.NoError(t, err)
	assert.True(t, r.Applies)
	assert.False(t, r.Reserved)
}

// Seule une séquence qui porte le réglage, dans un espace gratuit, est freinée.
func TestStore_AppliesOnlyToFreeSequenceWithSetting(t *testing.T) {
	db, ctx := workspaceDB(t), context.Background()
	plan := &planFixe{plan: "free"}
	s := &Store{WS: oneDB{db}, Plans: plan}
	require.NoError(t, s.Set(ctx, "ws", "seq", 1, "hub"))
	applique := func(seq string) bool {
		t.Helper()
		a, err := s.Today(ctx, "ws", seq, jour)
		require.NoError(t, err)
		b, err := s.Reserve(ctx, "ws", seq, "m-"+seq+plan.plan, jour)
		require.NoError(t, err)
		require.Equal(t, a.Applies, b.Applies)
		return a.Applies
	}
	assert.True(t, applique("seq"))
	assert.False(t, applique("autre"), "séquence sans réglage")
	for _, p := range []string{"pro", "business", "enterprise", "provisionne_max", ""} {
		plan.plan = p
		assert.False(t, applique("seq"), "plan %q", p)
	}
	plan.err = sql.ErrNoRows
	assert.False(t, applique("seq"), "plan inconnu")
	plan.err = fmt.Errorf("base système coupée")
	_, err := s.Reserve(ctx, "ws", "seq", "z", jour)
	assert.Error(t, err)

	plan.err, plan.plan = nil, "free"
	got, err := s.Get(ctx, "ws", "seq")
	require.NoError(t, err)
	assert.True(t, got.Applies)
	assert.Equal(t, 1, *got.DailyCap)
	require.NoError(t, s.Set(ctx, "ws", "seq", 0, "hub"))
	assert.False(t, applique("seq"), "réglage retiré")
	assert.ErrorIs(t, s.Set(ctx, "ws", "absente", 30, "hub"), ErrNotFound)
	_, err = s.Get(ctx, "ws", "absente")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestDue_CountsCompaniesOnce(t *testing.T) {
	db, ctx := workspaceDB(t), context.Background()
	s := &Store{WS: oneDB{db}, Plans: &planFixe{plan: "free"}}
	n := 0
	recu := func(contact, label, seq string) {
		t.Helper()
		n++
		var l, at interface{}
		if label != "" {
			l, at = label, time.Now()
		}
		_, err := db.Exec(`INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, occurred_at, link, interest_label, interest_at)
			VALUES ($1, 'in', 'reply_human', 't', $2, NOW(), jsonb_build_object('automation_id', $3::text), $4, $5)`, fmt.Sprintf("r%d", n), contact, seq, l, at)
		require.NoError(t, err)
	}
	recu("a@x.fr", "rdv", "seq")
	due, err := s.Due(ctx, "ws")
	require.NoError(t, err)
	assert.Empty(t, due, "séquence sans réglage : jamais annoncée")

	require.NoError(t, s.Set(ctx, "ws", "seq", 30, "hub"))
	recu("A@x.fr", "devis", "seq")
	recu("collegue@x.fr", "achat", "seq")
	recu("b@y.fr", "achat", "seq")
	recu("c@x.fr", "info", "seq")
	recu("d@x.fr", "pas_interesse", "seq")
	recu("e@x.fr", "", "seq")
	recu("f@x.fr", "achat", "autre")
	due, err = s.Due(ctx, "ws")
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, "seq", due[0].AutomationID)
	assert.Equal(t, 2, due[0].Compte, "a (deux réponses) et son collègue font une entreprise, b une autre")
	assert.False(t, due[0].At.IsZero())

	require.NoError(t, s.Accepted(ctx, "ws", "seq", 2))
	require.NoError(t, s.Accepted(ctx, "ws", "seq", 1))
	require.NoError(t, s.Set(ctx, "ws", "seq", 40, "hub"))
	due, err = s.Due(ctx, "ws")
	require.NoError(t, err)
	assert.Empty(t, due, "accepté : ni un retard ni un changement de plafond ne le fait repartir")
	recu("g@z.fr", "rdv", "seq")
	due, err = s.Due(ctx, "ws")
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, 3, due[0].Compte)
	require.NoError(t, s.Accepted(ctx, "ws", "seq", 3))

	// Le SIREN de la fiche passe avant le domaine : même domaine, autre entreprise. Et c'est la fiche CONTACTÉE qui compte, même si la réponse
	// vient d'une autre adresse.
	_, err = db.Exec(`INSERT INTO contacts (email, custom_json_1) VALUES ('h@x.fr', '{"siren":"123456789"}'), ('a@x.fr', '{"siren":"987654321"}')`)
	require.NoError(t, err)
	recu("h@x.fr", "rdv", "seq")
	envoi(t, db, "vers-h", "seq", jour.Start.Add(time.Hour), false)
	_, err = db.Exec(`UPDATE message_history SET contact_email = 'h@x.fr' WHERE id = 'vers-h'`)
	require.NoError(t, err)
	recu("perso@gmail.com", "rdv", "seq")
	_, err = db.Exec(`UPDATE veridian_mail_message SET link = link || '{"sent_message_id":"vers-h"}' WHERE contact_email = 'perso@gmail.com'`)
	require.NoError(t, err)
	due, err = s.Due(ctx, "ws")
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, 4, due[0].Compte, "x.fr porte deux SIREN ; la réponse depuis gmail est celle de h")

	// Deux séquences : chacune son compte, et celle qui n'a rien de neuf se tait.
	require.NoError(t, s.Accepted(ctx, "ws", "seq", 4))
	require.NoError(t, s.Set(ctx, "ws", "autre", 30, "hub"))
	due, err = s.Due(ctx, "ws")
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, "autre", due[0].AutomationID)
	assert.Equal(t, 1, due[0].Compte)
}

// Fin d'abonnement : le plafond revient seul, et les envois faits le jour même en payant comptent.
func TestReserve_BackToFreeCountsWhatLeftWhilePaid(t *testing.T) {
	db, ctx := workspaceDB(t), context.Background()
	plan := &planFixe{plan: "free"}
	s := &Store{WS: oneDB{db}, Plans: plan}
	require.NoError(t, s.Set(ctx, "ws", "seq", 5, "hub"))
	r, err := s.Reserve(ctx, "ws", "seq", "m0", jour)
	require.NoError(t, err)
	require.True(t, r.Reserved)

	plan.plan = "pro"
	for i := 0; i < 8; i++ {
		envoi(t, db, fmt.Sprintf("payant%d", i), "seq", jour.Start.Add(2*time.Hour), false)
	}
	r, err = s.Reserve(ctx, "ws", "seq", "m1", jour)
	require.NoError(t, err)
	require.False(t, r.Applies)

	plan.plan = "free"
	r, err = s.Reserve(ctx, "ws", "seq", "m2", jour)
	require.NoError(t, err)
	assert.True(t, r.Applies)
	assert.False(t, r.Reserved)
	assert.Equal(t, 8, r.Used)
}

type espaces struct {
	domain.WorkspaceRepository
	oneDB
}

func (e espaces) GetConnection(ctx context.Context, ws string) (*sql.DB, error) {
	return e.oneDB.GetConnection(ctx, ws)
}

// La place est rendue par le code commun de la file : même table, même sorte, sinon une séquence perdrait une place à chaque refus.
func TestReserve_GivenBackByQueueRelease(t *testing.T) {
	db, ctx := workspaceDB(t), context.Background()
	s := &Store{WS: oneDB{db}, Plans: &planFixe{plan: "free"}}
	require.NoError(t, s.Set(ctx, "ws", "seq", 1, "hub"))
	r, err := s.Reserve(ctx, "ws", "seq", "m1", jour)
	require.NoError(t, err)
	require.True(t, r.Reserved)
	repo := repository.NewMessageHistoryRepository(espaces{oneDB: oneDB{db}})
	require.NoError(t, repo.ReleaseDailyQuota(ctx, "ws", "m1", domain.VeridianDailyQuotaKindSequence))
	r, err = s.Reserve(ctx, "ws", "seq", "m2", jour)
	require.NoError(t, err)
	assert.True(t, r.Reserved, "la place rendue sert à un autre mail")
}

package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeVerification struct {
	applies bool
	d       VeridianVerificationDecision
	err     error
	asked   []string
}

func (f *fakeVerification) Applies(string) bool { return f.applies }

func (f *fakeVerification) Admit(_ context.Context, email string) (VeridianVerificationDecision, error) {
	f.asked = append(f.asked, email)
	return f.d, f.err
}

func vgEntry(src domain.EmailQueueSourceType) *domain.EmailQueueEntry {
	return &domain.EmailQueueEntry{
		ID: "q-1", SourceType: src, SourceID: "blogsanimauxj0",
		ContactEmail: " contact@blog-essai.example ", MessageID: "ws-1_j0", IntegrationID: "int-1",
	}
}

func vgDelivered() *domain.MessageHistory {
	sent := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	return &domain.MessageHistory{ID: "ws-1_old", Channel: "email", SentAt: &sent}
}

// Premier contact commercial sans verdict admis : l'entrée RESTE en file (report, raison stable dans le journal), jamais
// un envoi. Source en panne : report court, raison verification_unavailable. Verdict admis : la porte laisse passer.
func TestSetVeridianVerificationChecker_FirstContactWithoutVerdictStaysQueued(t *testing.T) {
	ws := &domain.Workspace{ID: "ws-1"}
	cases := []struct {
		name       string
		d          VeridianVerificationDecision
		err        error
		history    []*domain.MessageHistory
		historyErr error
		wantSend   bool
		wantReason string
		wantDelay  time.Duration
	}{
		{name: "aucun verdict : reste en file", d: VeridianVerificationDecision{Reason: domain.VeridianReasonVerificationMissing, Detail: "aucun verdict"},
			wantReason: domain.VeridianReasonVerificationMissing, wantDelay: veridianVerificationRetry},
		{name: "verdict périmé : reste en file", d: VeridianVerificationDecision{Reason: domain.VeridianReasonVerificationStale, Detail: "verdict du 01/11"},
			wantReason: domain.VeridianReasonVerificationStale, wantDelay: veridianVerificationRetry},
		{name: "raison inconnue : retombe sur verification_missing", d: VeridianVerificationDecision{Reason: "autre"},
			wantReason: domain.VeridianReasonVerificationMissing, wantDelay: veridianVerificationRetry},
		{name: "source injoignable : reste en file, essai court", err: errors.New("connection refused"),
			wantReason: domain.VeridianReasonVerificationUnavailable, wantDelay: veridianVerificationErrorRetry},
		{name: "historique illisible : reste en file", historyErr: errors.New("db down"),
			wantReason: domain.VeridianReasonVerificationUnavailable, wantDelay: veridianVerificationErrorRetry},
		{name: "verdict admis : part", d: VeridianVerificationDecision{Admitted: true}, wantSend: true},
		{name: "contact déjà servi par l'espace (relance) : part sans lire la source",
			d: VeridianVerificationDecision{Reason: domain.VeridianReasonVerificationMissing}, history: []*domain.MessageHistory{vgDelivered()}, wantSend: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := newFMEnv(t)
			f := &fakeVerification{applies: true, d: c.d, err: c.err}
			SetVeridianVerificationChecker(f)
			t.Cleanup(func() { SetVeridianVerificationChecker(nil) })

			env.history.EXPECT().GetByContact(gomock.Any(), "ws-1", gomock.Any(), " contact@blog-essai.example ", gomock.Any(), 0).
				Return(c.history, len(c.history), c.historyErr)
			var retryAt time.Time
			if !c.wantSend {
				env.queue.EXPECT().SetNextRetry(gomock.Any(), "ws-1", "q-1", gomock.Any()).
					DoAndReturn(func(_ context.Context, _, _ string, at time.Time) error { retryAt = at; return nil })
			}

			before := time.Now()
			got := env.worker.veridianVerificationGate(ws, vgEntry(domain.EmailQueueSourceAutomation))
			assert.Equal(t, c.wantSend, got)
			assert.Empty(t, env.exits, "la porte ne sort jamais un contact de sa séquence")
			if c.wantSend {
				assert.Empty(t, env.journal.rows)
				return
			}
			assert.WithinDuration(t, before.Add(c.wantDelay), retryAt, 5*time.Second)
			require.Len(t, env.journal.rows, 1)
			assert.Equal(t, domain.VeridianOutcomeDeferred, env.journal.rows[0].Outcome)
			assert.Equal(t, c.wantReason, env.journal.rows[0].Reason)
			if c.historyErr == nil && len(c.history) == 0 {
				assert.Equal(t, []string{"contact@blog-essai.example"}, f.asked, "l'adresse normalisée est interrogée")
			}
		})
	}
}

// Hors périmètre : transactionnel, profil transactionnel réservé, espace hors service, rien de branché. La porte se tait
// sans lire ni l'historique ni la source.
func TestVeridianVerificationGate_OutOfScopePasses(t *testing.T) {
	ws := &domain.Workspace{ID: "ws-1", Settings: domain.WorkspaceSettings{TransactionalEmailProviderID: "int-tx"}}
	env := newFMEnv(t)

	assert.True(t, env.worker.veridianVerificationGate(ws, vgEntry(domain.EmailQueueSourceAutomation)), "rien de branché")

	f := &fakeVerification{applies: true, d: VeridianVerificationDecision{Reason: domain.VeridianReasonVerificationMissing}}
	SetVeridianVerificationChecker(f)
	t.Cleanup(func() { SetVeridianVerificationChecker(nil) })

	assert.True(t, env.worker.veridianVerificationGate(ws, vgEntry(domain.EmailQueueSourceMail)), "boîte unifiée (mail écrit à la main)")
	tx := vgEntry(domain.EmailQueueSourceAutomation)
	tx.IntegrationID = "int-tx"
	assert.True(t, env.worker.veridianVerificationGate(ws, tx), "profil transactionnel réservé")
	f.applies = false
	assert.True(t, env.worker.veridianVerificationGate(ws, vgEntry(domain.EmailQueueSourceBroadcast)), "espace hors service")
	assert.Empty(t, f.asked)
}

// Une campagne (broadcast) est un premier contact au même titre qu'une séquence.
func TestVeridianVerificationGate_BroadcastFirstContactStaysQueued(t *testing.T) {
	env := newFMEnv(t)
	SetVeridianVerificationChecker(&fakeVerification{applies: true, d: VeridianVerificationDecision{Reason: domain.VeridianReasonVerificationRefused, Detail: "inexistante"}})
	t.Cleanup(func() { SetVeridianVerificationChecker(nil) })
	env.history.EXPECT().GetByContact(gomock.Any(), "ws-1", gomock.Any(), gomock.Any(), gomock.Any(), 0).Return(nil, 0, nil)
	env.queue.EXPECT().SetNextRetry(gomock.Any(), "ws-1", "q-1", gomock.Any()).Return(nil)
	assert.False(t, env.worker.veridianVerificationGate(&domain.Workspace{ID: "ws-1"}, vgEntry(domain.EmailQueueSourceBroadcast)))
	require.Len(t, env.journal.rows, 1)
	assert.Equal(t, domain.VeridianReasonVerificationRefused, env.journal.rows[0].Reason)
}

func TestVeridianPriorDelivered(t *testing.T) {
	sent := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	ok := func(mut func(m *domain.MessageHistory)) []*domain.MessageHistory {
		m := &domain.MessageHistory{ID: "old", Channel: "email", SentAt: &sent}
		if mut != nil {
			mut(m)
		}
		return []*domain.MessageHistory{m}
	}
	assert.True(t, veridianPriorDelivered(ok(nil), "cur"))
	assert.True(t, veridianPriorDelivered(ok(func(m *domain.MessageHistory) { m.BounceType = domain.VeridianBounceTypeSoft; m.BouncedAt = &sent }), "cur"), "rebond mou = reçu")
	assert.False(t, veridianPriorDelivered(nil, "cur"))
	assert.False(t, veridianPriorDelivered(ok(func(m *domain.MessageHistory) { m.ID = "cur" }), "cur"), "l'entrée courante ne compte pas")
	assert.False(t, veridianPriorDelivered(ok(func(m *domain.MessageHistory) { m.SentAt = nil }), "cur"), "jamais parti")
	assert.False(t, veridianPriorDelivered(ok(func(m *domain.MessageHistory) { m.FailedAt = &sent }), "cur"), "échec d'envoi")
	assert.False(t, veridianPriorDelivered(ok(func(m *domain.MessageHistory) { m.BounceType = domain.VeridianBounceTypeHard }), "cur"), "rebond dur")
	assert.False(t, veridianPriorDelivered(ok(func(m *domain.MessageHistory) { m.BounceType = domain.VeridianBounceTypePolicy }), "cur"), "refus de politique")
	assert.False(t, veridianPriorDelivered(ok(func(m *domain.MessageHistory) { m.BouncedAt = &sent }), "cur"), "rebond sans libellé = dur")
	assert.False(t, veridianPriorDelivered(ok(func(m *domain.MessageHistory) { m.Channel = "sms" }), "cur"), "un SMS ne prouve pas l'adresse")
}

package queue

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/emailerror"
)

// L'erreur telle que le service la rend en prod (journal du 28/12/2026).
func refus535() error {
	return fmt.Errorf("failed to send email: %w", emailerror.BeforeAcceptance(errors.New("authentication failed with code: 535")))
}

// fileDifferee : une file qui sait porter la raison d'un report, comme celle de la prod.
type fileDifferee struct {
	domain.EmailQueueRepository
	reports []domain.EmailQueueDeferral
}

func (f *fileDifferee) SetDeferral(_ context.Context, _, _ string, d domain.EmailQueueDeferral) error {
	f.reports = append(f.reports, d)
	return nil
}

func TestVeridianIsMailboxAuthRefusal(t *testing.T) {
	avant := emailerror.BeforeAcceptance
	smtp := domain.EmailProviderKindSMTP
	assert.True(t, veridianIsMailboxAuthRefusal(refus535(), smtp))
	assert.True(t, veridianIsMailboxAuthRefusal(avant(errors.New(`XOAUTH2 authentication failed: {"status":"400"}`)), smtp))
	assert.True(t, veridianIsMailboxAuthRefusal(avant(errors.New("failed to get OAuth2 token: invalid_grant")), smtp))
	for _, err := range []error{
		nil,
		avant(errors.New("authentication failed with code: 454")), // panne passagère du serveur
		avant(errors.New("AUTH failed: EOF")),
		avant(errors.New("RCPT TO rejected for a@b.co with code: 550")),
		avant(errors.New("connection refused")),
		errors.New("authentication failed with code: 535"), // rien ne prouve que le mail n'est pas parti
	} {
		assert.False(t, veridianIsMailboxAuthRefusal(err, smtp), "%v", err)
	}
	assert.False(t, veridianIsMailboxAuthRefusal(refus535(), domain.EmailProviderKindSES))
}

func TestVeridianAuthHolds(t *testing.T) {
	h := &veridianAuthHolds{m: map[string]veridianAuthHold{}}
	t0, v1 := time.Now(), time.Now().Add(-time.Hour)
	assert.True(t, h.hold("k", v1, t0), "premier refus")
	assert.False(t, h.hold("k", v1, t0), "même refus, déjà signalé")
	assert.Equal(t, veridianMailboxAuthHold, h.remaining("k", v1, t0))
	assert.Zero(t, h.remaining("k", v1, t0.Add(veridianMailboxAuthHold)), "une tentative par heure")
	assert.Zero(t, h.remaining("k", t0, t0), "réglage enregistré : libre")
	assert.Zero(t, h.remaining("autre", v1, t0))
}

// Toute autre erreur suit le chemin d'avant : l'essai compte.
func TestVeridianHandleSendError_UneAutreErreurCompteUnEssai(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := planPauseWorkspace()
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsFailed(gomock.Any(), "ws-1", "e1", gomock.Any(), gomock.Any()).Return(nil)
	err := emailerror.BeforeAcceptance(errors.New("MAIL FROM rejected with code: 421"))
	env.worker.veridianHandleSendError(ws, entry, err, &emailerror.ClassifiedError{Type: emailerror.ErrorTypeProvider, Retryable: true})
	assert.Zero(t, env.worker.veridianMailboxHeld(ws, "nord"))
}

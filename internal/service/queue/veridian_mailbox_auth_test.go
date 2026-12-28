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

// Tout ce qui échoue avant que le serveur parle du destinataire est de notre côté ; le reste compte un essai.
func TestVeridianIsOurTransportFailure(t *testing.T) {
	smtp := domain.EmailProviderKindSMTP
	for _, m := range []string{
		"failed to connect: dial tcp: lookup smtp.contact.example.fr on 10.43.0.10:53: no such host", // animalsd, 06/11/2026
		"failed to connect: dial tcp 192.0.2.1:587: connect: connection refused",
		"failed to connect: dial tcp 192.0.2.1:587: i/o timeout",
		"TLS handshake failed: x509: certificate has expired",
		"failed to read greeting: EOF", "unexpected greeting code: 421", "EHLO rejected with code: 500", "STARTTLS rejected with code: 454",
		"AUTH failed: EOF", "authentication failed with code: 454", "authentication failed with code: 535", "MAIL FROM rejected with code: 550",
	} {
		assert.True(t, veridianIsOurTransportFailure(fmt.Errorf("failed to send email: %w", emailerror.BeforeAcceptance(errors.New(m))), smtp), m)
	}
	for _, m := range []string{
		"RCPT TO rejected for lead@example.fr with code: 550", "RCPT TO rejected for lead@example.fr with code: 451",
		"RCPT TO failed for lead@example.fr: EOF", "DATA rejected with code: 554", "DATA command failed: EOF", "message rejected with code: 550",
	} {
		assert.False(t, veridianIsOurTransportFailure(emailerror.BeforeAcceptance(errors.New(m)), smtp), m)
	}
	assert.False(t, veridianIsOurTransportFailure(errors.New("failed to read response: i/o timeout"), smtp), "le mail est peut-être parti")
	assert.False(t, veridianIsOurTransportFailure(emailerror.BeforeAcceptance(errors.New("failed to connect: x")), domain.EmailProviderKindSES))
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

// Une réponse sur le destinataire suit le chemin d'avant : l'essai compte.
func TestVeridianHandleSendError_UneReponseSurLeDestinataireCompteUnEssai(t *testing.T) {
	env := newVeridianThrottleTestEnv(t)
	ws := planPauseWorkspace()
	entry := veridianTestEntry("e1", "lead@gmail.com", domain.EmailQueuePayload{})
	entry.IntegrationID = "nord"
	env.mockMessageHistoryRepo.EXPECT().Upsert(gomock.Any(), "ws-1", gomock.Any(), gomock.Any()).Return(nil)
	env.mockQueueRepo.EXPECT().MarkAsFailed(gomock.Any(), "ws-1", "e1", gomock.Any(), gomock.Any()).Return(nil)
	err := emailerror.BeforeAcceptance(errors.New("RCPT TO rejected for lead@gmail.com with code: 451"))
	env.worker.veridianHandleSendError(ws, entry, err, &emailerror.ClassifiedError{Type: emailerror.ErrorTypeProvider, Retryable: true})
	assert.Zero(t, env.worker.veridianMailboxHeld(ws, "nord"))
}

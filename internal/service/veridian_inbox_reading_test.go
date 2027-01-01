package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

type inboxSyncStub struct {
	rows map[string]domain.VeridianInboxSync
	err  error
}

func (s inboxSyncStub) InboxSyncs(context.Context, string) (map[string]domain.VeridianInboxSync, error) {
	return s.rows, s.err
}

func inboxReadingOverview() (*domain.Workspace, *domain.VeridianEmailProfilesOverview) {
	w := &domain.Workspace{ID: "ws", Integrations: domain.Integrations{
		{ID: "p", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, VeridianReturnIMAPIntegrationID: "liee",
			SMTP: &domain.SMTPSettings{Host: "smtp.gmail.com", Username: "a@exemple.fr", Password: "neuf"}}},
		{ID: "liee", Type: domain.IntegrationTypeIMAP, IMAPSettings: &domain.IMAPSettings{Host: "imap.gmail.com", Username: "a@exemple.fr", Password: "ancien"}},
		{ID: "globale", Type: domain.IntegrationTypeIMAP, IMAPSettings: &domain.IMAPSettings{Host: "imap.exemple.fr", Username: "b@exemple.fr", Password: "b"}},
	}}
	return w, &domain.VeridianEmailProfilesOverview{
		Profiles:      []domain.VeridianEmailProfileOverview{{IntegrationID: "p", ReturnInbox: &domain.VeridianOverviewInbox{IntegrationID: "liee"}}, {IntegrationID: "sans"}},
		GlobalInboxes: []domain.VeridianOverviewInbox{{IntegrationID: "globale"}},
	}
}

func TestAttachInboxReading_LieesEtGlobales(t *testing.T) {
	now := time.Now().UTC()
	old := now.Add(-44 * 24 * time.Hour)
	w, o := inboxReadingOverview()
	svc := &veridianEmailProfileOverviewService{logger: logger.NewLogger()}
	WithVeridianInboxSync(svc, inboxSyncStub{rows: map[string]domain.VeridianInboxSync{
		"liee":    {LastRunAt: &now, LastOKAt: &old, LastError: "authentification IMAP: imap: NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)"},
		"globale": {LastRunAt: &now, LastOKAt: &now},
	}})
	svc.attachInboxReading(context.Background(), w, o, now)
	require.Equal(t, &domain.VeridianInboxReading{State: domain.VeridianInboxReadingRefused, LastOKAt: &old, SendingProfileID: "p", PasswordDiffers: true}, o.Profiles[0].ReturnInbox.Reading)
	require.Equal(t, domain.VeridianInboxReadingOK, o.GlobalInboxes[0].Reading.State)
	require.Equal(t, domain.VeridianRepliesFailing, o.Profiles[0].Replies)
	require.Equal(t, &old, o.Profiles[0].RepliesCheckedAt)
	require.Empty(t, o.Profiles[1].Replies, "profil absent des réglages : rien n'est affirmé")
}

func TestAttachInboxReading_ReleveIllisibleNEstJamaisBonne(t *testing.T) {
	w, o := inboxReadingOverview()
	svc := &veridianEmailProfileOverviewService{logger: logger.NewLogger(), inboxSync: inboxSyncStub{err: errors.New("base injoignable")}}
	svc.attachInboxReading(context.Background(), w, o, time.Now())
	require.Equal(t, domain.VeridianInboxReadingUnknown, o.Profiles[0].ReturnInbox.Reading.State)
	require.Equal(t, domain.VeridianRepliesChecking, o.Profiles[0].Replies, "relève illisible : jamais « read »")
	require.True(t, o.Profiles[0].ReturnInbox.Reading.PasswordDiffers, "la différence se lit dans les réglages, pas dans la relève")
	require.Equal(t, domain.VeridianInboxReadingUnknown, o.GlobalInboxes[0].Reading.State)
}

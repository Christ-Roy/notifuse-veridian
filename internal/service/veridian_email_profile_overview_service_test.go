package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/service/queue"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type overviewRepoStub struct {
	rows     []domain.VeridianPlanObservationRow
	counters []domain.VeridianPlanCounterRow
	days     []domain.VeridianDay
	err      error
	// Surveillance du profil transactionnel (lot 5)
	watchInput domain.VeridianTransactionalWatchInput
	watchErr   error
	watchCalls []string
}

func (s *overviewRepoStub) GetDueStock(context.Context, string, time.Time) ([]domain.VeridianStockRow, error) {
	return nil, nil
}

func (s *overviewRepoStub) GetTransactionalWatchInput(_ context.Context, _ string, profileID string, _ domain.VeridianDay, _, _ time.Time) (domain.VeridianTransactionalWatchInput, error) {
	s.watchCalls = append(s.watchCalls, profileID)
	return s.watchInput, s.watchErr
}

func (s *overviewRepoStub) GetPlanObservations(_ context.Context, _ string, day domain.VeridianDay) ([]domain.VeridianPlanObservationRow, []domain.VeridianPlanCounterRow, error) {
	s.days = append(s.days, day)
	return s.rows, s.counters, s.err
}

// observeAll rend les memes observations quel que soit le jour de compte.
func observeAll(rows []domain.VeridianPlanObservationRow, counters []domain.VeridianPlanCounterRow) func(domain.VeridianDay) ([]domain.VeridianPlanObservationRow, []domain.VeridianPlanCounterRow) {
	return func(domain.VeridianDay) ([]domain.VeridianPlanObservationRow, []domain.VeridianPlanCounterRow) {
		return rows, counters
	}
}

func overviewTestWorkspace() *domain.Workspace {
	verified := time.Now().Add(-72 * time.Hour)
	smtp := func(id, name, sender, host string) domain.Integration {
		return domain.Integration{
			ID: id, Name: name, Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 60,
				SMTP:                        &domain.SMTPSettings{Host: host, Port: 587, EncryptedPassword: "chiffre-secret-ne-doit-jamais-sortir"},
				VeridianTransportVerifiedAt: &verified,
				Senders:                     []domain.EmailSender{{ID: "s-" + id, Email: sender, Name: "Veridian", IsDefault: true}},
			},
		}
	}
	nord := smtp("nord", "nord-propre-1", "hello@nord.example", "smtp.nord.example")
	nord.EmailProvider.VeridianProfileDailyCap = 40
	nord.EmailProvider.VeridianReturnIMAPIntegrationID = "imap-nord"
	relai := smtp("relai", "relai-agence-2", "hello@relai.example", "smtp.relai.example")
	relai.EmailProvider.VeridianPaused = true
	relai.EmailProvider.VeridianReturnIMAPIntegrationID = "imap-shared"
	relai2 := smtp("relai2", "relai-agences-n2", "hello@relai2.example", "smtp.relai2.example")
	relai2.EmailProvider.VeridianReturnIMAPIntegrationID = "imap-shared"
	tx := smtp("tx", "transactionnel", "no-reply@tx.example", "smtp.gmail.com")
	return &domain.Workspace{
		ID: "ws1",
		Settings: domain.WorkspaceSettings{
			Timezone:                          "Europe/Paris",
			TransactionalEmailProviderID:      "tx",
			VeridianMarketingEmailProviderIDs: []string{"nord", "relai", "relai2"},
		},
		Integrations: []domain.Integration{
			nord, relai, relai2, tx,
			{ID: "imap-nord", Name: "Return nord", Type: domain.IntegrationTypeIMAP, IMAPSettings: &domain.IMAPSettings{Host: "imap.nord.example", Username: "retour@nord.example", EncryptedPassword: "chiffre-imap"}},
			{ID: "imap-shared", Name: "Return agences", Type: domain.IntegrationTypeIMAP, IMAPSettings: &domain.IMAPSettings{Host: "imap.agences.example", Username: "retour@agences.example"}},
			{ID: "imap-global", Name: "Return inbox", Type: domain.IntegrationTypeIMAP, IMAPSettings: &domain.IMAPSettings{Host: "imap.lark.example", Username: "return@veridian.example"}},
		},
	}
}

func TestBuildVeridianEmailProfilesOverview(t *testing.T) {
	ws := overviewTestWorkspace()
	rows := []domain.VeridianPlanObservationRow{
		{ProfileID: "nord", SenderEmail: "hello@nord.example", ProviderClass: "google", Accepted: 12},
		{ProfileID: "", SenderEmail: "no-reply@tx.example", Accepted: 50},
	}
	counters := []domain.VeridianPlanCounterRow{{Kind: domain.VeridianDailyQuotaKindProfile, Scope: "nord", Used: 12}}
	now := time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC)

	out := buildVeridianEmailProfilesOverview(ws, observeAll(rows, counters), map[string]queue.VeridianReputationStatus{}, nil, now)

	require.Len(t, out.Profiles, 4)
	byID := map[string]domain.VeridianEmailProfileOverview{}
	for _, p := range out.Profiles {
		byID[p.IntegrationID] = p
	}

	nord := byID["nord"]
	assert.Equal(t, domain.VeridianProfileUsageCommercial, nord.Usage)
	assert.True(t, nord.InRotation)
	assert.True(t, nord.Verified)
	assert.NotNil(t, nord.VerifiedAt)
	assert.True(t, nord.CredentialsConfigured)
	assert.Equal(t, domain.VeridianProfileTypeSMTP, nord.Type)
	require.NotNil(t, nord.ReturnInbox)
	assert.Equal(t, "imap-nord", nord.ReturnInbox.IntegrationID)
	assert.Equal(t, "retour@nord.example", nord.ReturnInbox.Address)
	require.NotNil(t, nord.Plan.DailyCapToday)
	assert.Equal(t, 40, *nord.Plan.DailyCapToday)
	assert.Equal(t, domain.VeridianPlanGateProfileCap, nord.Plan.LimitingGate)
	assert.Equal(t, 12, nord.Plan.SentToday)
	require.NotNil(t, nord.Plan.RemainingToday)
	assert.Equal(t, 28, *nord.Plan.RemainingToday)
	require.Len(t, nord.Senders, 1)
	assert.Equal(t, "hello@nord.example", nord.Senders[0].Email)

	relai := byID["relai"]
	assert.True(t, relai.Paused)
	assert.Contains(t, relai.Plan.BlockedBy, domain.VeridianPlanBlockPaused)
	assert.False(t, relai.Plan.SendableNow)

	tx := byID["tx"]
	assert.Equal(t, domain.VeridianProfileUsageTransactional, tx.Usage)
	assert.Equal(t, domain.VeridianProfileTypeGmailAppPassword, tx.Type)
	assert.False(t, tx.Plan.Applicable)
	assert.Equal(t, 50, tx.Plan.SentToday, "le transactionnel est couvert, avec son volume du jour")
	assert.Nil(t, tx.ReturnInbox)

	// L'IMAP lie a deux profils n'est pas global ; seul Return inbox l'est.
	require.Len(t, out.GlobalInboxes, 1)
	assert.Equal(t, "imap-global", out.GlobalInboxes[0].IntegrationID)
	assert.Empty(t, out.GlobalInboxes[0].LinkedProfiles)
	require.NotNil(t, byID["relai2"].ReturnInbox)
	assert.ElementsMatch(t, []string{"relai", "relai2"}, byID["relai2"].ReturnInbox.LinkedProfiles)

	assert.Equal(t, 12, out.Totals.CommercialSentToday)
	assert.Equal(t, 50, out.Totals.TransactionalSentToday)
	assert.Equal(t, 1, out.Totals.PausedProfiles)
	assert.Equal(t, 2, out.Totals.ActiveCommercialProfiles)
	// 19/10 : aucune classe n'est sans plafond (défauts serveur), relai2 a donc une capacité
	// connue (somme des plafonds de classe par défaut) : le total n'est plus « inconnu ».
	require.NotNil(t, out.Totals.CommercialCapacityToday, "relai2 est borné par les plafonds de classe par défaut")
	assert.Greater(t, *out.Totals.CommercialCapacityToday, 40)
	assert.Empty(t, out.UsageConflicts)
	assert.Equal(t, "2026-10-08", out.Date)

	raw, err := json.Marshal(out)
	require.NoError(t, err)
	for _, secret := range []string{"chiffre-secret-ne-doit-jamais-sortir", "chiffre-imap", "encrypted_password", "\"password\""} {
		assert.NotContains(t, string(raw), secret, "aucun secret dans l'overview")
	}
}

func TestBuildVeridianEmailProfilesOverview_ReportsExclusivityViolationWithoutBreaking(t *testing.T) {
	ws := overviewTestWorkspace()
	ws.Settings.TransactionalEmailProviderID = "nord" // viole la règle : nord est dans le pool
	out := buildVeridianEmailProfilesOverview(ws, observeAll(nil, nil), nil, nil, time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC))
	assert.Equal(t, []string{"nord"}, out.UsageConflicts)
	assert.Len(t, out.Profiles, 4, "la lecture ne casse pas")
}

// Horloge fixée : la capacité du jour dépend de l'heure (fenêtre d'envoi). Avec time.Now(), le test donnait 42 au lieu de 50 la nuit
// (échec CI constaté à 23 h 54 Paris le 29/10/2026).
func TestBuildVeridianEmailProfilesOverview_CapacitySumsWhenEveryActiveProfileIsCapped(t *testing.T) {
	ws := overviewTestWorkspace()
	for i := range ws.Integrations {
		if ws.Integrations[i].Type == domain.IntegrationTypeEmail && ws.Integrations[i].ID != "tx" {
			ws.Integrations[i].EmailProvider.VeridianProfileDailyCap = 25
		}
	}
	out := buildVeridianEmailProfilesOverview(ws, observeAll(nil, nil), nil, nil, time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC))
	require.NotNil(t, out.Totals.CommercialCapacityToday)
	assert.Equal(t, 50, *out.Totals.CommercialCapacityToday, "relai en pause ne compte pas")
}

func TestVeridianCredentialsConfigured(t *testing.T) {
	assert.True(t, veridianCredentialsConfigured(&domain.EmailProvider{SMTP: &domain.SMTPSettings{EncryptedPassword: "x"}}))
	assert.False(t, veridianCredentialsConfigured(&domain.EmailProvider{SMTP: &domain.SMTPSettings{}}))
	assert.True(t, veridianCredentialsConfigured(&domain.EmailProvider{SMTP: &domain.SMTPSettings{OAuth2Provider: "google", EncryptedOAuth2ClientSecret: "s", EncryptedOAuth2RefreshToken: "r"}}))
	assert.False(t, veridianCredentialsConfigured(&domain.EmailProvider{SMTP: &domain.SMTPSettings{OAuth2Provider: "google", EncryptedOAuth2ClientSecret: "s"}}), "google sans refresh token")
	assert.True(t, veridianCredentialsConfigured(&domain.EmailProvider{SES: &domain.AmazonSESSettings{EncryptedSecretKey: "x"}}))
	assert.True(t, veridianCredentialsConfigured(&domain.EmailProvider{SendGrid: &domain.SendGridSettings{EncryptedAPIKey: "x"}}))
	assert.True(t, veridianCredentialsConfigured(&domain.EmailProvider{Mailjet: &domain.MailjetSettings{EncryptedSecretKey: "x"}}))
	assert.False(t, veridianCredentialsConfigured(&domain.EmailProvider{}))
}

func TestVeridianEmailProfileOverviewService(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	auth := mocks.NewMockAuthService(ctrl)
	workspaces := mocks.NewMockWorkspaceRepository(ctrl)
	history := mocks.NewMockMessageHistoryRepository(ctrl)
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	repo := &overviewRepoStub{}
	svc := NewVeridianEmailProfileOverviewService(repo, history, workspaces, auth, log)

	t.Run("workspace requis", func(t *testing.T) {
		_, err := svc.GetEmailProfilesOverview(context.Background(), "")
		require.Error(t, err)
	})

	t.Run("authentification refusee", func(t *testing.T) {
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(context.Background(), nil, nil, errors.New("nope"))
		_, err := svc.GetEmailProfilesOverview(context.Background(), "ws1")
		require.Error(t, err)
	})

	t.Run("lecture de l'historique requise", func(t *testing.T) {
		noRead := &domain.UserWorkspace{Permissions: domain.UserPermissions{domain.PermissionResourceMessageHistory: {Read: false}}}
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(context.Background(), &domain.User{}, noRead, nil)
		_, err := svc.GetEmailProfilesOverview(context.Background(), "ws1")
		var perm *domain.PermissionError
		require.ErrorAs(t, err, &perm, "doit ressortir en 403 par WriteAuthAwareError")
	})

	t.Run("lecture complete", func(t *testing.T) {
		readOnly := &domain.UserWorkspace{Permissions: domain.UserPermissions{domain.PermissionResourceMessageHistory: {Read: true}}}
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(context.Background(), &domain.User{}, readOnly, nil)
		workspaces.EXPECT().GetByID(gomock.Any(), "ws1").Return(overviewTestWorkspace(), nil)
		history.EXPECT().CountComplainedSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(1, nil).AnyTimes()
		history.EXPECT().CountSentSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
		history.EXPECT().CountHardBouncedSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
		history.EXPECT().ReputationCountsByClassSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(map[string]domain.VeridianReputationCounts{}, nil).AnyTimes()

		out, err := svc.GetEmailProfilesOverview(context.Background(), "ws1")
		require.NoError(t, err)
		require.Len(t, out.Profiles, 4)
		require.NotEmpty(t, repo.days)
		for _, day := range repo.days {
			// Lot 4 : le workspace est en Europe/Paris, le jour de compte commence à minuit
			// heure de Paris (22h00 ou 23h00 UTC), plus à minuit UTC.
			assert.Equal(t, "Europe/Paris", day.Location)
			assert.Contains(t, []int{22, 23}, day.Start.UTC().Hour(), "le jour de compte commence à minuit Paris")
		}
		assert.Len(t, repo.days, 1, "une seule lecture quand tous les profils partagent le même jour de compte")
		for _, p := range out.Profiles {
			if p.IntegrationID == "nord" {
				assert.True(t, p.Plan.ReputationAlert, "la plainte vient du même calcul que le fusible")
				assert.Equal(t, 4, p.Plan.DomainSlowdownFactor)
			}
		}
	})

	// 27/11 : le planificateur de l'étalement (veridian_pacing_planner.go) lit le MÊME calcul que l'API, sans
	// authentification (appel interne du worker) : aucune attente sur auth ici, gomock refuserait tout appel.
	t.Run("etalement : meme capacite que l'API, sans authentification", func(t *testing.T) {
		history.EXPECT().CountComplainedSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
		history.EXPECT().CountSentSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
		history.EXPECT().CountHardBouncedSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
		history.EXPECT().ReputationCountsByClassSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(map[string]domain.VeridianReputationCounts{}, nil).AnyTimes()
		workspaces.EXPECT().GetByID(gomock.Any(), "ws1").Return(overviewTestWorkspace(), nil).Times(2)
		pace, err := NewVeridianPacingPlanner(svc).ProfilePace(context.Background(), "ws1")
		require.NoError(t, err)

		readOnly := &domain.UserWorkspace{Permissions: domain.UserPermissions{domain.PermissionResourceMessageHistory: {Read: true}}}
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(context.Background(), &domain.User{}, readOnly, nil)
		out, err := svc.GetEmailProfilesOverview(context.Background(), "ws1")
		require.NoError(t, err)
		require.Len(t, pace, len(out.Profiles))
		bounded := 0
		for _, p := range out.Profiles {
			c, in := p.Plan.Capacity, pace[p.IntegrationID]
			assert.Equal(t, float64(c.WindowMinutesLeft), in.MinutesLeft, p.IntegrationID)
			if c.Applicable && c.RemainingUseful != nil {
				bounded++
				assert.True(t, in.Known, p.IntegrationID)
				assert.Equal(t, *c.RemainingUseful, in.Remaining, "%s : l'étalement lit la capacité de l'écran", p.IntegrationID)
			} else {
				assert.False(t, in.Known, p.IntegrationID)
			}
		}
		assert.Positive(t, bounded, "la fixture porte au moins un profil borné : sinon le test ne compare rien")
	})

	t.Run("surveillance du profil transactionnel : mesuree, jamais bloquante", func(t *testing.T) {
		readOnly := &domain.UserWorkspace{Permissions: domain.UserPermissions{domain.PermissionResourceMessageHistory: {Read: true}}}
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(context.Background(), &domain.User{}, readOnly, nil)
		workspaces.EXPECT().GetByID(gomock.Any(), "ws1").Return(overviewTestWorkspace(), nil)
		history.EXPECT().CountComplainedSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
		history.EXPECT().CountSentSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
		history.EXPECT().CountHardBouncedSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
		history.EXPECT().ReputationCountsByClassSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(map[string]domain.VeridianReputationCounts{}, nil).AnyTimes()
		// Une boucle cote client : 900 mails aujourd'hui contre 10 par jour d'habitude, et 6 % de rejets durs.
		watched := &overviewRepoStub{watchInput: domain.VeridianTransactionalWatchInput{SentToday: 900, SentPrevious7Days: 70, Sent7d: 1000, HardBounces7d: 60}}
		out, err := NewVeridianEmailProfileOverviewService(watched, history, workspaces, auth, log).GetEmailProfilesOverview(context.Background(), "ws1")
		require.NoError(t, err)
		require.Equal(t, []string{"tx"}, watched.watchCalls, "seul le profil transactionnel est mesure")
		require.NotNil(t, out.TransactionalWatch)
		assert.Equal(t, "tx", out.TransactionalWatch.ProfileID)
		assert.Equal(t, domain.VeridianWatchLevelAlert, out.TransactionalWatch.Level)
		assert.False(t, out.TransactionalWatch.Blocking)
		codes := []string{}
		for _, a := range out.TransactionalWatch.Alerts {
			codes = append(codes, a.Code)
		}
		assert.ElementsMatch(t, []string{domain.VeridianWatchCodeVolume, domain.VeridianWatchCodeHardBounce}, codes)
		// L'alerte ne change AUCUN plan : le transactionnel reste sans plafond ni porte.
		for _, p := range out.Profiles {
			if p.IntegrationID == "tx" {
				assert.Equal(t, domain.VeridianProfileUsageTransactional, p.Usage)
				assert.Nil(t, p.Plan.DailyCapToday)
			}
		}
	})

	t.Run("surveillance illisible : unknown, l'overview reste servi", func(t *testing.T) {
		readOnly := &domain.UserWorkspace{Permissions: domain.UserPermissions{domain.PermissionResourceMessageHistory: {Read: true}}}
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(context.Background(), &domain.User{}, readOnly, nil)
		workspaces.EXPECT().GetByID(gomock.Any(), "ws1").Return(overviewTestWorkspace(), nil)
		history.EXPECT().CountComplainedSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
		history.EXPECT().CountSentSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
		history.EXPECT().CountHardBouncedSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
		history.EXPECT().ReputationCountsByClassSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(map[string]domain.VeridianReputationCounts{}, nil).AnyTimes()
		broken := &overviewRepoStub{watchErr: errors.New("timeout")}
		out, err := NewVeridianEmailProfileOverviewService(broken, history, workspaces, auth, log).GetEmailProfilesOverview(context.Background(), "ws1")
		require.NoError(t, err)
		require.Len(t, out.Profiles, 4)
		require.NotNil(t, out.TransactionalWatch)
		assert.Equal(t, domain.VeridianWatchLevelUnknown, out.TransactionalWatch.Level, "une mesure ratee n'est jamais presentee comme ok")
	})

	t.Run("erreur de lecture des compteurs", func(t *testing.T) {
		readOnly := &domain.UserWorkspace{Permissions: domain.UserPermissions{domain.PermissionResourceMessageHistory: {Read: true}}}
		auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(context.Background(), &domain.User{}, readOnly, nil)
		workspaces.EXPECT().GetByID(gomock.Any(), "ws1").Return(overviewTestWorkspace(), nil)
		failing := NewVeridianEmailProfileOverviewService(&overviewRepoStub{err: errors.New("db down")}, history, workspaces, auth, log)
		_, err := failing.GetEmailProfilesOverview(context.Background(), "ws1")
		require.Error(t, err)
	})
}

func TestNewVeridianEmailProfileOverviewServiceRetainsDependencies(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	auth := mocks.NewMockAuthService(ctrl)
	workspaces := mocks.NewMockWorkspaceRepository(ctrl)
	history := mocks.NewMockMessageHistoryRepository(ctrl)
	log := pkgmocks.NewMockLogger(ctrl)
	repo := &overviewRepoStub{}
	concrete, ok := NewVeridianEmailProfileOverviewService(repo, history, workspaces, auth, log).(*veridianEmailProfileOverviewService)
	require.True(t, ok)
	assert.Same(t, repo, concrete.repo)
	assert.Same(t, history, concrete.messageHistoryRepo)
	assert.Same(t, workspaces, concrete.workspaceRepo)
	assert.Same(t, auth, concrete.authService)
}

// --- Lot 6 : stock du pool partagé entre les profils ---

func overviewStockWorkspace() *domain.Workspace {
	ws := overviewTestWorkspace()
	// Deux profils actifs identiques en rotation : nord et relai2 (relai est en pause).
	for i := range ws.Integrations {
		p := &ws.Integrations[i].EmailProvider
		if ws.Integrations[i].Type != domain.IntegrationTypeEmail {
			continue
		}
		p.VeridianProfileDailyCap = 0
		p.VeridianProviderClassDailyCap = map[string]int{}
		p.VeridianProviderClassRates = map[string]float64{}
		for _, class := range domain.VeridianAllProviderClasses() {
			p.VeridianProviderClassDailyCap[class] = 100
			p.VeridianProviderClassRates[class] = 1
		}
	}
	return ws
}

func TestBuildVeridianEmailProfilesOverview_StockSharedBetweenActiveProfiles(t *testing.T) {
	ws := overviewStockWorkspace()
	now := time.Date(2026, 10, 7, 9, 0, 0, 0, time.UTC)
	stock := map[string]int{"ovh": 30, "google": 500}
	out := buildVeridianEmailProfilesOverview(ws, observeAll(nil, nil), nil, stock, now)

	byID := map[string]domain.VeridianEmailProfileOverview{}
	for _, p := range out.Profiles {
		byID[p.IntegrationID] = p
	}
	nord, relai2, relai := byID["nord"].Plan, byID["relai2"].Plan, byID["relai"].Plan
	require.True(t, nord.Capacity.StockKnown)
	// Le stock d'ovh (30) est PARTAGÉ : la somme des parts ne dépasse pas 30.
	assert.Equal(t, 30, *planClassOf(nord, "ovh").Stock+*planClassOf(relai2, "ovh").Stock)
	assert.Equal(t, 15, *planClassOf(nord, "ovh").Stock)
	// Google : 500 de stock, soit 250 de part, au-dessus du plafond de classe (100) : la capacité utile reste à 100.
	assert.Equal(t, 250, *planClassOf(nord, "google").Stock)
	// Le profil en pause ne reçoit aucune part et son utile n'est pas réduit par le stock des autres.
	assert.False(t, relai.Capacity.StockKnown)
	// Capacité utile des totaux = somme des utiles des profils actifs.
	require.NotNil(t, out.Totals.CommercialUsefulCapacityToday)
	require.NotNil(t, nord.Capacity.Useful)
	assert.Equal(t, *nord.Capacity.Useful+*relai2.Capacity.Useful, *out.Totals.CommercialUsefulCapacityToday)
	// La capacité configurée du pool est la somme des capacités configurées.
	require.NotNil(t, out.Totals.CommercialCapacityToday)
	assert.Equal(t, *nord.Capacity.Configured+*relai2.Capacity.Configured, *out.Totals.CommercialCapacityToday)
}

func TestBuildVeridianEmailProfilesOverview_UnknownStockIsNotZero(t *testing.T) {
	ws := overviewStockWorkspace()
	now := time.Date(2026, 10, 7, 9, 0, 0, 0, time.UTC)
	out := buildVeridianEmailProfilesOverview(ws, observeAll(nil, nil), nil, nil, now)
	for _, p := range out.Profiles {
		assert.False(t, p.Plan.Capacity.StockKnown, p.IntegrationID)
	}
	assert.Nil(t, out.Totals.CommercialUsefulCapacityToday, "stock non mesuré : pas de capacité utile inventée")
}

func planClassOf(plan domain.VeridianEffectivePlan, class string) domain.VeridianPlanClass {
	for _, c := range plan.Classes {
		if c.Class == class {
			return c
		}
	}
	return domain.VeridianPlanClass{}
}

// --- redirection des reponses (fiche 78) : visibilite par profil -----------------------

type replyForwardStatsStub struct {
	domain.VeridianReplyForwardRepository
	stats map[string]domain.VeridianReplyForwardProfileStats
	err   error
}

func (s replyForwardStatsStub) ProfileStats(context.Context, string, time.Time) (map[string]domain.VeridianReplyForwardProfileStats, error) {
	return s.stats, s.err
}

func TestVeridianEmailProfileOverview_ReplyForwardCountersPerProfile(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	now := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
	oldest := now.Add(-150 * time.Minute)
	ws := overviewTestWorkspace()
	ws.Integrations[0].EmailProvider.VeridianReplyForwardTo = []string{"client@client.fr"}
	ws.Integrations[0].EmailProvider.VeridianReplyForwardDailyCap = 40
	first := ws.Integrations[0].ID
	overview := &domain.VeridianEmailProfilesOverview{}
	for _, in := range ws.Integrations {
		overview.Profiles = append(overview.Profiles, domain.VeridianEmailProfileOverview{IntegrationID: in.ID})
	}

	svc := &veridianEmailProfileOverviewService{logger: setupMockLogger(ctrl), replyForward: replyForwardStatsStub{stats: map[string]domain.VeridianReplyForwardProfileStats{
		first: {ProfileID: first, Sent24h: 18, Pending: 1, Retry: 2, Deferred: 4, Failed7d: 3, DominantErrorClass: "smtp_4xx", OldestUnsentAt: &oldest},
	}}}
	svc.attachReplyForward(context.Background(), ws, overview, now)

	rf := overview.Profiles[0].ReplyForward
	require.NotNil(t, rf)
	assert.True(t, rf.Enabled)
	assert.Equal(t, 40, rf.DailyCap)
	assert.True(t, rf.StatsKnown)
	assert.Equal(t, 18, rf.Sent24h)
	assert.Equal(t, 7, rf.Waiting)
	assert.Equal(t, 3, rf.Failed7d)
	assert.Equal(t, "smtp_4xx", rf.DominantErrorClass)
	assert.Equal(t, int64(150*60), rf.OldestUnsentAgeSeconds)
	for _, p := range overview.Profiles[1:] {
		assert.Nil(t, p.ReplyForward, "un profil sans redirection ni historique n'a pas de bloc")
	}

	// Le contrat JSON expose les compteurs (meme route que le reste de l'overview).
	b, err := json.Marshal(overview.Profiles[0])
	require.NoError(t, err)
	assert.Contains(t, string(b), `"reply_forward":{"enabled":true,"daily_cap":40,"stats_known":true,"sent_24h":18`)
}

func TestVeridianEmailProfileOverview_ReplyForwardUnreadableJournalIsUnknownNotZero(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	ws := overviewTestWorkspace()
	ws.Integrations[0].EmailProvider.VeridianReplyForwardTo = []string{"client@client.fr"}
	overview := &domain.VeridianEmailProfilesOverview{Profiles: []domain.VeridianEmailProfileOverview{{IntegrationID: ws.Integrations[0].ID}}}
	svc := &veridianEmailProfileOverviewService{logger: setupMockLogger(ctrl), replyForward: replyForwardStatsStub{err: errors.New("db down")}}
	svc.attachReplyForward(context.Background(), ws, overview, time.Now())
	rf := overview.Profiles[0].ReplyForward
	require.NotNil(t, rf)
	assert.False(t, rf.StatsKnown, "lecture impossible : pas des zeros")
}

func TestWithVeridianReplyForwardStatsWiresTheJournal(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	base := NewVeridianEmailProfileOverviewService(&overviewRepoStub{}, nil, nil, nil, setupMockLogger(ctrl))
	repo := replyForwardStatsStub{}
	svc := WithVeridianReplyForwardStats(base, repo)
	assert.NotNil(t, svc.(*veridianEmailProfileOverviewService).replyForward)
}

// --- lecture des boîtes de retour (fiche 123) : la vue publique la porte, le planificateur interne ne la lit pas ------

type countingInboxSync struct {
	rows  map[string]domain.VeridianInboxSync
	calls int
}

func (s *countingInboxSync) InboxSyncs(context.Context, string) (map[string]domain.VeridianInboxSync, error) {
	s.calls++
	return s.rows, nil
}

func TestVeridianEmailProfileOverview_DitSiChaqueBoiteEstLue(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	auth := mocks.NewMockAuthService(ctrl)
	workspaces := mocks.NewMockWorkspaceRepository(ctrl)
	history := mocks.NewMockMessageHistoryRepository(ctrl)
	history.EXPECT().CountComplainedSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
	history.EXPECT().CountSentSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
	history.EXPECT().CountHardBouncedSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(0, nil).AnyTimes()
	history.EXPECT().ReputationCountsByClassSinceForSenderDomain(gomock.Any(), "ws1", gomock.Any(), gomock.Any()).Return(map[string]domain.VeridianReputationCounts{}, nil).AnyTimes()
	workspaces.EXPECT().GetByID(gomock.Any(), "ws1").Return(overviewTestWorkspace(), nil).Times(2)

	ran := time.Now().Add(-time.Minute)
	sync := &countingInboxSync{rows: map[string]domain.VeridianInboxSync{
		"imap-nord":   {LastRunAt: &ran, LastError: "authentification IMAP: imap: NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)"},
		"imap-shared": {LastRunAt: &ran, LastOKAt: &ran},
	}}
	svc := WithVeridianInboxSync(NewVeridianEmailProfileOverviewService(&overviewRepoStub{}, history, workspaces, auth, setupMockLogger(ctrl)), sync)

	_, err := NewVeridianPacingPlanner(svc).ProfilePace(context.Background(), "ws1")
	require.NoError(t, err)
	require.Zero(t, sync.calls, "l'étalement calcule une capacité : pas de lecture de plus à chaque tour du worker")

	readOnly := &domain.UserWorkspace{Permissions: domain.UserPermissions{domain.PermissionResourceMessageHistory: {Read: true}}}
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws1").Return(context.Background(), &domain.User{}, readOnly, nil)
	out, err := svc.GetEmailProfilesOverview(context.Background(), "ws1")
	require.NoError(t, err)
	states := map[string]string{}
	for _, p := range out.Profiles {
		if p.ReturnInbox != nil {
			require.NotNil(t, p.ReturnInbox.Reading, p.IntegrationID)
			states[p.IntegrationID] = p.ReturnInbox.Reading.State
		}
	}
	for _, in := range out.GlobalInboxes {
		require.NotNil(t, in.Reading, in.IntegrationID)
		states[in.IntegrationID] = in.Reading.State
	}
	assert.Equal(t, map[string]string{"nord": "refused", "relai": "ok", "relai2": "ok", "imap-global": "unknown"}, states)
}

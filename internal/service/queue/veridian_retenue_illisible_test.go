package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"
)

// Fiche 134 : retenue des relances quand la boîte des réponses est illisible. Cf. veridian_retenue_illisible.go.

// rnNow : l'horloge réelle, la garde lit time.Now.
var rnNow = time.Now().UTC()

func rnAgo(d time.Duration) *time.Time { t := rnNow.Add(-d); return &t }

// Décision pure : la règle en une phrase (une attente retient, sauf un refus en cours depuis moins d'une heure), cas par cas.
func TestVeridianRetenueHolds(t *testing.T) {
	base := veridianRetenueInput{Follow: true, Anchored: true, Pending: true, Since: rnNow.Add(-2 * time.Hour),
		Reading: domain.VeridianInboxReadingRefused, Now: rnNow}
	cases := []struct {
		name string
		in   func(in *veridianRetenueInput)
		hold bool
	}{
		{name: "refus depuis 2 h : la relance attend", hold: true},
		{name: "refus depuis 8 jours, sans changer d'adresse : la relance attend", in: func(in *veridianRetenueInput) { in.Since = rnNow.Add(-8 * 24 * time.Hour) }, hold: true},
		{name: "refus d'une minute, en cours : rien ne retient", in: func(in *veridianRetenueInput) { in.Since = rnNow.Add(-time.Minute) }},
		{name: "refus exactement une heure : rien ne retient", in: func(in *veridianRetenueInput) { in.Since = rnNow.Add(-time.Hour) }},
		{name: "boîte de nouveau lisible, pas encore rattrapée : la relance attend", in: func(in *veridianRetenueInput) {
			in.Reading = domain.VeridianInboxReadingOK
			in.Since = rnNow.Add(-time.Minute)
		}, hold: true},
		{name: "boîte lisible et rattrapée (pas d'attente) : rien ne retient", in: func(in *veridianRetenueInput) { in.Reading = domain.VeridianInboxReadingOK; in.Pending = false }},
		{name: "injoignable après un refus : les réponses du refus ne sont pas lues, la relance attend", in: func(in *veridianRetenueInput) { in.Reading = domain.VeridianInboxReadingFailing }, hold: true},
		{name: "injoignable sans refus passé (pas d'attente) : rien ne retient", in: func(in *veridianRetenueInput) { in.Reading = domain.VeridianInboxReadingFailing; in.Pending = false }},
		{name: "nouveau mot de passe tout juste saisi : la relance attend le rattrapage", in: func(in *veridianRetenueInput) { in.Reading = domain.VeridianInboxReadingChecking }, hold: true},
		{name: "premier contact, mail de service ou écrit à la main : rien ne retient", in: func(in *veridianRetenueInput) { in.Follow = false }},
		{name: "pas de premier mail retrouvé : rien ne retient", in: func(in *veridianRetenueInput) { in.Anchored = false }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := base
			if c.in != nil {
				c.in(&in)
			}
			_, hold := veridianRetenueHolds(in)
			require.Equal(t, c.hold, hold)
		})
	}
}

// Fausse lecture de l'espace : les boîtes qui attendent leur rattrapage, depuis quand. Écrire ne sert pas ici.
type rnAwaiting map[string]time.Time

func (f rnAwaiting) BoxesAwaitingCatchUp(context.Context, string) (map[string]time.Time, error) {
	return f, nil
}

func (f rnAwaiting) ClearCatchUp(context.Context, string, string) error { return nil }

// Lecture en échec : la garde doit laisser partir la relance.
type rnAwaitingEnPanne struct{}

func (rnAwaitingEnPanne) BoxesAwaitingCatchUp(context.Context, string) (map[string]time.Time, error) {
	return nil, errors.New("base muette")
}

func (rnAwaitingEnPanne) ClearCatchUp(context.Context, string, string) error { return nil }

type rnSyncs map[string]domain.VeridianInboxSync

func (f rnSyncs) InboxSyncs(context.Context, string) (map[string]domain.VeridianInboxSync, error) {
	return f, nil
}

const rnAuthErr = "authentification IMAP: imap: NO LOGIN failed"

// Le gabarit d'une boîte de réponses liée au profil du J0 (« nord »).
func rnWorkspace(withBox bool) *domain.Workspace {
	profile := domain.Integration{ID: "nord", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP}}
	if withBox {
		profile.EmailProvider.VeridianReturnIMAPIntegrationID = "box-1"
	}
	box := domain.Integration{ID: "box-1", Type: domain.IntegrationTypeIMAP, UpdatedAt: rnNow.Add(-240 * time.Hour),
		IMAPSettings: &domain.IMAPSettings{Host: "imap.example.com", Port: 993, Username: "a@example.fr", Password: "p", UseTLS: true}}
	return &domain.Workspace{ID: "ws-1", Integrations: domain.Integrations{profile, box}}
}

func rnRefusedSync(lastOK time.Duration) domain.VeridianInboxSync {
	return domain.VeridianInboxSync{LastRunAt: rnAgo(time.Minute), LastOKAt: rnAgo(lastOK), LastError: rnAuthErr}
}

// rnBranche branche la garde avec les lectures données, sans aucune attente d'appel.
func rnBranche(t *testing.T, enabled bool, awaiting domain.VeridianBoxCatchUpStore, syncs rnSyncs) *fmEnv {
	t.Helper()
	if enabled {
		t.Setenv(veridianRetenueIllisibleEnv, "on")
	} else {
		t.Setenv(veridianRetenueIllisibleEnv, "")
	}
	retenueCache.Lock()
	retenueCache.byWorkspace = map[string]veridianRetenueSnapshot{}
	retenueCache.Unlock()
	SetVeridianRetenueIllisible(awaiting, syncs)
	t.Cleanup(func() { SetVeridianRetenueIllisible(nil, nil) })
	return newFMEnv(t)
}

// rnSetup branche la garde, et prévoit la file, l'automation et l'historique du J0.
func rnSetup(t *testing.T, enabled bool, awaiting domain.VeridianBoxCatchUpStore, syncs rnSyncs) *fmEnv {
	t.Helper()
	env := rnBranche(t, enabled, awaiting, syncs)
	env.history.EXPECT().GetByContact(gomock.Any(), "ws-1", gomock.Any(), "lead@example.com", gomock.Any(), 0).
		Return([]*domain.MessageHistory{fmJ0(nil)}, 1, nil).AnyTimes()
	env.autos.EXPECT().GetByID(gomock.Any(), "ws-1", fmAuto).Return(fmAutomation(domain.AutomationStatusLive), nil).AnyTimes()
	return env
}

// Passage de la garde : la relance est reportée (SetNextRetry, aucun essai, aucun envoi) ou laissée partir (aucun appel de file).
func TestVeridianRetenueIllisibleGate(t *testing.T) {
	ok := rnSyncs{"box-1": {LastRunAt: rnAgo(time.Minute), LastOKAt: rnAgo(time.Minute)}}
	attente8j := rnAwaiting{"box-1": rnNow.Add(-8 * 24 * time.Hour)}
	cases := []struct {
		name     string
		enabled  bool
		awaiting rnAwaiting
		syncs    rnSyncs
		withBox  bool
		entry    *domain.EmailQueueEntry
		hold     bool
	}{
		{name: "refus depuis 8 jours : reportée", enabled: true, withBox: true, awaiting: attente8j, syncs: rnSyncs{"box-1": rnRefusedSync(8 * 24 * time.Hour)}, hold: true},
		{name: "refus depuis 2 h : reportée", enabled: true, withBox: true, awaiting: rnAwaiting{"box-1": rnNow.Add(-2 * time.Hour)}, syncs: rnSyncs{"box-1": rnRefusedSync(2 * time.Hour)}, hold: true},
		{name: "refus d'une minute : part", enabled: true, withBox: true, awaiting: rnAwaiting{"box-1": rnNow.Add(-time.Minute)}, syncs: rnSyncs{"box-1": rnRefusedSync(time.Hour)}},
		{name: "boîte relue, attente de rattrapage : reportée", enabled: true, withBox: true, awaiting: rnAwaiting{"box-1": rnNow.Add(-time.Minute)}, syncs: ok, hold: true},
		{name: "boîte saine, sans attente : part", enabled: true, withBox: true, syncs: ok},
		{name: "réglage éteint : part", enabled: false, withBox: true, awaiting: attente8j, syncs: rnSyncs{"box-1": rnRefusedSync(8 * 24 * time.Hour)}},
		{name: "sans boîte de réponses : part", enabled: true, withBox: false, awaiting: attente8j, syncs: rnSyncs{"box-1": rnRefusedSync(8 * 24 * time.Hour)}},
		{name: "premier contact : part", enabled: true, withBox: true, awaiting: attente8j, syncs: rnSyncs{"box-1": rnRefusedSync(8 * 24 * time.Hour)},
			entry: &domain.EmailQueueEntry{ID: "q-1", SourceType: domain.EmailQueueSourceAutomation, SourceID: fmAuto, ContactEmail: "lead@example.com", MessageID: "ws-1_j0", NodeID: "j0a", TemplateID: "tpl-a", IntegrationID: "int-1"}},
		{name: "mail écrit à la main : part", enabled: true, withBox: true, awaiting: attente8j, syncs: rnSyncs{"box-1": rnRefusedSync(8 * 24 * time.Hour)},
			entry: &domain.EmailQueueEntry{ID: "q-1", SourceType: domain.EmailQueueSourceAutomation, SourceID: fmAuto, ContactEmail: "lead@example.com", MessageID: "ws-1_manuel", TemplateID: "tpl-manuel", IntegrationID: "int-1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := rnSetup(t, c.enabled, c.awaiting, c.syncs)
			ws := rnWorkspace(c.withBox)
			entry := c.entry
			if entry == nil {
				entry = fmEntry("j4", "tpl-relance")
			}
			if c.hold {
				env.queue.EXPECT().SetNextRetry(gomock.Any(), "ws-1", "q-1", gomock.Any()).Return(nil).Times(1)
			}
			require.Equal(t, !c.hold, env.worker.veridianRetenueIllisibleGate(ws, entry))
		})
	}
}

// Aucune boîte n'attend : la garde sort avant de lire l'automation et l'historique (aucun appel attendu, gomock échoue sinon).
func TestVeridianRetenueIllisibleGate_SortiSansLireSiAucuneBoiteNAttend(t *testing.T) {
	env := rnBranche(t, true, rnAwaiting{}, rnSyncs{})
	require.True(t, env.worker.veridianRetenueIllisibleGate(rnWorkspace(true), fmEntry("j4", "tpl-relance")))
}

// Lecture de l'espace en échec : la relance part comme avant (dans le doute, on n'invente pas de retenue).
func TestVeridianRetenueIllisibleGate_LectureEnEchecLaisseJ(t *testing.T) {
	env := rnBranche(t, true, rnAwaitingEnPanne{}, rnSyncs{})
	require.True(t, env.worker.veridianRetenueIllisibleGate(rnWorkspace(true), fmEntry("j4", "tpl-relance")))
}

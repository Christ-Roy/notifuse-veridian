package queue

import (
	"context"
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

// Décision pure : chaque cas de la règle, y compris ceux qui ne doivent RIEN retenir.
func TestVeridianRetenueHolds(t *testing.T) {
	base := veridianRetenueInput{Follow: true, Anchored: true, Reading: domain.VeridianInboxReadingRefused, RefusedSince: rnAgo(2 * time.Hour), Now: rnNow}
	cases := []struct {
		name string
		in   func(in *veridianRetenueInput)
		hold bool
	}{
		{name: "refus depuis 2 h : la relance attend", hold: true},
		{name: "refus depuis 8 jours : la relance attend, sans changer d'adresse", in: func(in *veridianRetenueInput) { in.RefusedSince = rnAgo(8 * 24 * time.Hour) }, hold: true},
		{name: "coupure d'une minute : rien ne retient", in: func(in *veridianRetenueInput) { in.RefusedSince = rnAgo(time.Minute) }},
		{name: "refus exactement une heure : rien ne retient", in: func(in *veridianRetenueInput) { in.RefusedSince = rnAgo(time.Hour) }},
		{name: "date de refus inconnue (avant V114) : rien ne retient", in: func(in *veridianRetenueInput) { in.RefusedSince = nil }},
		{name: "premier contact : rien ne retient", in: func(in *veridianRetenueInput) { in.Follow = false }},
		{name: "mail écrit à la main ou de service : rien ne retient", in: func(in *veridianRetenueInput) { in.Follow = false }},
		{name: "pas de premier mail retrouvé : rien ne retient", in: func(in *veridianRetenueInput) { in.Anchored = false }},
		{name: "boîte saine : rien ne retient", in: func(in *veridianRetenueInput) { in.Reading = domain.VeridianInboxReadingOK }},
		{name: "boîte en panne réseau (failing) : rien ne retient", in: func(in *veridianRetenueInput) { in.Reading = domain.VeridianInboxReadingFailing }},
		{name: "réglage modifié, relève attendue : rien ne retient", in: func(in *veridianRetenueInput) { in.Reading = domain.VeridianInboxReadingChecking }},
		{name: "mesure absente : rien ne retient", in: func(in *veridianRetenueInput) { in.Reading = domain.VeridianInboxReadingUnknown }},
		{name: "rattrapage en attente après la panne : la relance attend", in: func(in *veridianRetenueInput) {
			in.Reading, in.RefusedSince, in.CatchUpPending = domain.VeridianInboxReadingOK, nil, true
		}, hold: true},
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

// Fausses lectures de l'espace : une relève par espace, rien d'autre.
type rnRefusals map[string]time.Time

func (f rnRefusals) BoxRefusedSince(context.Context, string) (map[string]time.Time, error) {
	return f, nil
}

type rnSyncs map[string]domain.VeridianInboxSync

func (f rnSyncs) InboxSyncs(context.Context, string) (map[string]domain.VeridianInboxSync, error) {
	return f, nil
}

type rnCatchUp bool

func (c rnCatchUp) ReplyBoxCatchUpPending(string, string) bool { return bool(c) }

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

func rnSetup(t *testing.T, enabled bool, refusals rnRefusals, syncs rnSyncs, catchUp rnCatchUp) *fmEnv {
	t.Helper()
	if enabled {
		t.Setenv(veridianRetenueIllisibleEnv, "on")
	} else {
		t.Setenv(veridianRetenueIllisibleEnv, "")
	}
	retenueCache.Lock()
	retenueCache.byWorkspace = map[string]veridianRetenueSnapshot{}
	retenueCache.Unlock()
	SetVeridianRetenueIllisible(refusals, syncs, catchUp)
	t.Cleanup(func() { SetVeridianRetenueIllisible(nil, nil, nil) })
	env := newFMEnv(t)
	env.history.EXPECT().GetByContact(gomock.Any(), "ws-1", gomock.Any(), "lead@example.com", gomock.Any(), 0).
		Return([]*domain.MessageHistory{fmJ0(nil)}, 1, nil).AnyTimes()
	env.autos.EXPECT().GetByID(gomock.Any(), "ws-1", fmAuto).Return(fmAutomation(domain.AutomationStatusLive), nil).AnyTimes()
	return env
}

// Passage de la garde : la relance est reportée (SetNextRetry, aucun essai, aucun envoi) ou laissée partir (aucun appel de file).
func TestVeridianRetenueIllisibleGate(t *testing.T) {
	ok := rnSyncs{"box-1": {LastRunAt: rnAgo(time.Minute), LastOKAt: rnAgo(time.Minute)}}
	cases := []struct {
		name    string
		enabled bool
		refused rnRefusals
		syncs   rnSyncs
		catchUp rnCatchUp
		withBox bool
		entry   *domain.EmailQueueEntry
		hold    bool
	}{
		{name: "refus depuis 8 jours : reportée", enabled: true, withBox: true, refused: rnRefusals{"box-1": rnNow.Add(-8 * 24 * time.Hour)}, syncs: rnSyncs{"box-1": rnRefusedSync(8 * 24 * time.Hour)}, hold: true},
		{name: "refus depuis 2 h : reportée", enabled: true, withBox: true, refused: rnRefusals{"box-1": rnNow.Add(-2 * time.Hour)}, syncs: rnSyncs{"box-1": rnRefusedSync(2 * time.Hour)}, hold: true},
		{name: "coupure d'une minute : part", enabled: true, withBox: true, refused: rnRefusals{"box-1": rnNow.Add(-time.Minute)}, syncs: rnSyncs{"box-1": rnRefusedSync(time.Hour)}},
		{name: "réglage éteint : part", enabled: false, withBox: true, refused: rnRefusals{"box-1": rnNow.Add(-8 * 24 * time.Hour)}, syncs: rnSyncs{"box-1": rnRefusedSync(8 * 24 * time.Hour)}},
		{name: "boîte saine : part", enabled: true, withBox: true, syncs: ok},
		{name: "rattrapage en cours : reportée", enabled: true, withBox: true, syncs: ok, catchUp: true, hold: true},
		{name: "sans boîte de réponses : part", enabled: true, withBox: false, refused: rnRefusals{"box-1": rnNow.Add(-8 * 24 * time.Hour)}, syncs: rnSyncs{"box-1": rnRefusedSync(8 * 24 * time.Hour)}},
		{name: "premier contact : part", enabled: true, withBox: true, refused: rnRefusals{"box-1": rnNow.Add(-8 * 24 * time.Hour)}, syncs: rnSyncs{"box-1": rnRefusedSync(8 * 24 * time.Hour)},
			entry: &domain.EmailQueueEntry{ID: "q-1", SourceType: domain.EmailQueueSourceAutomation, SourceID: fmAuto, ContactEmail: "lead@example.com", MessageID: "ws-1_j0", NodeID: "j0a", TemplateID: "tpl-a", IntegrationID: "int-1"}},
		{name: "mail écrit à la main : part", enabled: true, withBox: true, refused: rnRefusals{"box-1": rnNow.Add(-8 * 24 * time.Hour)}, syncs: rnSyncs{"box-1": rnRefusedSync(8 * 24 * time.Hour)},
			entry: &domain.EmailQueueEntry{ID: "q-1", SourceType: domain.EmailQueueSourceAutomation, SourceID: fmAuto, ContactEmail: "lead@example.com", MessageID: "ws-1_manuel", TemplateID: "tpl-manuel", IntegrationID: "int-1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := rnSetup(t, c.enabled, c.refused, c.syncs, c.catchUp)
			ws := rnWorkspace(c.withBox)
			entry := c.entry
			if entry == nil {
				entry = fmEntry("j4", "tpl-relance")
			}
			if c.hold {
				env.queue.EXPECT().SetNextRetry(gomock.Any(), "ws-1", "q-1", gomock.Any()).Return(nil).Times(1)
			}
			// Aucun autre appel de file : ni essai usé, ni expéditeur choisi.
			require.Equal(t, !c.hold, env.worker.veridianRetenueIllisibleGate(ws, entry))
		})
	}
}

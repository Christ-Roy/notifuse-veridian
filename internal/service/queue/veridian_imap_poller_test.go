package queue

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- Fakes for the IMAP client/dialer abstraction ---

type fakeIMAPClient struct {
	uidValidity uint32
	messages    []*domain.VeridianIMAPMessage
	fetchErr    error // échec de la recherche (comme l'ancien FetchSince)
	fetchUIDErr error // échec du rapatriement des corps
	fetched     []uint32
	closed      bool
}

func (c *fakeIMAPClient) UIDValidity() uint32 { return c.uidValidity }
func (c *fakeIMAPClient) SearchSince(ctx context.Context, since time.Time) ([]uint32, error) {
	if c.fetchErr != nil {
		return nil, c.fetchErr
	}
	uids := make([]uint32, 0, len(c.messages))
	for _, m := range c.messages {
		uids = append(uids, m.UID)
	}
	return uids, nil
}
func (c *fakeIMAPClient) FetchUIDs(ctx context.Context, uids []uint32) ([]*domain.VeridianIMAPMessage, error) {
	if c.fetchUIDErr != nil {
		return nil, c.fetchUIDErr
	}
	want := make(map[uint32]bool, len(uids))
	for _, u := range uids {
		want[u] = true
	}
	out := []*domain.VeridianIMAPMessage{}
	for _, m := range c.messages {
		if want[m.UID] {
			c.fetched = append(c.fetched, m.UID)
			out = append(out, m)
		}
	}
	return out, nil
}
func (c *fakeIMAPClient) Close() error { c.closed = true; return nil }

type fakeIMAPDialer struct {
	client       *fakeIMAPClient
	dialErr      error
	dialCount    int
	lastSettings *domain.IMAPSettings
}

func (d *fakeIMAPDialer) Dial(ctx context.Context, settings *domain.IMAPSettings) (veridianIMAPClient, error) {
	d.dialCount++
	d.lastSettings = settings
	if d.dialErr != nil {
		return nil, d.dialErr
	}
	return d.client, nil
}

// recordingConsumer records every message it receives.
type recordingConsumer struct {
	name      string
	mu        sync.Mutex
	received  []*domain.VeridianIMAPMessage
	returnErr error
	panicNow  bool
}

func (c *recordingConsumer) Name() string { return c.name }
func (c *recordingConsumer) OnNewMessage(msg *domain.VeridianIMAPMessage) error {
	c.mu.Lock()
	c.received = append(c.received, msg)
	c.mu.Unlock()
	if c.panicNow {
		panic("boom")
	}
	return c.returnErr
}
func (c *recordingConsumer) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.received)
}

func newTestLogger(ctrl *gomock.Controller) *pkgmocks.MockLogger {
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Debug(gomock.Any()).AnyTimes()
	log.EXPECT().Info(gomock.Any()).AnyTimes()
	log.EXPECT().Warn(gomock.Any()).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	return log
}

func imapIntegrationWorkspace(wsID, integrationID string, settings *domain.IMAPSettings) *domain.Workspace {
	return &domain.Workspace{
		ID: wsID,
		Integrations: domain.Integrations{
			{ID: integrationID, Name: "Bounce box", Type: domain.IntegrationTypeIMAP, IMAPSettings: settings},
		},
	}
}

func validIMAPSettings() *domain.IMAPSettings {
	return &domain.IMAPSettings{
		Host: "imap.example.com", Port: 993, Username: "u",
		Password: "decrypted-pass", UseTLS: true, Folder: "INBOX",
	}
}

func TestVeridianIMAPPoller_RegisterConsumer(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	p := NewVeridianIMAPPollerService(
		mocks.NewMockWorkspaceRepository(ctrl),
		mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl),
		log, 0, 0,
	)

	c1 := &recordingConsumer{name: "bounce-loop"}
	c2 := &recordingConsumer{name: "stop-on-reply"}
	p.RegisterConsumer(c1)
	p.RegisterConsumer(c2)
	p.RegisterConsumer(nil) // ignored

	assert.Len(t, p.snapshotConsumers(), 2)

	// Re-registering same Name replaces, not appends.
	c1bis := &recordingConsumer{name: "bounce-loop"}
	p.RegisterConsumer(c1bis)
	assert.Len(t, p.snapshotConsumers(), 2)
}

func TestVeridianIMAPPoller_DispatchesNewMessages(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)

	settings := validIMAPSettings()
	ws := imapIntegrationWorkspace("ws1", "int1", settings)
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)

	msgs := []*domain.VeridianIMAPMessage{
		{UID: 10, Subject: "bounce 1"},
		{UID: 11, Subject: "reply 1"},
	}
	dialer := &fakeIMAPDialer{client: &fakeIMAPClient{uidValidity: 42, messages: msgs}}

	// All UIDs are unseen → both dispatched, then both marked seen.
	uidRepo.EXPECT().
		FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(42), []uint32{10, 11}).
		Return([]uint32{10, 11}, nil)
	uidRepo.EXPECT().
		MarkSeen(gomock.Any(), "ws1", "int1", "INBOX", uint32(42), []uint32{10, 11}).
		Return(nil)

	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = dialer

	consumer := &recordingConsumer{name: "bounce-loop"}
	p.RegisterConsumer(consumer)

	p.runOnce(context.Background())

	require.Equal(t, 2, consumer.count())
	// Context (workspace/integration) is enriched on dispatch.
	assert.Equal(t, "ws1", consumer.received[0].WorkspaceID)
	assert.Equal(t, "int1", consumer.received[0].IntegrationID)
	assert.True(t, dialer.client.closed, "client must be closed after poll")
}

func TestVeridianIMAPPoller_IdempotentSkipsSeenUIDs(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)

	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)

	msgs := []*domain.VeridianIMAPMessage{
		{UID: 10}, {UID: 11}, {UID: 12},
	}
	dialer := &fakeIMAPDialer{client: &fakeIMAPClient{uidValidity: 7, messages: msgs}}

	// UID 11 already seen → only 10 and 12 are dispatched & marked.
	uidRepo.EXPECT().
		FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(7), []uint32{10, 11, 12}).
		Return([]uint32{10, 12}, nil)
	uidRepo.EXPECT().
		MarkSeen(gomock.Any(), "ws1", "int1", "INBOX", uint32(7), []uint32{10, 12}).
		Return(nil)

	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = dialer
	consumer := &recordingConsumer{name: "c"}
	p.RegisterConsumer(consumer)

	p.runOnce(context.Background())

	require.Equal(t, 2, consumer.count())
	got := []uint32{consumer.received[0].UID, consumer.received[1].UID}
	assert.ElementsMatch(t, []uint32{10, 12}, got)
}

func TestVeridianIMAPPoller_NoUnseenSkipsMarkSeen(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)

	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)

	dialer := &fakeIMAPDialer{client: &fakeIMAPClient{uidValidity: 1, messages: []*domain.VeridianIMAPMessage{{UID: 10}}}}
	uidRepo.EXPECT().FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(1), []uint32{10}).Return([]uint32{}, nil)
	// MarkSeen must NOT be called when nothing is unseen.

	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = dialer
	consumer := &recordingConsumer{name: "c"}
	p.RegisterConsumer(consumer)

	p.runOnce(context.Background())
	assert.Equal(t, 0, consumer.count())
}

func TestVeridianIMAPPoller_DialFailureIsBestEffort(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)

	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)

	dialer := &fakeIMAPDialer{dialErr: errors.New("connection refused")}
	// No repo calls expected — dial failed before any fetch.

	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = dialer
	consumer := &recordingConsumer{name: "c"}
	p.RegisterConsumer(consumer)

	// Must not panic, must not call consumer.
	assert.NotPanics(t, func() { p.runOnce(context.Background()) })
	assert.Equal(t, 0, consumer.count())
}

func TestVeridianIMAPPoller_FetchFailureIsBestEffort(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)

	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)

	client := &fakeIMAPClient{uidValidity: 1, fetchErr: errors.New("fetch boom")}
	dialer := &fakeIMAPDialer{client: client}

	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = dialer
	consumer := &recordingConsumer{name: "c"}
	p.RegisterConsumer(consumer)

	assert.NotPanics(t, func() { p.runOnce(context.Background()) })
	assert.Equal(t, 0, consumer.count())
	assert.True(t, client.closed, "client closed even on fetch error")
}

func TestVeridianIMAPPoller_FilterUnseenErrorSkipsBox(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)

	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)

	dialer := &fakeIMAPDialer{client: &fakeIMAPClient{uidValidity: 1, messages: []*domain.VeridianIMAPMessage{{UID: 5}}}}
	uidRepo.EXPECT().FilterUnseen(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, errors.New("db down"))
	// MarkSeen must NOT be called when filter fails (skip to avoid double-dispatch).

	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = dialer
	consumer := &recordingConsumer{name: "c"}
	p.RegisterConsumer(consumer)

	p.runOnce(context.Background())
	assert.Equal(t, 0, consumer.count())
}

func TestVeridianIMAPPoller_ConsumerPanicIsolated(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)

	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)

	dialer := &fakeIMAPDialer{client: &fakeIMAPClient{uidValidity: 1, messages: []*domain.VeridianIMAPMessage{{UID: 5}}}}
	uidRepo.EXPECT().FilterUnseen(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]uint32{5}, nil)
	// The panic is isolated so other consumers still run, but the UID remains
	// unseen because one required consumer did not complete.

	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = dialer
	panicker := &recordingConsumer{name: "bad", panicNow: true}
	good := &recordingConsumer{name: "good"}
	p.RegisterConsumer(panicker)
	p.RegisterConsumer(good)

	assert.NotPanics(t, func() { p.runOnce(context.Background()) })
	// The good consumer still received the message despite the panicker.
	assert.Equal(t, 1, good.count())
}

func TestVeridianIMAPPoller_ConsumerErrorLeavesUIDUnseen(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)

	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)

	dialer := &fakeIMAPDialer{client: &fakeIMAPClient{uidValidity: 1, messages: []*domain.VeridianIMAPMessage{{UID: 9}}}}
	uidRepo.EXPECT().FilterUnseen(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]uint32{9}, nil)
	// MarkSeen must not be called: the durable business write failed and the UID
	// must be retried on the next poll.

	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = dialer
	consumer := &recordingConsumer{name: "c", returnErr: errors.New("metier error")}
	p.RegisterConsumer(consumer)

	p.runOnce(context.Background())
	assert.Equal(t, 1, consumer.count(), "message dispatched")
}

func TestVeridianIMAPPoller_SkipsNonIMAPIntegrations(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)

	ws := &domain.Workspace{
		ID: "ws1",
		Integrations: domain.Integrations{
			{ID: "email1", Name: "SMTP", Type: domain.IntegrationTypeEmail},
			{ID: "imapNoSettings", Name: "broken", Type: domain.IntegrationTypeIMAP, IMAPSettings: nil},
		},
	}
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)

	dialer := &fakeIMAPDialer{client: &fakeIMAPClient{}}
	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = dialer

	p.runOnce(context.Background())
	assert.Equal(t, 0, dialer.dialCount, "no dial for email integration or imap-without-settings")
}

func TestVeridianIMAPPoller_ListErrorIsBestEffort(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
	wsRepo.EXPECT().List(gomock.Any()).Return(nil, errors.New("list down"))

	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	assert.NotPanics(t, func() { p.runOnce(context.Background()) })
}

func TestVeridianIMAPPoller_DueForPoll(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	p := NewVeridianIMAPPollerService(
		mocks.NewMockWorkspaceRepository(ctrl),
		mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl),
		log, 0, 0,
	)
	settings := &domain.IMAPSettings{PollingIntervalSeconds: 120}
	now := time.Now().UTC()

	// Never polled → due.
	assert.True(t, p.dueForPoll("ws1", "int1", settings, now))

	// Just polled → not due before interval.
	p.setLastPolled("ws1", "int1", now)
	assert.False(t, p.dueForPoll("ws1", "int1", settings, now.Add(60*time.Second)))

	// After interval elapsed → due again.
	assert.True(t, p.dueForPoll("ws1", "int1", settings, now.Add(121*time.Second)))
}

func TestVeridianIMAPPoller_StartNoopWhenDepsNil(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	// Nil uidSeenRepo → Start is a no-op (no goroutine work, no panic).
	p := NewVeridianIMAPPollerService(nil, nil, log, 0, 0)
	assert.NotPanics(t, func() { p.Start(context.Background()) })
}

func TestVeridianIMAPPoller_StartNoopWhenNoConsumer(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	// Deps present but NO consumer registered → Start must not launch a polling
	// goroutine (no List call, ever). We assert the workspace repo is never hit:
	// the mock has no EXPECT, so any call would fail the test.
	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)

	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, time.Millisecond, 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	assert.NotPanics(t, func() { p.Start(ctx) })
	// Give a hypothetical goroutine time to (wrongly) fire; none should exist.
	time.Sleep(20 * time.Millisecond)
}

func TestNewVeridianIMAPPollerService_Defaults(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)

	p := NewVeridianIMAPPollerService(
		mocks.NewMockWorkspaceRepository(ctrl),
		mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl),
		log, 0, 0,
	)
	assert.Equal(t, defaultIMAPTickInterval, p.tickInterval)
	assert.Equal(t, defaultIMAPLookbackWindow, p.lookbackWindow)
	assert.NotNil(t, p.dialer)
}

// La boîte unifiée (L1) est prévenue à chaque passage : l'historique une fois par workspace, puis chaque boîte.
func TestVeridianIMAPPoller_CallsMailboxSyncer(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)
	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)

	ws := &domain.Workspace{ID: "ws1", Integrations: domain.Integrations{
		{ID: "box1", Type: domain.IntegrationTypeIMAP, IMAPSettings: validIMAPSettings()},
		{ID: "smtp1", Type: domain.IntegrationTypeEmail},
		{ID: "box2", Type: domain.IntegrationTypeIMAP, IMAPSettings: validIMAPSettings()},
	}}
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)
	uidRepo.EXPECT().FilterUnseen(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()

	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = &fakeIMAPDialer{client: &fakeIMAPClient{uidValidity: 1, messages: []*domain.VeridianIMAPMessage{{UID: 1}}}}
	syn := &recordingSyncer{}
	p.RegisterMailboxSyncer(syn)

	p.runOnce(context.Background())

	assert.Equal(t, []string{"ws1"}, syn.workspace, "l'historique se reprend une seule fois par workspace")
	assert.Equal(t, []string{"ws1/box1", "ws1/box2"}, syn.boxes, "chaque boîte IMAP, jamais un profil SMTP")
}

// 23/12/2026 (sirpe, Gmail) : les corps déjà vus ne se rapatrient plus. Seuls les UID neufs
// passent au FETCH ; avant, 500 corps de 7 jours partaient à chaque cycle et épuisaient les 60 s.
func TestVeridianIMAPPoller_FetchesOnlyUnseenBodies(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)
	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)
	client := &fakeIMAPClient{uidValidity: 7, messages: []*domain.VeridianIMAPMessage{{UID: 10}, {UID: 11}, {UID: 12}}}
	uidRepo.EXPECT().FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(7), []uint32{10, 11, 12}).Return([]uint32{12}, nil)
	uidRepo.EXPECT().MarkSeen(gomock.Any(), "ws1", "int1", "INBOX", uint32(7), []uint32{12}).Return(nil)
	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = &fakeIMAPDialer{client: client}
	p.RegisterConsumer(&recordingConsumer{name: "c"})
	p.runOnce(context.Background())
	assert.Equal(t, []uint32{12}, client.fetched, "seul l'UID neuf est rapatrié")
}

// Un retard plus grand que le lot se rattrape par les plus anciens, un lot par cycle.
func TestVeridianIMAPPoller_BacklogOldestFirstInBatches(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)
	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)
	n := maxIMAPMessagesPerPoll + 30
	msgs := make([]*domain.VeridianIMAPMessage, 0, n)
	all := make([]uint32, 0, n)
	for i := 0; i < n; i++ {
		msgs = append(msgs, &domain.VeridianIMAPMessage{UID: uint32(1000 + i)})
		all = append(all, uint32(1000+i))
	}
	client := &fakeIMAPClient{uidValidity: 7, messages: msgs}
	uidRepo.EXPECT().FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(7), all).Return(all, nil)
	uidRepo.EXPECT().MarkSeen(gomock.Any(), "ws1", "int1", "INBOX", uint32(7), all[:maxIMAPMessagesPerPoll]).Return(nil)
	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = &fakeIMAPDialer{client: client}
	p.RegisterConsumer(&recordingConsumer{name: "c"})
	p.runOnce(context.Background())
	require.Len(t, client.fetched, maxIMAPMessagesPerPoll)
	assert.Equal(t, uint32(1000), client.fetched[0], "les plus anciens d'abord")
}

// Un rapatriement en échec ne marque rien : les UID restent à traiter au cycle suivant.
func TestVeridianIMAPPoller_FetchUIDsFailureMarksNothing(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)
	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)
	client := &fakeIMAPClient{uidValidity: 7, messages: []*domain.VeridianIMAPMessage{{UID: 10}}, fetchUIDErr: errors.New("imap fetch: unexpected EOF")}
	uidRepo.EXPECT().FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(7), []uint32{10}).Return([]uint32{10}, nil)
	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = &fakeIMAPDialer{client: client}
	c := &recordingConsumer{name: "c"}
	p.RegisterConsumer(c)
	p.runOnce(context.Background())
	assert.Equal(t, 0, c.count())
}

// 23/12/2026 (sirpe, 14:23:53Z) : l'écart des UID vus a son propre budget, il ne vit plus sur le reste du budget IMAP
// de la boîte (60 s). Le contexte reçu par FilterUnseen expire au plus tard dans imapFilterUnseenTimeout.
func TestVeridianIMAPPoller_FilterUnseenOwnTimeout(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)
	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil)
	client := &fakeIMAPClient{uidValidity: 7, messages: []*domain.VeridianIMAPMessage{{UID: 10}}}
	var deadline time.Time
	uidRepo.EXPECT().FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(7), []uint32{10}).
		DoAndReturn(func(ctx context.Context, _, _, _ string, _ uint32, _ []uint32) ([]uint32, error) {
			deadline, _ = ctx.Deadline()
			return nil, nil
		})
	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = &fakeIMAPDialer{client: client}
	p.RegisterConsumer(&recordingConsumer{name: "c"})
	before := time.Now()
	p.runOnce(context.Background())
	require.False(t, deadline.IsZero(), "FilterUnseen doit recevoir un délai")
	assert.LessOrEqual(t, deadline.Sub(before), imapFilterUnseenTimeout+time.Second, "budget propre, pas le reste des 60 s de la boîte")
}

// 23/12/2026 : la relève à la demande (avant une relance) relève une boîte pas relevée depuis maxAge, et saute celle
// qui vient de l'être (une rafale de relances ne relève pas la boîte à chaque envoi).
func TestVeridianIMAPPoller_PollWorkspaceNowRespectsMaxAge(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)
	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	wsRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(ws, nil).Times(2)
	dialer := &fakeIMAPDialer{client: &fakeIMAPClient{uidValidity: 7}}
	p := NewVeridianIMAPPollerService(wsRepo, uidRepo, log, 0, 0)
	p.dialer = dialer
	p.RegisterConsumer(&recordingConsumer{name: "c"})

	require.NoError(t, p.PollWorkspaceNow(context.Background(), "ws1", 30*time.Second))
	assert.Equal(t, 1, dialer.dialCount, "boîte jamais relevée : relevée tout de suite")
	require.NoError(t, p.PollWorkspaceNow(context.Background(), "ws1", 30*time.Second))
	assert.Equal(t, 1, dialer.dialCount, "boîte relevée à l'instant : sautée")
}

// boiteDatee ne rend que les messages reçus depuis la date demandée, comme un vrai serveur.
type boiteDatee struct {
	*fakeIMAPClient
	recus map[uint32]time.Time
}

func (b *boiteDatee) SearchSince(_ context.Context, since time.Time) ([]uint32, error) {
	var out []uint32
	for u := uint32(1); int(u) <= len(b.recus); u++ {
		if !b.recus[u].Before(since) {
			out = append(out, u)
		}
	}
	return out, nil
}

type composeur struct{ client veridianIMAPClient }

func (c composeur) Dial(context.Context, *domain.IMAPSettings) (veridianIMAPClient, error) {
	return c.client, nil
}

// La boîte d'un client, coupée 44 jours : tout ce qui est arrivé pendant la panne est traité, même en plusieurs lots.
func TestVeridianIMAPPoller_RattrapeUneBoiteCoupeeSixSemaines(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	wsRepo := mocks.NewMockWorkspaceRepository(ctrl)
	wsRepo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())}, nil).AnyTimes()

	coupure := time.Now().Add(-44 * 24 * time.Hour)
	repo := &uidVus{vus: map[uint32]time.Time{1: coupure.Add(-48 * time.Hour), 2: coupure}}
	boite := &boiteDatee{fakeIMAPClient: &fakeIMAPClient{uidValidity: 7}, recus: map[uint32]time.Time{}}
	pendant := maxIMAPMessagesPerPoll*2 + 10
	for u := uint32(1); int(u) <= pendant+2; u++ {
		recu := coupure.Add(time.Duration(u) * time.Hour)
		if u <= 2 {
			recu = repo.vus[u]
		}
		boite.recus[u] = recu
		boite.messages = append(boite.messages, &domain.VeridianIMAPMessage{UID: u})
	}
	recu := &recordingConsumer{name: "reponses"}
	p := NewVeridianIMAPPollerService(wsRepo, repo, newTestLogger(ctrl), 0, 0)
	p.dialer = composeur{boite}
	p.RegisterConsumer(recu)
	for i := 0; i < 4; i++ {
		p.lastPolledAt = map[string]time.Time{}
		p.runOnce(context.Background())
	}
	require.Equal(t, pendant, recu.count(), "chaque message de la panne est traité, une seule fois")
}

// Un réglage enregistré relance la relève au tour suivant, sans attendre l'intervalle de la boîte ; sinon l'intervalle tient.
func TestPoller_NouveauReglageReleveToutDeSuite(t *testing.T) {
	b := newGateBench(t)
	b.p.runOnce(context.Background())
	b.p.runOnce(context.Background())
	require.Equal(t, 1, b.dialer.dialCount, "deux minutes entre deux passages")
	box := &b.ws.Integrations[0]
	for i, change := range []func(){
		func() { box.IMAPSettings.Password = "nouveau" },
		func() { box.IMAPSettings.Host = "imap.autre.com" },
		func() { box.UpdatedAt = time.Now() }, // enregistré de nouveau, même mot de passe
	} {
		change()
		b.p.runOnce(context.Background())
		b.p.runOnce(context.Background())
		require.Equal(t, i+2, b.dialer.dialCount)
	}
}

// Faux store de l'attente de rattrapage (V114) : ce que la table durable porte, sans base.
type fakeCatchUp struct {
	pending map[string]time.Time
	cleared int
}

func (f *fakeCatchUp) BoxesAwaitingCatchUp(context.Context, string) (map[string]time.Time, error) {
	return f.pending, nil
}

func (f *fakeCatchUp) ClearCatchUp(_ context.Context, _, integrationID string) error {
	delete(f.pending, integrationID)
	f.cleared++
	return nil
}

// Le poller : « rattrapé » n'est vrai que si rien de neuf ne reste dans ce que Mail lit et que tout le lot est acquitté.
func TestVeridianIMAPPoller_RattrapageLeveLAttente(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	settings := validIMAPSettings()
	ctx := context.Background()

	newPoller := func(t *testing.T, uidRepo *mocks.MockVeridianIMAPUIDSeenRepository, n int) (*VeridianIMAPPollerService, *fakeIMAPClient, *fakeCatchUp) {
		msgs := make([]*domain.VeridianIMAPMessage, 0, n)
		for i := 1; i <= n; i++ {
			msgs = append(msgs, &domain.VeridianIMAPMessage{UID: uint32(i)})
		}
		client := &fakeIMAPClient{uidValidity: 42, messages: msgs}
		p := NewVeridianIMAPPollerService(mocks.NewMockWorkspaceRepository(ctrl), uidRepo, newTestLogger(ctrl), 0, 0)
		p.dialer = &fakeIMAPDialer{client: client}
		p.RegisterConsumer(&recordingConsumer{name: "reponses"})
		store := &fakeCatchUp{pending: map[string]time.Time{"int1": time.Now().Add(-8 * 24 * time.Hour)}}
		p.RegisterBoxCatchUp(store)
		return p, client, store
	}

	t.Run("boîte relue en entier : l'attente est levée", func(t *testing.T) {
		uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
		uidRepo.EXPECT().FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(42), []uint32{1, 2}).Return([]uint32{1, 2}, nil)
		uidRepo.EXPECT().MarkSeen(gomock.Any(), "ws1", "int1", "INBOX", uint32(42), []uint32{1, 2}).Return(nil)
		p, _, store := newPoller(t, uidRepo, 2)
		require.NoError(t, p.pollBox(ctx, "ws1", "int1", settings))
		require.Equal(t, 1, store.cleared)
		require.NotContains(t, store.pending, "int1")
	})

	t.Run("backlog : un lot ne suffit pas, l'attente reste jusqu'au dernier lot", func(t *testing.T) {
		uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
		all := make([]uint32, 0, 150)
		for i := 1; i <= 150; i++ {
			all = append(all, uint32(i))
		}
		uidRepo.EXPECT().FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(42), gomock.Any()).Return(all, nil)
		uidRepo.EXPECT().FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(42), gomock.Any()).Return(all[100:], nil)
		uidRepo.EXPECT().MarkSeen(gomock.Any(), "ws1", "int1", "INBOX", uint32(42), gomock.Any()).Return(nil).Times(2)
		p, _, store := newPoller(t, uidRepo, 150)
		require.NoError(t, p.pollBox(ctx, "ws1", "int1", settings))
		require.Contains(t, store.pending, "int1", "50 messages restent : pas rattrapé")
		require.NoError(t, p.pollBox(ctx, "ws1", "int1", settings))
		require.NotContains(t, store.pending, "int1", "le dernier lot vide la fenêtre : rattrapé")
	})

	t.Run("recherche en échec : l'attente reste", func(t *testing.T) {
		uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
		p, client, store := newPoller(t, uidRepo, 2)
		client.fetchErr = errors.New("serveur lent")
		require.NoError(t, p.pollBox(ctx, "ws1", "int1", settings))
		require.Contains(t, store.pending, "int1")
	})

	t.Run("filtre des UID en échec : l'attente reste", func(t *testing.T) {
		uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
		uidRepo.EXPECT().FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(42), gomock.Any()).Return(nil, errors.New("base indisponible"))
		p, _, store := newPoller(t, uidRepo, 2)
		require.NoError(t, p.pollBox(ctx, "ws1", "int1", settings))
		require.Contains(t, store.pending, "int1")
	})

	t.Run("dépôt d'un message en échec : l'attente reste", func(t *testing.T) {
		uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
		uidRepo.EXPECT().FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(42), gomock.Any()).Return([]uint32{1}, nil)
		p, _, store := newPoller(t, uidRepo, 1)
		p.consumers = nil
		p.RegisterConsumer(&failingConsumer{})
		require.NoError(t, p.pollBox(ctx, "ws1", "int1", settings))
		require.Contains(t, store.pending, "int1")
	})

	t.Run("rien de neuf : l'attente est levée", func(t *testing.T) {
		uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
		p, _, store := newPoller(t, uidRepo, 0)
		require.NoError(t, p.pollBox(ctx, "ws1", "int1", settings))
		require.NotContains(t, store.pending, "int1")
	})

	t.Run("fenêtre tronquée, rien de neuf dans ce que Mail lit : rattrapée (la retenue ne dure pas pour toujours)", func(t *testing.T) {
		uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
		uidRepo.EXPECT().FilterUnseen(gomock.Any(), "ws1", "int1", "INBOX", uint32(42), gomock.Any()).Return(nil, nil)
		p, client, store := newPoller(t, uidRepo, 0)
		for i := 1; i <= maxIMAPSearchUIDs+1; i++ {
			client.messages = append(client.messages, &domain.VeridianIMAPMessage{UID: uint32(i)})
		}
		require.NoError(t, p.pollBox(ctx, "ws1", "int1", settings))
		require.NotContains(t, store.pending, "int1")
	})

	t.Run("effacement en échec : l'attente reste, la relance attend le cycle suivant", func(t *testing.T) {
		uidRepo := mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)
		p, _, store := newPoller(t, uidRepo, 0)
		p.RegisterBoxCatchUp(&fakeCatchUpEnPanne{fakeCatchUp: store})
		require.NoError(t, p.pollBox(ctx, "ws1", "int1", settings))
		require.Contains(t, store.pending, "int1")
	})
}

// Effacement en panne : l'attente reste en base.
type fakeCatchUpEnPanne struct{ *fakeCatchUp }

func (f *fakeCatchUpEnPanne) ClearCatchUp(context.Context, string, string) error {
	return errors.New("base muette")
}

type failingConsumer struct{}

func (failingConsumer) Name() string { return "en-echec" }

func (failingConsumer) OnNewMessage(*domain.VeridianIMAPMessage) error { return errors.New("refusé") }

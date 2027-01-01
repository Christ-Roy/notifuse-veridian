package queue

import (
	"context"
	"errors"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// fakeGate : le tour de la boîte est venu, ou non.
type fakeGate struct {
	due, wasRefused   bool
	refused, accepted int
}

func (g *fakeGate) Due(context.Context, string, *domain.Integration) (bool, bool) {
	return g.due, g.wasRefused
}
func (g *fakeGate) Refused(context.Context, string, *domain.Integration)  { g.refused++ }
func (g *fakeGate) Accepted(context.Context, string, *domain.Integration) { g.accepted++ }

var errRefused = errors.New("imap login a@exemple.fr: imap: NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)")

type gateBench struct {
	p      *VeridianIMAPPollerService
	ws     *domain.Workspace
	dialer *fakeIMAPDialer
	gate   *fakeGate
	syncer *recordingSyncer
}

func newGateBench(t *testing.T) gateBench {
	t.Helper()
	ctrl := gomock.NewController(t)
	repo := mocks.NewMockWorkspaceRepository(ctrl)
	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())
	repo.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{ws}, nil).AnyTimes()
	repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(ws, nil).AnyTimes()
	b := gateBench{ws: ws, dialer: &fakeIMAPDialer{client: &fakeIMAPClient{uidValidity: 7}}, gate: &fakeGate{due: true}, syncer: &recordingSyncer{}}
	b.p = NewVeridianIMAPPollerService(repo, mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl), newTestLogger(ctrl), 0, 0)
	b.p.dialer = b.dialer
	b.p.RegisterConsumer(&recordingConsumer{name: "c"})
	b.p.RegisterMailboxSyncer(b.syncer)
	b.p.RegisterBoxGate(b.gate)
	return b
}

// Un mot de passe refusé est présenté UNE fois par passage, et le refus arrive à la boîte de réception sans l'identifiant.
func TestRegisterBoxGate_RefusPresenteUneSeuleFois(t *testing.T) {
	b := newGateBench(t)
	b.dialer.dialErr = errRefused
	b.p.runOnce(context.Background())
	require.Equal(t, 1, b.dialer.dialCount)
	require.Equal(t, 1, b.gate.refused)
	require.Zero(t, b.gate.accepted)
	require.Empty(t, b.syncer.boxes, "la boîte de réception ne le présente pas une seconde fois")
	require.Equal(t, []string{"ws1/int1 authentification IMAP: imap: NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)"}, b.syncer.refused)
	require.Equal(t, []string{"ws1"}, b.syncer.workspace, "l'historique envoyé, lui, continue")
}

// Le tour n'est pas venu : ni la boucle ni la relève d'avant relance ne se connectent.
func TestRegisterBoxGate_NiLaBoucleNiLaRelanceNeContournent(t *testing.T) {
	b := newGateBench(t)
	b.gate.due = false
	b.p.runOnce(context.Background())
	require.NoError(t, b.p.PollWorkspaceNow(context.Background(), "ws1", 0))
	require.Zero(t, b.dialer.dialCount)
	require.Empty(t, b.syncer.boxes)
	require.Empty(t, b.syncer.refused)
	require.Equal(t, []string{"ws1"}, b.syncer.workspace)
}

// La relève d'avant relance compte son refus, comme la boucle.
func TestPollWorkspaceNow_CompteLeRefus(t *testing.T) {
	b := newGateBench(t)
	b.dialer.dialErr = errRefused
	require.NoError(t, b.p.PollWorkspaceNow(context.Background(), "ws1", 0))
	require.Equal(t, 1, b.gate.refused)
	require.Len(t, b.syncer.refused, 1)
}

// Une coupure n'espace rien et n'efface rien ; une lecture acceptée remet à zéro, une seule fois.
func TestRegisterBoxGate_CoupureEtLecture(t *testing.T) {
	b := newGateBench(t)
	b.gate.wasRefused = true
	b.dialer.dialErr = errors.New("imap dial imap.example.com:993: i/o timeout")
	b.p.runOnce(context.Background())
	require.Zero(t, b.gate.refused+b.gate.accepted)
	require.Len(t, b.syncer.boxes, 1, "la boîte de réception écrit la panne, comme avant")

	b.dialer.dialErr = nil
	require.NoError(t, b.p.PollWorkspaceNow(context.Background(), "ws1", 0))
	require.Equal(t, 1, b.gate.accepted)
	b.gate.wasRefused = false
	require.NoError(t, b.p.PollWorkspaceNow(context.Background(), "ws1", 0))
	require.Equal(t, 1, b.gate.accepted, "rien à effacer sur une boîte saine")
}

// Mot de passe non déchiffré : rien n'a été présenté, donc rien n'est accepté.
func TestRegisterBoxGate_SansMotDePasseRienNEstAccepte(t *testing.T) {
	b := newGateBench(t)
	b.gate.wasRefused = true
	b.ws.Integrations[0].IMAPSettings.Password = ""
	b.p.runOnce(context.Background())
	require.Zero(t, b.dialer.dialCount+b.gate.accepted+b.gate.refused)
}

func TestRegisterBoxGate_SansModule(t *testing.T) {
	b := newGateBench(t)
	b.p.RegisterBoxGate(nil)
	b.dialer.dialErr = errRefused
	b.p.runOnce(context.Background())
	require.Len(t, b.syncer.refused, 1)
}

// Fiche 134 : seul un refus d'authentification est notifié à la porte (qui pose l'attente durable) ; une coupure ordinaire ne l'est pas.
func TestVeridianBoxGate_RefusAuthentificationEstNotifie(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	ws := imapIntegrationWorkspace("ws1", "int1", validIMAPSettings())

	refus := NewVeridianIMAPPollerService(mocks.NewMockWorkspaceRepository(ctrl), nil, newTestLogger(ctrl), 0, 0)
	refus.dialer = &fakeIMAPDialer{dialErr: errors.New("authentification IMAP: imap: NO LOGIN failed")}
	gateRefus := &fakeGate{due: true}
	refus.RegisterBoxGate(gateRefus)
	refus.pollGated(context.Background(), ws, &ws.Integrations[0])
	require.Equal(t, 1, gateRefus.refused)

	coupure := NewVeridianIMAPPollerService(mocks.NewMockWorkspaceRepository(ctrl), nil, newTestLogger(ctrl), 0, 0)
	coupure.dialer = &fakeIMAPDialer{dialErr: errors.New("coupure")}
	gateCoupure := &fakeGate{due: true}
	coupure.RegisterBoxGate(gateCoupure)
	coupure.pollGated(context.Background(), ws, &ws.Integrations[0])
	require.Equal(t, 0, gateCoupure.refused)
}

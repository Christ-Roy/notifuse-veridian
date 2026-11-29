package reconcile

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Table de sélection : chaque écart est classé sûr (réparé sans personne) ou manuel, et la
// classe ne dépend que de l'action et de la cause, jamais de l'ordre ou de la sévérité.
func TestAutoSafe_SelectionTable(t *testing.T) {
	act := func(kind string, params map[string]any) *Action {
		return &Action{Kind: kind, Params: params}
	}
	cases := []struct {
		name string
		f    Finding
		want bool
	}{
		{"rebond ou plainte encore inscrit : sûr", Finding{Check: "statut_coherent", ProposedAction: act(ActionExitContacts, map[string]any{"cause": causeTerminal})}, true},
		{"désinscrit encore inscrit : sûr", Finding{Check: "statut_coherent", ProposedAction: act(ActionExitContacts, map[string]any{"cause": causeUnsub})}, true},
		{"a répondu encore inscrit : manuel (classification de la réponse)", Finding{Check: "statut_coherent", ProposedAction: act(ActionExitContacts, map[string]any{"cause": causeReplied})}, false},
		{"liste d'exclusion repérée à son nom : manuel", Finding{Check: "statut_coherent", ProposedAction: act(ActionExitContacts, map[string]any{"cause": causeExcluded})}, false},
		{"file : désinscrit ou rebond : sûr", Finding{Check: "statut_coherent", ProposedAction: act(ActionCancelQueue, map[string]any{"cause": causeQueueSuppr})}, true},
		{"file : a répondu : manuel", Finding{Check: "statut_coherent", ProposedAction: act(ActionCancelQueue, map[string]any{"cause": causeQueueReplied})}, false},
		{"file : liste d'exclusion : manuel", Finding{Check: "statut_coherent", ProposedAction: act(ActionCancelQueue, map[string]any{"cause": causeQueueExcl})}, false},
		{"file : déjà reçu (remise à zéro voulue possible) : manuel", Finding{Check: "stock", ProposedAction: act(ActionCancelQueue, map[string]any{"cause": causeQueueDup})}, false},
		{"exit sans cause : manuel", Finding{ProposedAction: act(ActionExitContacts, map[string]any{})}, false},
		{"classe par domaine certain : sûr", Finding{Check: "classes", ProposedAction: act(ActionReclassify, map[string]any{"from": "freemail_fr", "to": "orange"})}, true},
		{"compteurs dérivés : sûr", Finding{Check: "compteurs", ProposedAction: act(ActionRecountStats, map[string]any{"automation_id": "seq"})}, true},
		{"rapport de non-remise à rejouer : sûr", Finding{Check: "envoye_livre", ProposedAction: act(ActionReplayBounces, map[string]any{})}, true},
		{"réponse probable à rattacher : manuel", Finding{Check: "reponse_rattachee", ProposedAction: act(ActionLinkReplies, map[string]any{})}, false},
		{"action inconnue : manuel", Finding{ProposedAction: act("inconnue", nil)}, false},
		{"constat sans réparation : manuel (rien à faire)", Finding{Check: "statut_coherent"}, false},
		{"déjà résolu : jamais repris", Finding{Check: "classes", ResolvedAt: ptrTime(), ProposedAction: act(ActionReclassify, nil)}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, AutoSafe(c.f))
		})
	}
}

func ptrTime() *time.Time { t := time.Now(); return &t }

func TestAutoEnabled_KillSwitch(t *testing.T) {
	t.Setenv(AutoEnvOff, "")
	assert.True(t, AutoEnabled(), "sans variable : la boucle tourne")
	t.Setenv(AutoEnvOff, "off")
	assert.False(t, AutoEnabled(), "VERIDIAN_RECONCILE_AUTO=off coupe la boucle")
}

// Un exemplaire qui ne mène pas ne touche à rien : ni liste des espaces, ni réparation.
func TestAutoPlan_GateClosedDoesNothing(t *testing.T) {
	var listed, repaired int
	p := AutoPlan{
		Leads: func() bool { return false },
		Spaces: func(context.Context) ([]string, error) {
			listed++
			return []string{"a", "b"}, nil
		},
		Repair: func(context.Context, string) (AutoResult, error) {
			repaired++
			return AutoResult{}, nil
		},
	}
	p.Pass(context.Background())
	assert.Equal(t, 0, listed, "non-leader : aucun espace listé")
	assert.Equal(t, 0, repaired, "non-leader : aucune réparation")
}

// Un espace en échec n'arrête pas les autres, et chaque espace passe après l'autre (un à la fois).
func TestAutoPlan_FailureOnOneSpaceDoesNotStopOthers(t *testing.T) {
	var mu sync.Mutex
	var order []string
	inFlight, maxInFlight := 0, 0
	p := AutoPlan{
		Leads:  func() bool { return true },
		Spaces: func(context.Context) ([]string, error) { return []string{"a", "b", "c"}, nil },
		Repair: func(_ context.Context, ws string) (AutoResult, error) {
			mu.Lock()
			inFlight++
			if inFlight > maxInFlight {
				maxInFlight = inFlight
			}
			order = append(order, ws)
			mu.Unlock()
			defer func() { mu.Lock(); inFlight--; mu.Unlock() }()
			if ws == "a" {
				return AutoResult{}, errors.New("base injoignable")
			}
			return AutoResult{WorkspaceID: ws, Applied: 1}, nil
		},
	}
	p.Pass(context.Background())
	assert.Equal(t, []string{"a", "b", "c"}, order, "les trois espaces passent malgré l'échec du premier")
	assert.Equal(t, 1, maxInFlight, "concurrence bornée : un espace à la fois")
}

// Leadership perdu entre deux espaces : le passage s'arrête sur place.
func TestAutoPlan_StopsWhenLeadershipIsLost(t *testing.T) {
	leads := true
	var repaired []string
	p := AutoPlan{
		Leads:  func() bool { return leads },
		Spaces: func(context.Context) ([]string, error) { return []string{"a", "b"}, nil },
		Repair: func(_ context.Context, ws string) (AutoResult, error) {
			repaired = append(repaired, ws)
			leads = false
			return AutoResult{}, nil
		},
	}
	p.Pass(context.Background())
	assert.Equal(t, []string{"a"}, repaired, "après la perte du leadership, plus aucun espace n'est repris")
}

// Une liste d'espaces en erreur ne déclenche aucune réparation.
func TestAutoPlan_SpaceListErrorRepairsNothing(t *testing.T) {
	repaired := 0
	p := AutoPlan{
		Leads:  func() bool { return true },
		Spaces: func(context.Context) ([]string, error) { return nil, errors.New("dépôt indisponible") },
		Repair: func(context.Context, string) (AutoResult, error) { repaired++; return AutoResult{}, nil },
	}
	p.Pass(context.Background())
	assert.Zero(t, repaired)
}

// Run s'arrête à l'annulation du contexte, sans passage après.
func TestAutoPlan_RunStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	passes := make(chan struct{}, 10)
	p := AutoPlan{
		Leads:  func() bool { return true },
		Spaces: func(context.Context) ([]string, error) { passes <- struct{}{}; cancel(); return nil, nil },
		Repair: func(context.Context, string) (AutoResult, error) { return AutoResult{}, nil },
		First:  time.Millisecond,
		Every:  time.Hour,
	}
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run ne s'arrête pas à l'annulation")
	}
	require.Len(t, passes, 1, "un seul passage avant l'annulation, pas de second tour d'une heure")
}

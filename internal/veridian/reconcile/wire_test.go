package reconcile

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// incompleteHost : hôte d'un assemblage de test, sans service d'authentification ni dépôt.
type incompleteHost struct {
	platform.Host
	mux *http.ServeMux
}

func (h incompleteHost) Mux() *http.ServeMux                             { return h.mux }
func (h incompleteHost) AuthService() *service.AuthService               { return nil }
func (h incompleteHost) WorkspaceRepository() domain.WorkspaceRepository { return nil }

func capability(t *testing.T) platform.Capability {
	for _, c := range platform.Default.List() {
		if c.Name == "reconcile" {
			return c
		}
	}
	t.Fatal("capacité reconcile non enregistrée")
	return platform.Capability{}
}

func TestWire_IncompleteHostRegistersNothingAndDoesNotFail(t *testing.T) {
	mux := http.NewServeMux()
	require.NoError(t, capability(t).Wire(incompleteHost{mux: mux}), "un hôte incomplet ne doit jamais empêcher le démarrage")
	rec := newRecorder(mux, "POST", "/api/veridian/reconcile.run")
	assert.Equal(t, http.StatusNotFound, rec, "aucune route posée")
}

func TestWire_CapabilityIsNamedReconcile(t *testing.T) {
	assert.Equal(t, "reconcile", capability(t).Name)
	assert.NotNil(t, capability(t).Start, "boucle de fond : passage automatique par le leader (102)")
}

// Un hôte incomplet n'a pas de Service : la boucle ne démarre pas et rend tout de suite.
func TestWire_StartWithoutServiceReturnsAtOnce(t *testing.T) {
	mux := http.NewServeMux()
	require.NoError(t, capability(t).Wire(incompleteHost{mux: mux}))
	done := make(chan error, 1)
	go func() { done <- capability(t).Start(context.Background(), incompleteHost{mux: mux}) }()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Start bloque sans service")
	}
}

func newRecorder(mux *http.ServeMux, method, path string) int {
	req, _ := http.NewRequest(method, path, nil)
	_, pattern := mux.Handler(req)
	if pattern == "" {
		return http.StatusNotFound
	}
	return http.StatusOK
}

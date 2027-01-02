package codesource

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLien_JamaisMort(t *testing.T) {
	ancien := fichier
	t.Cleanup(func() { fichier = ancien })
	fichier = filepath.Join(t.TempDir(), "x.tar.gz")
	t.Setenv(Env, "on")
	require.Empty(t, Lien(), "archive absente")
	require.NoError(t, os.WriteFile(fichier, nil, 0o600))
	require.Empty(t, Lien(), "archive vide")
	require.NoError(t, os.WriteFile(fichier, []byte("archive"), 0o600))
	require.Equal(t, Chemin, Lien())
	t.Setenv(Env, "")
	require.Empty(t, Lien(), "éteint par défaut")
}

func TestServir(t *testing.T) {
	ancien := fichier
	t.Cleanup(func() { fichier = ancien })
	fichier = filepath.Join(t.TempDir(), "x.tar.gz")
	require.NoError(t, os.WriteFile(fichier, []byte("archive"), 0o600))
	for env, code := range map[string]int{"on": 200, "": 404} {
		t.Setenv(Env, env)
		w := httptest.NewRecorder()
		servir(w, httptest.NewRequest("GET", Chemin, nil))
		require.Equal(t, code, w.Code)
		if code == 200 {
			require.Equal(t, "archive", w.Body.String())
			require.Contains(t, w.Header().Get("Content-Disposition"), "notifuse-veridian-")
		}
	}
}

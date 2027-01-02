package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Une capacité s'enregistre à l'import de son paquet. Un module que l'application n'importe pas compile, passe ses propres essais, et n'est pas
// servi : sa route répond 404 (02/01/2027, la route « Lancer » du Hub). Cet essai lit ce que l'application importe vraiment.
func TestVeridianModules_TousImportes(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	require.NoError(t, err)
	importes := map[string]bool{}
	for _, p := range strings.Fields(string(out)) {
		importes[p] = true
	}
	enregistre := regexp.MustCompile(`(?m)^\s*platform\.Register\(`)
	racine, vus := filepath.Join("..", "veridian"), 0
	require.NoError(t, filepath.WalkDir(racine, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		src, err := os.ReadFile(p)
		if err != nil || !enregistre.Match(src) {
			return err
		}
		vus++
		rel, err := filepath.Rel("..", filepath.Dir(p))
		require.NoError(t, err)
		require.True(t, importes["github.com/Notifuse/notifuse/internal/"+filepath.ToSlash(rel)],
			"%s enregistre une capacité que l'application n'importe pas : ajouter internal/app/veridian_mod_*.go", p)
		return nil
	}))
	require.Greater(t, vus, 20, "le contrôle ne voit plus les modules")
}

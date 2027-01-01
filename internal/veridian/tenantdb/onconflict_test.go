package tenantdb

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// tablesCommunes : tables de la base SYSTÈME (ou registre commun) dont la clé n'a pas d'espace. Une table d'espace n'y entre jamais.
var tablesCommunes = map[string]bool{
	"settings": true, "veridian_api_key_grace": true, "veridian_idempotency_keys": true, "veridian_adresse_morte": true,
	"veridian_domaine_piege": true, "veridian_ia_fils": true, "veridian_migrations": true,
}

var (
	cibleColonnes = regexp.MustCompile(`(?i)ON\s+CONFLICT\s*\(([^)]*)\)`)
	insertDans    = regexp.MustCompile("(?i)INSERT\\s+INTO\\s+\"?(\\w+)|\\.Insert\\(\"(\\w+)|INSERT INTO (`)")
	amontFige     = regexp.MustCompile(`internal/migrations/v\d+\.go$`)
)

// ciblesInterdites rend les « ON CONFLICT (colonnes) » d'un source qui ne valent pas sur la base partagée : là-bas la clé
// commence par workspace_id, la requête échouerait (42P10). Écrire ON CONFLICT ON CONSTRAINT <nom>, même nom partout.
func ciblesInterdites(src string) []string {
	var out []string
	for _, m := range cibleColonnes.FindAllStringSubmatchIndex(src, -1) {
		if strings.Contains(src[m[2]:m[3]], "workspace_id") {
			continue
		}
		table := "?"
		if ins := insertDans.FindAllStringSubmatch(src[:m[0]], -1); len(ins) > 0 {
			table = ins[len(ins)-1][1] + ins[len(ins)-1][2]
		}
		if !tablesCommunes[table] {
			out = append(out, table+" : "+src[m[0]:m[1]])
		}
	}
	return out
}

func TestAucuneCibleEnColonnesSurUneTableDEspace(t *testing.T) {
	// La garde se voit d'abord échouer, puis laisser passer ce qui est bon.
	require.Len(t, ciblesInterdites("INSERT INTO contacts (email) VALUES ($1)\n\t\tON CONFLICT (email) DO NOTHING"), 1)
	require.Len(t, ciblesInterdites(`psql.Insert("contact_lists").Suffix("on conflict(email, list_id) DO NOTHING")`), 1)
	require.Len(t, ciblesInterdites("`INSERT INTO ` + Table + ` (a) VALUES (1) ON CONFLICT (a) DO NOTHING`"), 1)
	require.Empty(t, ciblesInterdites("INSERT INTO settings (key) VALUES ($1) ON CONFLICT (key) DO NOTHING"))
	require.Empty(t, ciblesInterdites("INSERT INTO contacts (email) VALUES ($1) ON CONFLICT ON CONSTRAINT contacts_pkey DO NOTHING"))
	require.Empty(t, ciblesInterdites("INSERT INTO x (a) VALUES ($1) ON CONFLICT (workspace_id, a) DO NOTHING"))

	vus := 0
	racine := filepath.Join("..", "..", "..")
	for _, d := range []string{"internal", "pkg", "cmd"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(racine, d), func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || amontFige.MatchString(filepath.ToSlash(p)) {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			vus++
			for _, c := range ciblesInterdites(string(b)) {
				t.Errorf("%s : %s\n  sur la base partagée cette clé commence par workspace_id : écrire ON CONFLICT ON CONSTRAINT <nom> (fiche 119)", p, c)
			}
			return nil
		}))
	}
	require.Greater(t, vus, 500, "la garde a lu le code")
}

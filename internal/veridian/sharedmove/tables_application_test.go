package sharedmove

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// Les autres essais posent eux-mêmes les tables de l'outil : ils sont verts même si l'application ne les crée jamais, ce qui était le cas
// le 02/01/2027. Ici, la base système ne porte que ce que les migrations de l'application posent.
func TestTablesPoseesParLApplication(t *testing.T) {
	var poses []string
	sys := testpg.System(t, func(db *sql.DB) error {
		for _, s := range veridianmig.Default.List() {
			if s.Number != 108 && s.Number != 115 {
				continue
			}
			for _, q := range s.System {
				if _, err := db.Exec(q); err != nil {
					return err
				}
				if s.Number == 115 {
					poses = append(poses, q)
				}
			}
		}
		return nil
	})
	require.Equal(t, append(append([]string{}, BailStatements...), RetourStatements...), poses, "le texte de l'outil et celui de la migration divergent")

	ctx := context.Background()
	connu, err := sharedspace.Erase(ctx, sys, "ordinaire")
	require.NoError(t, err, "supprimer un espace qui a sa base à lui")
	require.False(t, connu, "il doit ensuite perdre sa base, comme avant")

	leves, err := LeverGelsExpires(ctx, sys, func(string) (*sql.DB, error) { t.Fatal("aucun bail : rien à ouvrir"); return nil, nil })
	require.NoError(t, err, "l'entretien de chaque minute")
	require.Empty(t, leves)

	_, err = sys.Exec(`INSERT INTO veridian_espace_residu (workspace_id, lignes) VALUES ('ramene', 3)`)
	require.NoError(t, err)
	connu, err = sharedspace.Erase(ctx, sys, "ramene")
	require.NoError(t, err)
	require.True(t, connu, "un espace ramené garde des lignes dans la base partagée : elles sont marquées à effacer")
}

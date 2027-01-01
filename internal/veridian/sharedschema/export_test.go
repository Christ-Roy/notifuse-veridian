package sharedschema

import (
	"context"
	"database/sql"
	"fmt"
)

// RemplirEspace remplit l'espace ws avec le générateur de la suite, tel quel (loadTables et generator, sans renommage).
// db : la base où lire le catalogue. door(ws) : la porte par laquelle chaque ligne entre (base partagée par le rôle de
// déplacement, ou base dédiée). Rend le nombre de tables remplies ; au premier échec, l'erreur nomme la table.
// Exporté seulement pour les tests (fichier _test.go) : les suites d'autres paquets l'importent via le paquet de test.
func RemplirEspace(ctx context.Context, db *sql.DB, door func(ws string) *sql.DB, ws string) (int, error) {
	all, byName, err := loadTables(ctx, db)
	if err != nil {
		return 0, err
	}
	g := &generator{door: door, tabs: byName, rows: map[string]map[string]string{}, busy: map[string]bool{}, idx: map[string]int{}}
	n := 0
	for _, t := range all {
		if _, err := g.ensure(ctx, ws, t); err != nil {
			return n, fmt.Errorf("%s : %w", t.name, err)
		}
		n++
	}
	return n, nil
}

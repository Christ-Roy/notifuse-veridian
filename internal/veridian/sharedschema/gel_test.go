package sharedschema

import (
	"context"
	"database/sql"
	"testing"
)

// Le déclencheur de gel est posé sur chaque table d'espace par la transformation, et le catalogue le voit disparaître :
// une table dont on retire le déclencheur apparaît dans SansGel (et fait rougir la conformité).
func TestGelPoseSurChaqueTableDEspace(t *testing.T) {
	ctx := context.Background()
	e := newSharedBase(t)
	defer e.cleanup()
	execOwner(t, e, `CREATE TABLE gel_alpha (workspace_id TEXT NOT NULL, id INT, PRIMARY KEY (workspace_id, id))`)
	execOwner(t, e, `CREATE TABLE gel_beta (workspace_id TEXT NOT NULL, id INT, PRIMARY KEY (workspace_id, id))`)
	if _, err := Transform(ctx, e.owner); err != nil {
		t.Fatalf("transformation : %v", err)
	}
	sans, err := SansGel(ctx, e.owner)
	if err != nil {
		t.Fatalf("catalogue du gel : %v", err)
	}
	if len(sans) != 0 {
		t.Fatalf("tables d'espace sans gel après transformation : %v", sans)
	}

	// Sabotage : on retire le déclencheur d'une seule table ; le catalogue doit la nommer, et elle seule.
	execOwner(t, e, `DROP TRIGGER veridian_gel_gel_beta ON gel_beta`)
	sans, err = SansGel(ctx, e.owner)
	if err != nil {
		t.Fatalf("catalogue du gel : %v", err)
	}
	if len(sans) != 1 || sans[0] != "gel_beta" {
		t.Fatalf("SansGel doit nommer seulement gel_beta, obtenu %v", sans)
	}
}

// Le rôle applicatif lit la ligne de gel de SON espace seulement, et ne peut ni l'écrire ni la supprimer.
func TestGelLectureSeuleParEspace(t *testing.T) {
	ctx := context.Background()
	e := newSharedBase(t)
	defer e.cleanup()
	execOwner(t, e, `CREATE TABLE gel_droits (workspace_id TEXT NOT NULL, id INT, PRIMARY KEY (workspace_id, id))`)
	if _, err := Transform(ctx, e.owner); err != nil {
		t.Fatalf("transformation : %v", err)
	}
	if err := GrantAppRole(ctx, e.owner, e.appRole); err != nil {
		t.Fatalf("droits : %v", err)
	}
	execOwner(t, e, `INSERT INTO `+GelTable+` (workspace_id, outil) VALUES ('ws-a', 'x'), ('ws-b', 'y')`)

	app, err := sql.Open("postgres", e.appDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Close() }()
	tx, err := app.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.workspace_id', 'ws-a', true)`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+GelTable).Scan(&n); err != nil {
		t.Fatalf("lecture de sa ligne : %v", err)
	}
	_ = tx.Rollback()
	if n != 1 {
		t.Fatalf("le rôle applicatif voit %d lignes de gel, attendu 1 (la sienne)", n)
	}
	if _, err := app.ExecContext(ctx, `DELETE FROM `+GelTable); err == nil {
		t.Fatal("le rôle applicatif ne doit pas supprimer une ligne de gel")
	}
	if _, err := app.ExecContext(ctx, `INSERT INTO `+GelTable+` (workspace_id, outil) VALUES ('ws-c', 'z')`); err == nil {
		t.Fatal("le rôle applicatif ne doit pas écrire une ligne de gel")
	}
}

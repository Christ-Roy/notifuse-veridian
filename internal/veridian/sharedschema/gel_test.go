package sharedschema

import (
	"context"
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

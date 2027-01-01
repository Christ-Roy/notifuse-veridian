package opposition

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"testing"
	"time"

	_ "github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/database"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// baseOpposition : base d'espace complète (schéma et migrations réels, dont V111), jetée à la fin.
func baseOpposition(t *testing.T) *sql.DB {
	t.Helper()
	dsn := testpg.DSN(t, "VERIDIAN_OPPOSITION_TEST_DSN")
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("opposition_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(`CREATE DATABASE "` + name + `"`); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	db, err := sql.Open("postgres", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec(`DROP DATABASE "` + name + `" WITH (FORCE)`)
		_ = admin.Close()
	})
	if err := database.InitializeWorkspaceDatabase(db); err != nil {
		t.Fatal(err)
	}
	if _, err := veridianmig.Default.ApplyWorkspace(context.Background(), db, "ws"); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestStore_poseAnnuleRouvre(t *testing.T) {
	db := baseOpposition(t)
	ctx := context.Background()
	at := time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC)

	if ok, err := Active(ctx, db, "a@x.test"); err != nil || ok {
		t.Fatalf("avant pose : actif=%v err=%v", ok, err)
	}
	if posee, err := Record(ctx, db, "a@x.test", "m1", MotifNePlusEcrire, "chiffre-1", at); err != nil || !posee {
		t.Fatalf("pose : posee=%v err=%v", posee, err)
	}
	if ok, _ := Active(ctx, db, "a@x.test"); !ok {
		t.Fatal("après pose : attendu actif")
	}
	// La première opposition gagne : une seconde réponse n'écrase pas la phrase tant que l'opposition est active.
	if posee, _ := Record(ctx, db, "a@x.test", "m2", MotifStopSeul, "chiffre-2", at); posee {
		t.Fatal("une opposition active ne doit pas être remplacée")
	}
	row, _ := Get(ctx, db, "a@x.test")
	if row.SourceMessageID != "m1" || row.PhraseChiffree != "chiffre-1" {
		t.Fatalf("la première opposition doit rester : %+v", row)
	}

	if ok, err := Annuler(ctx, db, "a@x.test", "admin@x.test", at.Add(time.Hour)); err != nil || !ok {
		t.Fatalf("annulation : ok=%v err=%v", ok, err)
	}
	if ok, _ := Active(ctx, db, "a@x.test"); ok {
		t.Fatal("après annulation : attendu inactif")
	}
	row, _ = Get(ctx, db, "a@x.test")
	if row.AnnuleeAt == nil || row.AnnuleePar != "admin@x.test" {
		t.Fatalf("trace d'annulation absente : %+v", row)
	}
	if ok, _ := Annuler(ctx, db, "a@x.test", "admin@x.test", at); ok {
		t.Fatal("annuler deux fois ne doit rien faire")
	}

	// Une NOUVELLE réponse après la levée rouvre le blocage.
	if posee, err := Record(ctx, db, "a@x.test", "m3", MotifDesinscription, "chiffre-3", at.Add(2*time.Hour)); err != nil || !posee {
		t.Fatalf("réouverture : posee=%v err=%v", posee, err)
	}
	if ok, _ := Active(ctx, db, "a@x.test"); !ok {
		t.Fatal("après nouvelle réponse : attendu actif")
	}
}

func TestStore_annulationSansOppositionNeFaitRien(t *testing.T) {
	db := baseOpposition(t)
	if ok, err := Annuler(context.Background(), db, "personne@x.test", "admin@x.test", time.Now()); err != nil || ok {
		t.Fatalf("attendu aucune ligne : ok=%v err=%v", ok, err)
	}
}

func TestConfig_eteintParDefaut(t *testing.T) {
	c, err := ConfigFromEnv(func(string) string { return "" })
	if err != nil || c.Enabled || c.Covers("x") {
		t.Fatalf("par défaut éteint : %+v err=%v", c, err)
	}
}

func TestConfig_exigeLePerimetreEtLaDate(t *testing.T) {
	env := map[string]string{"VERIDIAN_OPPOSITION": "on", "VERIDIAN_OPPOSITION_DEPUIS": "2027-01-15"}
	if c, err := ConfigFromEnv(func(k string) string { return env[k] }); err == nil || c.Enabled {
		t.Fatalf("sans périmètre : doit rester éteint (%+v)", c)
	}
	env["VERIDIAN_OPPOSITION_WORKSPACES"] = "espace-a,clients-*"
	c, err := ConfigFromEnv(func(k string) string { return env[k] })
	if err != nil || !c.Enabled || !c.Covers("espace-a") || !c.Covers("clients-42") || c.Covers("autre") {
		t.Fatalf("périmètre : %+v err=%v", c, err)
	}
	delete(env, "VERIDIAN_OPPOSITION_DEPUIS")
	if c, err := ConfigFromEnv(func(k string) string { return env[k] }); err == nil || c.Enabled {
		t.Fatalf("sans date de départ : doit rester éteint (%+v)", c)
	}
}

package suppression

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/opposition"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// Base d'espace complète (schéma et déclencheurs réels), jetée à la fin.
func workspaceDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := testpg.DSN(t, "VERIDIAN_SUPPRESSION_TEST_DSN")
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	name := fmt.Sprintf("suppression_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + pq.QuoteIdentifier(name))
	require.NoError(t, err)
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	u.Path = "/" + name
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE " + pq.QuoteIdentifier(name) + " WITH (FORCE)")
		_ = admin.Close()
	})
	require.NoError(t, database.InitializeWorkspaceDatabase(db))
	_, err = veridianmig.Default.ApplyWorkspace(context.Background(), db, "ws")
	require.NoError(t, err)
	return db
}

type oneDB struct{ db *sql.DB }

func (o oneDB) GetConnection(context.Context, string) (*sql.DB, error) { return o.db, nil }

// Le cas du 24/12 : rebond dur dans message_history, contact resté « active » sur sa liste.
// Il doit être bloqué ; un rebond temporaire et une adresse saine, non.
func TestChecker_HardBounceAnywhereInWorkspace(t *testing.T) {
	db := workspaceDB(t)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.Exec(q, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO lists (id, name, is_double_optin, is_public, created_at, updated_at) VALUES ('seq','seq',false,false,NOW(),NOW()), ('autre','autre',false,false,NOW(),NOW())`)
	for _, e := range []string{"mort@a.fr", "ailleurs@b.fr", "spam@c.fr", "doux@d.fr", "sain@e.fr"} {
		exec(`INSERT INTO contacts (email, created_at, updated_at) VALUES ($1, NOW(), NOW())`, e)
		exec(`INSERT INTO contact_lists (email, list_id, status) VALUES ($1, 'seq', 'active')`, e)
	}
	exec(`INSERT INTO contact_lists (email, list_id, status) VALUES ('ailleurs@b.fr','autre','bounced')`)
	exec(`INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, bounced_at, bounce_type) VALUES
		('m1','mort@a.fr','t',1,'email','{}',NOW(),'HardBounce'),
		('m2','doux@d.fr','t',1,'email','{}',NOW(),'SoftBounce')`)
	exec(`INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, complained_at) VALUES ('m3','spam@c.fr','t',1,'email','{}',NOW())`)

	c := Checker{WS: oneDB{db}}
	for email, want := range map[string]string{
		"mort@a.fr": "bounced", "ailleurs@b.fr": "bounced", "spam@c.fr": "complained", "doux@d.fr": "", "sain@e.fr": "", "inconnu@f.fr": "",
	} {
		got, err := c.Suppressed(context.Background(), "ws", email)
		require.NoError(t, err, email)
		assert.Equal(t, want, got, email)
	}
}

type liste map[string]string

func (l liste) Morte(_ context.Context, a string) (string, error) {
	if l[a] == "panne" {
		return "", errors.New("base système muette")
	}
	return l[a], nil
}

// Une adresse morte apprise dans un AUTRE espace est arrêtée ici ; une liste illisible bloque et réessaie, elle ne laisse rien passer.
func TestChecker_ListeCommune(t *testing.T) {
	db := workspaceDB(t)
	SetCommon(liste{"morte@a.fr": "boite_inexistante", "piege@a.fr": "piege", "panne@a.fr": "panne"})
	defer SetCommon(nil)
	c := Checker{WS: oneDB{db}}
	for email, want := range map[string]string{"morte@a.fr": "bounced", "piege@a.fr": "bounced", "saine@a.fr": ""} {
		got, err := c.Suppressed(context.Background(), "ws", email)
		require.NoError(t, err)
		assert.Equal(t, want, got, email)
	}
	_, err := c.Suppressed(context.Background(), "ws", "panne@a.fr")
	require.Error(t, err)
	SetCommon(nil)
	got, err := c.Suppressed(context.Background(), "ws", "morte@a.fr")
	require.NoError(t, err)
	assert.Empty(t, got, "sans la liste commune, l'espace seul décide")
}

// Fiche 131 : une opposition active bloque l'envoi (« opposed »), et sa levée ne rend aucune raison.
func TestChecker_oppositionPrimeEtSeLeve(t *testing.T) {
	db := workspaceDB(t)
	ctx := context.Background()
	c := Checker{WS: oneDB{db: db}}
	email := "opposee@example.test"
	if ok, err := opposition.Record(ctx, db, email, "msg-1", opposition.MotifNePlusEcrire, "phrase-chiffree", time.Now()); err != nil || !ok {
		t.Fatalf("pose : ok=%v err=%v", ok, err)
	}
	if got, err := c.Suppressed(ctx, "ws", email); err != nil || got != "opposed" {
		t.Fatalf("attendu opposed, reçu %q err=%v", got, err)
	}
	if ok, err := opposition.Annuler(ctx, db, email, "admin@example.test", time.Now()); err != nil || !ok {
		t.Fatalf("levée : ok=%v err=%v", ok, err)
	}
	if got, err := c.Suppressed(ctx, "ws", email); err != nil || got != "" {
		t.Fatalf("après levée, plus aucune raison attendue : %q err=%v", got, err)
	}
}

// Adresse en majuscules : l'opposition posée en minuscules (lower(contact_email)) bloque aussi la lecture en majuscules.
func TestChecker_oppositionInsensibleALaCasse(t *testing.T) {
	db := workspaceDB(t)
	ctx := context.Background()
	c := Checker{WS: oneDB{db: db}}
	if _, err := opposition.Record(ctx, db, "casse@example.test", "msg-2", opposition.MotifNePlusEcrire, "x", time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Suppressed(ctx, "ws", "Casse@Example.TEST"); err != nil || got != "opposed" {
		t.Fatalf("attendu opposed en majuscules : %q err=%v", got, err)
	}
}

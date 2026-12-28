package veridian_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// V101 sur un vrai PostgreSQL : deux copies qui mettent le même mail d'une étape en file pour le même contact n'en
// laissent qu'un ; les doublons déjà là sont mis de côté, pas supprimés ; un mail déjà envoyé ne bloque pas un retour.
func TestV101_UneEtapeNEntreQuUneFoisEnFile(t *testing.T) {
	db := testpg.System(t, func(db *sql.DB) error { return database.InitializeWorkspaceDatabase(db) })
	ctx := context.Background()
	// Une base neuve naît avec la règle : on la retire pour rejouer l'état d'avant (deux copies, doublons déjà en file).
	_, err := db.Exec(`DROP INDEX IF EXISTS idx_email_queue_automation_step_live`)
	require.NoError(t, err)
	ins := func(id, statut, email, noeud string) error {
		_, err := db.Exec(`INSERT INTO email_queue (id, status, source_type, source_id, integration_id, provider_kind,
			contact_email, message_id, template_id, payload, node_id, created_at)
			VALUES ($1::text, $2, 'automation', 'seq1', 'integ', 'smtp', $3, 'm-'||$1::text, 'tpl', '{}', $4, now() - interval '1 minute' * length($1::text))
			ON CONFLICT DO NOTHING`, id, statut, email, noeud)
		return err
	}
	// Les doublons d'avant la règle (deux copies) : le plus ancien reste.
	require.NoError(t, ins("aaa", "pending", "Jean@x.fr", "j0"))
	require.NoError(t, ins("bb", "pending", "jean@x.fr", "j0"))
	require.NoError(t, ins("c", "sent", "paul@x.fr", "j0"))

	var spec *veridianmig.Spec
	for _, s := range veridianmig.Default.List() {
		if s.Number == 101 {
			s := s
			spec = &s
		}
	}
	require.NotNil(t, spec)
	require.NoError(t, spec.WorkspaceFunc(ctx, "ws", db))
	require.NoError(t, spec.WorkspaceFunc(ctx, "ws", db), "rejouable")

	statut := func(id string) (s, raison string) {
		require.NoError(t, db.QueryRow(`SELECT status, coalesce(defer_reason,'') FROM email_queue WHERE id = $1`, id).Scan(&s, &raison))
		return
	}
	s, _ := statut("aaa")
	assert.Equal(t, "pending", s, "le plus ancien reste")
	s, r := statut("bb")
	assert.Equal(t, "paused", s, "le jumeau est mis de côté, pas supprimé")
	assert.Equal(t, "doublon_deux_copies", r)

	// La seconde copie remet la même étape en file : la base n'en garde qu'une.
	require.NoError(t, ins("d", "pending", "JEAN@x.fr", "j0"))
	var n int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM email_queue WHERE lower(contact_email) = 'jean@x.fr' AND status IN ('pending','processing')`).Scan(&n))
	assert.Equal(t, 1, n, "une étape vivante par contact")
	// Une autre étape du même contact passe ; un mail déjà envoyé ne bloque pas un retour dans l'automatisation.
	require.NoError(t, ins("e", "pending", "jean@x.fr", "j3"))
	require.NoError(t, ins("f", "pending", "paul@x.fr", "j0"))
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM email_queue WHERE id IN ('e','f')`).Scan(&n))
	assert.Equal(t, 2, n)
}

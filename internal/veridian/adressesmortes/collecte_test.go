package adressesmortes

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

type bases map[string]*sql.DB

func (b bases) GetConnection(_ context.Context, ws string) (*sql.DB, error) {
	if b[ws] == nil {
		return nil, errors.New("base illisible")
	}
	return b[ws], nil
}

// Deux espaces : l'un apprend, l'autre est protégé. Parcours entier, avec retour.
func TestWorker_ApprisIciFermeLaBas(t *testing.T) {
	s := baseSysteme(t)
	a, b := baseEspace(t), baseEspace(t)
	ctx := context.Background()
	exec := func(db *sql.DB, q string, args ...any) {
		t.Helper()
		_, err := db.Exec(q, args...)
		require.NoError(t, err)
	}
	rebond := func(email, dsn, brut string) {
		exec(a, `INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, automation_id, sent_at, bounced_at, bounce_type, status_info)
			VALUES ('m-' || $1::text, $1::text, 't', 1, 'email', '{}', 'seq', NOW() - interval '3 days', NOW() - interval '2 days', 'HardBounce', 'Bounce 5.0.0')`, email)
		exec(a, `INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, from_addr, subject, occurred_at, dsn, link, raw_eml)
			VALUES ('d-' || $1::text, 'in', 'bounce_hard', 't-' || $1::text, $1::text, 'mailer-daemon@x.fr', 'Undelivered', NOW(), $2, jsonb_build_object('sent_message_id', 'm-' || $1::text), $3)`, email, dsn, brut)
	}
	rebond("parti@x.fr", `{"code":"5.1.1","diagnostic":"550 5.1.1 <parti@x.fr>: Recipient address rejected: User unknown"}`, "")
	rebond("domaine@x.fr", `{"code":"5.7.1","diagnostic":"554 5.7.1 <domaine@x.fr>: Relay access denied"}`, "Reporting-MTA: dns; relais.veridian.site\nRemote-MTA: dns; mx1.mail.ovh.net\n")
	rebond("relais@x.fr", `{"code":"5.7.1","diagnostic":"554 5.7.1 <relais@x.fr>: Relay access denied"}`, "Reporting-MTA: dns; relais.veridian.site\nRemote-MTA: dns; autre.veridian.site\n")
	rebond("ip@x.fr", `{"code":"5.5.4","diagnostic":"554 5.5.4 Your IP address 1.2.3.4 has a bad reputation"}`, "")
	rebond("vague@x.fr", `{"code":"5.0.0","diagnostic":"550-Requested action not taken: mailbox unavailable"}`, "")
	rebond("redirige@x.fr", `{"code":"5.1.1","diagnostic":"550 5.1.1 User unknown","recipient":"ancienne@ailleurs.fr"}`, "")
	rebond("revenu@x.fr", `{"code":"5.1.1","diagnostic":"550 5.1.1 User unknown"}`, "")
	exec(a, `INSERT INTO veridian_contact_reply (contact_email, replied_at, match_type, reply_type) VALUES ('revenu@x.fr', NOW() - interval '1 day', 'message_id', 'human')`)

	tous := []string{"parti@x.fr", "domaine@x.fr", "relais@x.fr", "ip@x.fr", "vague@x.fr", "redirige@x.fr", "revenu@x.fr", "sain@x.fr"}
	exec(b, `INSERT INTO lists (id, name) VALUES ('l', 'L')`)
	for _, e := range append([]string{"ancien@x.fr"}, tous...) {
		exec(b, `INSERT INTO contacts (email) VALUES ($1)`, e)
		exec(b, `INSERT INTO contact_lists (email, list_id, status) VALUES ($1, 'l', 'active')`, e)
	}
	_, err := s.Inscrire(ctx, []Entree{{Empreinte("ancien@x.fr"), MotifBoite, time.Now().Add(-90 * 24 * time.Hour)}}, "rebond")
	require.NoError(t, err)
	exec(b, `UPDATE contact_lists SET created_at = NOW() - interval '60 days' WHERE email = 'ancien@x.fr'`)

	w := &Worker{Store: s, WS: bases{"a": a, "b": b}, Log: logger.NewLoggerWithLevel("disabled"), List: func(context.Context) ([]*domain.Workspace, error) {
		return []*domain.Workspace{{ID: "a"}, nil, {ID: "b"}}, nil
	}}
	statuts := func() map[string]string {
		rows, err := b.Query(`SELECT email, status FROM contact_lists WHERE status <> 'active'`)
		require.NoError(t, err)
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var e, st string
			require.NoError(t, rows.Scan(&e, &st))
			out[e] = st
		}
		return out
	}
	w.Pass(ctx)
	mortes, err := s.Mortes(ctx, tous)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"parti@x.fr": MotifBoite, "domaine@x.fr": MotifDomaine}, mortes)
	assert.Equal(t, map[string]string{"parti@x.fr": "bounced", "domaine@x.fr": "bounced"}, statuts(), "une inscription ancienne garde son statut : la garde de la file suffit")

	// Elle répond dans l'autre espace : elle sort de la liste, et son inscription rouvre au tour suivant.
	exec(b, `INSERT INTO veridian_contact_reply (contact_email, replied_at, match_type, reply_type) VALUES ('parti@x.fr', NOW(), 'message_id', 'human')`)
	w.Pass(ctx)
	w.Pass(ctx)
	assert.Equal(t, map[string]string{"domaine@x.fr": "bounced"}, statuts())
	m, _ := s.Morte(ctx, "parti@x.fr")
	assert.Empty(t, m)

	// Un espace illisible n'arrête pas les autres, et ce qu'il avait manqué est repris.
	exec(b, `INSERT INTO contacts (email) VALUES ('ancien2@x.fr')`)
	_, err = s.Inscrire(ctx, []Entree{{Empreinte("ancien2@x.fr"), MotifBoite, time.Now()}}, "rebond")
	require.NoError(t, err)
	exec(b, `INSERT INTO contact_lists (email, list_id, status) VALUES ('ancien2@x.fr', 'l', 'active')`)
	w.WS = bases{"b": b}
	w.Pass(ctx)
	assert.Equal(t, "bounced", statuts()["ancien2@x.fr"])
}

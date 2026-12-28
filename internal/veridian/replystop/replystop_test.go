package replystop

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/Notifuse/notifuse/pkg/logger"
)

type bases map[string]*sql.DB

func (b bases) GetConnection(_ context.Context, ws string) (*sql.DB, error) {
	if b[ws] == nil {
		return nil, errors.New("base illisible")
	}
	return b[ws], nil
}

// journal pose le signal comme le vrai service : la personne n'est plus due au tour suivant.
type journal struct {
	db  *sql.DB
	vus []string
	le  map[string]time.Time
}

func (j *journal) RecordStoredReply(_ context.Context, _ string, d domain.VeridianReplyDetection, at time.Time) error {
	j.vus = append(j.vus, d.ContactEmail+"|"+string(d.MatchType))
	j.le[d.ContactEmail] = at
	_, err := j.db.Exec(`INSERT INTO veridian_contact_reply (contact_email, replied_at, match_type, reply_type) VALUES ($1, $2, $3, 'human')
		ON CONFLICT (contact_email) DO UPDATE SET reply_type = 'human'`, d.ContactEmail, at, string(d.MatchType))
	return err
}

func TestWorker_ReponseRangeeQuelQueSoitLeJour(t *testing.T) {
	db := testpg.System(t, func(db *sql.DB) error {
		if err := database.InitializeWorkspaceDatabase(db); err != nil {
			return err
		}
		_, err := veridianmig.Default.ApplyWorkspace(context.Background(), db, "ws")
		return err
	})
	envoi := time.Now().Add(-60 * 24 * time.Hour).UTC().Truncate(time.Second)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.Exec(q, args...)
		require.NoError(t, err)
	}
	ecrit := func(email, automation string) {
		var a any
		if automation != "" {
			a = automation
		}
		exec(`INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, automation_id, sent_at)
			VALUES ('h-' || $1::text, $1::text, 't', 1, 'email', '{}', $2, $3)`, email, a, envoi)
	}
	recu := func(id, email, kind, lien, boite string, jours int) {
		var l any
		if lien != "" {
			l = `{"match_type":"` + lien + `","sent_message_id":"envoi-1"}`
		}
		exec(`INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, from_addr, subject, occurred_at, received_at, link, mailbox_integration_id)
			VALUES ($1::text, 'in', $2, 't-' || $1::text, $3, $3, 'Re', $4, $4, $5, $6)`, id, kind, email, envoi.Add(time.Duration(jours)*24*time.Hour), l, boite)
	}
	for _, e := range []string{"vieux@a.fr", "neuf@a.fr", "absent@a.fr", "avant@a.fr", "port25@a.fr", "port25-cite@a.fr", "su@a.fr", "auto-puis-humain@a.fr", "autre@a.fr"} {
		ecrit(e, "seq")
	}
	ecrit("manuel@a.fr", "")
	recu("1", "vieux@a.fr", "reply_human", "message_id", "box", 16) // plus de six semaines avant la lecture
	recu("1b", "vieux@a.fr", "reply_human", "message_id", "box", 20)
	recu("2", "neuf@a.fr", "reply_human", "sender", "box", 59)
	recu("3", "absent@a.fr", "reply_auto", "message_id", "box", 5)
	recu("4", "avant@a.fr", "reply_human", "sender", "box", -3) // avant notre premier mail : ce n'est pas une réponse
	recu("5", "port25@a.fr", "reply_human", "sender", "mx:profil", 5)
	recu("6", "port25-cite@a.fr", "reply_human", "message_id", "mx:profil", 5)
	recu("7", "su@a.fr", "reply_human", "message_id", "box", 5)
	recu("8", "auto-puis-humain@a.fr", "reply_human", "message_id", "box", 5)
	recu("9", "manuel@a.fr", "reply_human", "message_id", "box", 5)
	recu("10", "autre@a.fr", "other", "", "box", 5)
	exec(`INSERT INTO veridian_contact_reply (contact_email, replied_at, match_type, reply_type) VALUES ('su@a.fr', NOW(), 'message_id', 'human'), ('auto-puis-humain@a.fr', NOW(), 'message_id', 'auto')`)

	j := &journal{db: db, le: map[string]time.Time{}}
	w := &Worker{WS: bases{"ws": db}, Recorder: j, Log: logger.NewLoggerWithLevel("disabled"), List: func(context.Context) ([]*domain.Workspace, error) {
		return []*domain.Workspace{{ID: "casse"}, nil, {ID: "ws"}}, nil
	}}
	assert.Equal(t, 4, w.Pass(context.Background()), "un espace illisible n'arrête pas les autres")
	assert.Equal(t, []string{
		"auto-puis-humain@a.fr|" + string(domain.VeridianReplyMatchMessageID),
		"neuf@a.fr|" + string(domain.VeridianReplyMatchSenderFallback),
		"port25-cite@a.fr|" + string(domain.VeridianReplyMatchMessageID),
		"vieux@a.fr|" + string(domain.VeridianReplyMatchMessageID),
	}, j.vus)
	assert.WithinDuration(t, envoi.Add(16*24*time.Hour), j.le["vieux@a.fr"], time.Second, "la date de la PREMIÈRE réponse, pas celle de la lecture")
	assert.Zero(t, w.Pass(context.Background()), "le tour suivant n'a plus rien à signaler")
}

func TestWorker_SeuleLaCopieMeneuseSignale(t *testing.T) {
	appels := 0
	w := &Worker{Every: time.Millisecond, Leads: func() bool { return false }, Log: logger.NewLoggerWithLevel("disabled"), List: func(context.Context) ([]*domain.Workspace, error) {
		appels++
		return nil, nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	w.Run(ctx)
	assert.Zero(t, appels)
	w.Leads = func() bool { return true }
	ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel2()
	w.Run(ctx2)
	assert.NotZero(t, appels)
}

package mailbox_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailboxtest"
	"github.com/stretchr/testify/require"
)

func envoi(source, sujet string) *mailbox.Message {
	now := time.Now().UTC().Truncate(time.Second)
	return &mailbox.Message{
		WorkspaceID: "ws", Direction: mailbox.DirectionOut, Kind: mailbox.KindSent, ThreadID: "fil", ContactEmail: "a@exemple.fr",
		OccurredAt: now, SentAt: &now, SentRef: "envoi-1", BodySource: source, Subject: sujet, MessageID: "<" + sujet + "@x>",
		From: sujet + "@veridian.site", FromName: "Nom " + sujet, To: []string{"a@exemple.fr", sujet + "@exemple.fr"}, Cc: []string{"cc-" + sujet},
		InReplyTo: "<avant-" + sujet + ">", References: []string{"<r-" + sujet + ">"}, Headers: map[string][]string{"X-T": {sujet}},
		BodyText: "texte " + sujet, BodyHTMLSanitized: "<p>" + sujet + "</p>", SizeBytes: int64(len(sujet)),
	}
}

// Sans nommer l'index partiel sur sent_ref : la capture remplace la reconstitution, et rien ne remplace une capture.
func TestUpsertSent_LaCaptureRemplaceLaReconstitution(t *testing.T) {
	st, db := mailboxtest.NewStore(t)
	ctx := context.Background()
	lire := func() (id, sujet, source, profil, de, nom, msgID, rep string, a, ref string, entete string, taille int64) {
		require.NoError(t, db.QueryRow(`SELECT id, subject, body_source, COALESCE(profile_id, ''), from_addr, from_name, message_id, in_reply_to,
			array_to_string(to_addrs || cc_addrs, ','), array_to_string(references_ids, ','), headers->'X-T'->>0, size_bytes
			FROM veridian_mail_message WHERE sent_ref = 'envoi-1'`).Scan(&id, &sujet, &source, &profil, &de, &nom, &msgID, &rep, &a, &ref, &entete, &taille))
		return
	}
	premier := envoi(mailbox.BodyRerendered, "un")
	premier.ProfileID = "profil"
	for _, pas := range []struct {
		m      *mailbox.Message
		change bool
		sujet  string
	}{
		{premier, true, "un"},
		{envoi(mailbox.BodyRerendered, "deux"), false, "un"},
		{envoi(mailbox.BodyCaptured, "trois"), true, "trois"},
		{envoi(mailbox.BodyCaptured, "quatre"), false, "trois"},
		{envoi(mailbox.BodyRerendered, "cinq"), false, "trois"},
	} {
		ok, err := st.UpsertSent(ctx, pas.m)
		require.NoError(t, err)
		require.Equal(t, pas.change, ok, pas.m.Subject)
		id, sujet, _, profil, de, nom, msgID, rep, a, ref, entete, taille := lire()
		s := pas.sujet
		require.Equal(t, premier.ID, id, "la ligne garde son identifiant")
		require.Equal(t, "profil", profil, "une capture sans profil garde celui de la reconstitution")
		require.Equal(t, []any{s, s + "@veridian.site", "Nom " + s, "<" + s + "@x>", "<avant-" + s + ">", "a@exemple.fr," + s + "@exemple.fr,cc-" + s, "<r-" + s + ">", s, int64(len(s))},
			[]any{sujet, de, nom, msgID, rep, a, ref, entete, taille})
	}
	m, err := st.Get(ctx, "ws", premier.ID)
	require.NoError(t, err)
	require.Equal(t, "texte trois", m.BodyText)
	require.Equal(t, "<p>trois</p>", m.BodyHTMLSanitized)
}

func TestUpsertSent_EnParalleleUneSeuleLigne(t *testing.T) {
	st, db := mailboxtest.NewStore(t)
	db.SetMaxOpenConns(8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			src := mailbox.BodyCaptured
			if i%2 == 0 {
				src = mailbox.BodyRerendered
			}
			if _, err := st.UpsertSent(context.Background(), envoi(src, "x")); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	var n int
	var src string
	require.NoError(t, db.QueryRow(`SELECT COUNT(*), MIN(body_source) FROM veridian_mail_message`).Scan(&n, &src))
	require.Equal(t, 1, n)
	require.Equal(t, mailbox.BodyCaptured, src, "une capture gagne quel que soit l'ordre")
}

func TestInsertInbound_MemeUIDUneSeuleLigne(t *testing.T) {
	st, db := mailboxtest.NewStore(t)
	recu := func() *mailbox.Message {
		m := envoi(mailbox.BodyReceived, "entrant")
		m.Direction, m.Kind, m.SentRef = mailbox.DirectionIn, mailbox.KindOther, ""
		m.Mailbox = &mailbox.MailboxRef{IntegrationID: "boite", Folder: "INBOX", UIDValidity: 1, UID: 7}
		return m
	}
	for i, attendu := range []bool{true, false, false} {
		ok, err := st.InsertInbound(context.Background(), recu())
		require.NoError(t, err)
		require.Equal(t, attendu, ok, i)
	}
	autre := recu()
	autre.Mailbox.UID, autre.MessageID = 8, "<autre@x>"
	ok, err := st.InsertInbound(context.Background(), autre)
	require.NoError(t, err)
	require.True(t, ok)
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message`).Scan(&n))
	require.Equal(t, 2, n)
}

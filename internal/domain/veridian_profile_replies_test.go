package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestVeridianProfileReplies(t *testing.T) {
	SetVeridianReceivedDomains([]string{"Recu.fr=espace", " autre.fr ", ""})
	t.Cleanup(func() { SetVeridianReceivedDomains(nil) })
	now := time.Now().UTC()
	recent, old := now.Add(-10*time.Minute), now.Add(-3*time.Hour)
	box := func(state string, last *time.Time) *VeridianOverviewInbox {
		return &VeridianOverviewInbox{Address: "a@client.fr", Reading: &VeridianInboxReading{State: state, LastOKAt: last}}
	}
	from := func(a string) *EmailProvider {
		return &EmailProvider{Kind: EmailProviderKindSMTP, SMTP: &SMTPSettings{Host: "smtp.client.fr"}, Senders: []EmailSender{{Email: "second@recu.fr"}, {Email: a, IsDefault: true}}}
	}
	for nom, c := range map[string]struct {
		p      *EmailProvider
		linked *VeridianOverviewInbox
		global []VeridianOverviewInbox
		etat   string
		lu     *time.Time
	}{
		"boîte liée, lue":                     {from("a@client.fr"), box(VeridianInboxReadingOK, &recent), nil, VeridianRepliesRead, &recent},
		"relève arrêtée sans erreur":          {from("a@client.fr"), box(VeridianInboxReadingOK, &old), nil, VeridianRepliesChecking, &old},
		"jamais lue":                          {from("a@client.fr"), box(VeridianInboxReadingUnknown, nil), nil, VeridianRepliesChecking, nil},
		"réglage tout juste changé":           {from("a@client.fr"), box(VeridianInboxReadingChecking, &recent), nil, VeridianRepliesChecking, &recent},
		"mot de passe refusé":                 {from("a@client.fr"), box(VeridianInboxReadingRefused, &recent), nil, VeridianRepliesFailing, &recent},
		"injoignable":                         {from("a@client.fr"), box(VeridianInboxReadingFailing, &old), nil, VeridianRepliesFailing, &old},
		"état non mesuré":                     {from("a@client.fr"), &VeridianOverviewInbox{}, nil, VeridianRepliesChecking, nil},
		"aucune boîte":                        {from("a@client.fr"), nil, nil, VeridianRepliesNone, nil},
		"boîte globale à la même adresse":     {from("A@client.fr"), nil, []VeridianOverviewInbox{*box(VeridianInboxReadingOK, &recent)}, VeridianRepliesRead, &recent},
		"boîte globale d'une autre adresse":   {from("b@client.fr"), nil, []VeridianOverviewInbox{*box(VeridianInboxReadingOK, &recent)}, VeridianRepliesNone, nil},
		"domaine reçu par Mail":               {from("x@RECU.fr"), nil, nil, VeridianRepliesRead, nil},
		"domaine reçu, sans espace déclaré":   {from("x@autre.fr"), nil, nil, VeridianRepliesRead, nil},
		"sous-domaine d'un domaine reçu":      {from("x@sous.recu.fr"), nil, nil, VeridianRepliesNone, nil},
		"seul l'expéditeur par défaut compte": {from("a@client.fr"), nil, nil, VeridianRepliesNone, nil},
		"profil sans expéditeur":              {&EmailProvider{}, nil, []VeridianOverviewInbox{{}}, VeridianRepliesNone, nil},
	} {
		etat, lu := VeridianProfileReplies(c.p, c.linked, c.global, now)
		require.Equal(t, c.etat, etat, nom)
		require.Equal(t, c.lu, lu, nom)
	}
}

// Gmail relié au Hub : ses réponses vont sur notre domaine de réponse. Sans ce domaine, rien ne les lit.
func TestVeridianProfileReplies_GmailDuHub(t *testing.T) {
	before := VeridianReplyDomain()
	t.Cleanup(func() { SetVeridianReplyDomain(before) })
	p := &EmailProvider{Kind: EmailProviderKindSMTP, SMTP: &SMTPSettings{Host: VeridianHubGmailHost}, Senders: []EmailSender{{Email: "a@gmail.com"}}}
	SetVeridianReplyDomain("reponses.exemple.fr")
	etat, _ := VeridianProfileReplies(p, nil, nil, time.Now())
	require.Equal(t, VeridianRepliesRead, etat)
	SetVeridianReplyDomain("")
	etat, _ = VeridianProfileReplies(p, nil, nil, time.Now())
	require.Equal(t, VeridianRepliesNone, etat)
}

func TestVeridianProfileSender(t *testing.T) {
	require.Empty(t, (*EmailProvider)(nil).VeridianProfileSender())
	require.Equal(t, "un@x.fr", (&EmailProvider{Senders: []EmailSender{{Email: " Un@x.fr"}, {Email: "deux@x.fr"}}}).VeridianProfileSender())
}

func TestSetVeridianReceivedDomains(t *testing.T) {
	SetVeridianReceivedDomains([]string{"x.fr=e"})
	require.True(t, veridianReceivesItself("a@X.fr"))
	SetVeridianReceivedDomains(nil)
	require.False(t, veridianReceivesItself("a@x.fr"), "débranché : plus rien n'est reçu")
	require.False(t, veridianReceivesItself("sans-arobase"))
}

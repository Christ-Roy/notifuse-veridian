package domain

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func inboxReadingSpace(sendingHost, sendingUser, sendingPassword, boxHost, boxPassword string) (*Workspace, *Integration) {
	w := &Workspace{ID: "ws", Integrations: Integrations{
		{ID: "envoi", Type: IntegrationTypeEmail, EmailProvider: EmailProvider{Kind: EmailProviderKindSMTP, SMTP: &SMTPSettings{Host: sendingHost, Username: sendingUser, Password: sendingPassword}}},
		{ID: "boite", Type: IntegrationTypeIMAP, IMAPSettings: &IMAPSettings{Host: boxHost, Username: "client@exemple.fr", Password: boxPassword}},
	}}
	return w, &w.Integrations[1]
}

// Le cas du 14/11 : l'envoi a un nouveau mot de passe, la lecture garde l'ancien et son serveur la refuse.
func TestInboxReading_RefuseeAvecUnMotDePasseDEnvoiDifferent(t *testing.T) {
	now := time.Date(2026, 12, 28, 18, 0, 0, 0, time.UTC)
	ok, ran := now.Add(-44*24*time.Hour), now.Add(-time.Minute)
	w, box := inboxReadingSpace("smtp.gmail.com", "Client@exemple.fr", "neuf", "imap.gmail.com", "ancien")
	sync := &VeridianInboxSync{LastRunAt: &ran, LastOKAt: &ok, LastError: "authentification IMAP: imap: NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)"}
	r := w.VeridianInboxReadingOf(box, sync, now)
	require.Equal(t, &VeridianInboxReading{State: VeridianInboxReadingRefused, LastOKAt: &ok, SendingProfileID: "envoi", PasswordDiffers: true}, r)

	box.UpdatedAt = now // le client vient de le corriger : on attend la prochaine relève
	require.Equal(t, VeridianInboxReadingChecking, w.VeridianInboxReadingOf(box, sync, now).State)
}

func TestInboxReading_Etats(t *testing.T) {
	now := time.Date(2026, 12, 28, 18, 0, 0, 0, time.UTC)
	ran := now.Add(-time.Minute)
	ago := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	w, box := inboxReadingSpace("smtp.gmail.com", "client@exemple.fr", "x", "imap.gmail.com", "x")
	for name, c := range map[string]struct {
		sync *VeridianInboxSync
		want string
	}{
		"jamais relevée":               {nil, VeridianInboxReadingUnknown},
		"ligne sans relève":            {&VeridianInboxSync{}, VeridianInboxReadingUnknown},
		"lue":                          {&VeridianInboxSync{LastRunAt: &ran, LastOKAt: &ran}, VeridianInboxReadingOK},
		"hoquet":                       {&VeridianInboxSync{LastRunAt: &ran, LastOKAt: ago(time.Hour), LastError: "recherche des UID: EOF"}, VeridianInboxReadingOK},
		"injoignable depuis 2 h":       {&VeridianInboxSync{LastRunAt: &ran, LastOKAt: ago(2 * time.Hour), LastError: "connexion IMAP: i/o timeout"}, VeridianInboxReadingFailing},
		"jamais lue":                   {&VeridianInboxSync{LastRunAt: &ran, LastError: "connexion IMAP: i/o timeout"}, VeridianInboxReadingFailing},
		"refusée à l'instant":          {&VeridianInboxSync{LastRunAt: &ran, LastOKAt: ago(3 * time.Minute), LastError: "authentification IMAP: imap: NO LOGIN failed"}, VeridianInboxReadingRefused},
		"coupure pendant la connexion": {&VeridianInboxSync{LastRunAt: &ran, LastOKAt: ago(3 * time.Minute), LastError: "authentification IMAP: EOF"}, VeridianInboxReadingOK},
	} {
		require.Equal(t, c.want, w.VeridianInboxReadingOf(box, c.sync, now).State, name)
	}
}

func TestVeridianSendingTwin_MemeCompteMemeFournisseur(t *testing.T) {
	for name, c := range map[string]struct {
		host, user, box string
		twin            bool
	}{
		"Gmail":                             {"smtp.gmail.com", "client@exemple.fr", "imap.gmail.com", true},
		"OVH":                               {"ssl0.ovh.net", "client@exemple.fr", "imap.mail.ovh.net", true},
		"autre hébergeur":                   {"smtp.gmail.com", "client@exemple.fr", "imap.mail.ovh.net", false},
		"autre identifiant":                 {"smtp.gmail.com", "autre@exemple.fr", "imap.gmail.com", false},
		"deux clients d'un suffixe partagé": {"smtp.un.co.uk", "client@exemple.fr", "imap.deux.co.uk", false},
		"adresse IP":                        {"10.0.0.1", "client@exemple.fr", "10.0.0.1", false},
		"deux adresses IP voisines":         {"10.0.0.1", "client@exemple.fr", "10.9.0.1", false},
		"nom interne sans domaine":          {"relais", "client@exemple.fr", "relais", false},
	} {
		w, box := inboxReadingSpace(c.host, c.user, "a", c.box, "b")
		twin, differs := w.VeridianSendingTwin(box)
		require.Equal(t, c.twin, twin != nil, name)
		require.Equal(t, c.twin, differs, name)
	}
	// Google affiche ses mots de passe d'application par groupes de quatre ; ailleurs, une espace compte.
	w, box := inboxReadingSpace("smtp.gmail.com", "client@exemple.fr", "abcd efgh", "imap.gmail.com", "abcdefgh")
	_, differs := w.VeridianSendingTwin(box)
	require.False(t, differs)
	w, box = inboxReadingSpace("smtp.exemple.fr", "client@exemple.fr", "abcd efgh", "imap.exemple.fr", "abcdefgh")
	_, differs = w.VeridianSendingTwin(box)
	require.True(t, differs)
}

func TestVeridianSendingTwin_CeluiQuiDiffereDAbord(t *testing.T) {
	w, _ := inboxReadingSpace("smtp.gmail.com", "client@exemple.fr", "meme", "imap.gmail.com", "meme")
	w.Integrations = append(w.Integrations, Integration{ID: "second", Type: IntegrationTypeEmail, EmailProvider: EmailProvider{Kind: EmailProviderKindSMTP,
		SMTP: &SMTPSettings{Host: "smtp.gmail.com", Username: "client@exemple.fr", Password: "neuf"}}})
	w.Integrations[0].EmailProvider.VeridianReturnIMAPIntegrationID = "boite"
	twin, differs := w.VeridianSendingTwin(w.GetIntegrationByID("boite"))
	require.Equal(t, "second", twin.ID)
	require.True(t, differs)
}

// Seul, le mot de passe d'envoi ne part que là où personne d'autre que le fournisseur, ou le client, ne peut répondre.
func TestVeridianMayReadWithSendingPassword(t *testing.T) {
	for name, c := range map[string]struct {
		smtp, box, user string
		noTLS           bool
		want            bool
	}{
		"Gmail":                            {smtp: "smtp.gmail.com", box: "imap.gmail.com", user: "a@client.fr", want: true},
		"OVH, hôte officiel":               {smtp: "smtp.mail.ovh.net", box: "imap.mail.ovh.net", user: "a@client.fr", want: true},
		"OVH, machine d'un autre":          {smtp: "smtp.mail.ovh.net", box: "vps-1234.ovh.net", user: "a@client.fr"},
		"le serveur qui le reçoit déjà":    {smtp: "mail.hebergeur.fr", box: "Mail.Hebergeur.fr.", user: "a@client.fr", want: true},
		"serveur voisin chez l'hébergeur":  {smtp: "mail.hebergeur.fr", box: "autre.hebergeur.fr", user: "a@client.fr"},
		"domaine du client":                {smtp: "smtp.client.fr", box: "imap.client.fr", user: "a@contact.client.fr", want: true},
		"sans chiffrement":                 {smtp: "smtp.gmail.com", box: "imap.gmail.com", user: "a@client.fr", noTLS: true},
		"autre fournisseur, hôte officiel": {smtp: "smtp.client.fr", box: "imap.gmail.com", user: "a@client.fr"},
		"identifiant sans adresse":         {smtp: "smtp.client.fr", box: "imap.client.fr", user: "compte"},
	} {
		got := VeridianMayReadWithSendingPassword(&SMTPSettings{Host: c.smtp, Username: c.user}, &IMAPSettings{Host: c.box, Username: c.user, UseTLS: !c.noTLS})
		require.Equal(t, c.want, got, name)
	}
	require.False(t, VeridianMayReadWithSendingPassword(&SMTPSettings{Host: "smtp.gmail.com", Username: "a@client.fr"}, &IMAPSettings{Host: "imap.gmail.com", Username: "b@client.fr", UseTLS: true}))
}

func TestInboxReading_ReparationAnnonceePuisOubliee(t *testing.T) {
	now := time.Date(2026, 12, 28, 18, 0, 0, 0, time.UTC)
	w, box := inboxReadingSpace("smtp.gmail.com", "client@exemple.fr", "x", "imap.gmail.com", "x")
	recent, old := now.Add(-29*24*time.Hour), now.Add(-30*24*time.Hour)
	box.IMAPSettings.VeridianReadWithSendingSince = &recent
	require.Equal(t, &recent, w.VeridianInboxReadingOf(box, nil, now).RepairedAt)
	box.IMAPSettings.VeridianReadWithSendingSince = &old
	require.Nil(t, w.VeridianInboxReadingOf(box, nil, now).RepairedAt)
	box.IMAPSettings.VeridianReadWithSendingSince = &recent
	box.IMAPSettings.Password = "saisi depuis par le client"
	require.Nil(t, w.VeridianInboxReadingOf(box, nil, now).RepairedAt, "ce n'est plus celui de l'envoi")
}

// Un serveur saturé répond NO à un bon mot de passe : le prendre pour un refus condamnerait ce mot de passe et espacerait les relèves.
func TestVeridianIMAPAuthRefused_SeulementLeMotDePasse(t *testing.T) {
	for msg, want := range map[string]bool{
		"authentification IMAP: imap: NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)":   true,
		"authentification IMAP: imap: NO Invalid login or password":                              true,
		"authentification IMAP: imap: NO [ALERT] Application-specific password required":         true,
		"imap login a@exemple.fr: imap: NO [AUTHENTICATIONFAILED] Invalid credentials (Failure)": true,
		"imap login a@exemple.fr: imap: NO LOGIN failed":                                         true,
		"authentification IMAP: imap: NO [AUTHENTICATIONFAILED] Too many failed attempts":        true,
		"authentification IMAP: imap: NO [UNAVAILABLE] Temporary authentication failure":         false,
		"authentification IMAP: imap: NO [ALERT] Too many simultaneous connections. (Failure)":   false,
		"imap login a@exemple.fr: imap: NO [LIMIT] Login rate exceeded":                          false,
		"imap login a@exemple.fr: imap: NO [INUSE] Mailbox in use":                               false,
		"authentification IMAP: EOF":                                           false,
		"imap login a@exemple.fr: context deadline exceeded":                   false,
		"imap dial imap.gmail.com:993: i/o timeout":                            false,
		`imap select "INBOX": imap: NO [NONEXISTENT] Unknown Mailbox`:          false,
		`sélection du dossier "INBOX": imap: NO [NONEXISTENT] Unknown Mailbox`: false,
		"": false,
	} {
		require.Equal(t, want, VeridianIMAPAuthRefused(msg), msg)
	}
}

// Fiche 134 : le store de l'attente de rattrapage est un contrat d'interface ; un double le respecte.
type rdrFakeCatchUp map[string]time.Time

func (f rdrFakeCatchUp) BoxesAwaitingCatchUp(context.Context, string) (map[string]time.Time, error) {
	return f, nil
}

func (f rdrFakeCatchUp) ClearCatchUp(context.Context, string, string) error { return nil }

func TestVeridianBoxCatchUpStore_Contrat(t *testing.T) {
	var r VeridianBoxCatchUpStore = rdrFakeCatchUp{"boite": time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)}
	got, err := r.BoxesAwaitingCatchUp(context.Background(), "ws")
	require.NoError(t, err)
	require.Contains(t, got, "boite")
	require.NoError(t, r.ClearCatchUp(context.Background(), "ws", "boite"))
}

package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Diagnostics réels de la production (28/12/2026, 1 281 rebonds relus, adresses retirées).
func TestVeridianBounceReasonOf(t *testing.T) {
	for _, c := range []struct {
		code, diag string
		want       VeridianBounceReason
		class      BounceClassification
	}{
		{"5.1.1", "smtp; 550 5.1.1 <a@b.fr>: Recipient address rejected: User unknown", VeridianBounceReasonNoMailbox, BounceClassificationHard},
		{"5.0.0", "smtp; 550 No Such User Here", VeridianBounceReasonNoMailbox, BounceClassificationHard},
		{"5.0.0", "smtp; 552 1 Requested mail action aborted, mailbox not found", VeridianBounceReasonNoMailbox, BounceClassificationHard},
		{"5.1.3", "smtp; The email account that you tried to reach does not exist.", VeridianBounceReasonNoMailbox, BounceClassificationHard},
		{"5.4.1", "smtp; 550 5.4.1 Recipient address rejected: Access denied.", VeridianBounceReasonNoMailbox, BounceClassificationHard},
		{"5.1.0", "X-Postfix; Domain exemple.com does not accept mail (nullMX)", VeridianBounceReasonNoDomain, BounceClassificationHard},
		{"5.0.0", "smtp; 500 Domain not in ovh system", VeridianBounceReasonNoDomain, BounceClassificationHard},
		{"5.7.1", "554 5.7.1 <a@b.fr>: Relay access denied [veridian-remote-mta=externe:mx1.mail.ovh.net]", VeridianBounceReasonNoDomain, BounceClassificationHard},

		// Notre côté ou une politique : jamais une adresse morte, même sans code 5.7.x.
		{"5.5.4", "smtp; 554 5.5.4 Your IP address 51.210.7.44 has a bad", VeridianBounceReasonPolicy, BounceClassificationPolicyRefusal},
		{"5.0.0", "smtp; 550 The sending IP ( 51.210.7.44 ) is listed on Spamhaus", VeridianBounceReasonPolicy, BounceClassificationPolicyRefusal},
		{"5.0.0", "smtp; 550-rejected because 51.210.7.44 is in a black list at", VeridianBounceReasonPolicy, BounceClassificationPolicyRefusal},
		{"5.2.0", "smtp; 501 5.2.0 bdsxxb1d394Dc Mail rejete. Mail rejected. SPF", VeridianBounceReasonPolicy, BounceClassificationPolicyRefusal},
		{"5.0.0", "smtp; 554 Your access to this mail system has been rejected", VeridianBounceReasonPolicy, BounceClassificationPolicyRefusal},
		{"4.7.0", "smtp; 421 4.7.0 Your IP address is temporarily blocked, spamhaus", VeridianBounceReasonPolicy, BounceClassificationSoftCount},

		// Rien de sûr : le classement d'avant reste, et l'adresse n'entre pas dans la liste commune.
		{"5.7.1", "554 5.7.1 <a@b.fr>: Relay access denied", VeridianBounceReasonUnknown, BounceClassificationPolicyRefusal},
		{"5.7.1", "554 5.7.1 <a@b.fr>: Relay access denied [veridian-remote-mta=notre-relais:relais.veridian.site]", VeridianBounceReasonUnknown, BounceClassificationSoftCount},
		{"5.0.0", "smtp; 550-Requested action not taken: mailbox unavailable 550", VeridianBounceReasonUnknown, BounceClassificationHard},
		{"5.0.0", "smtp; 550 sorry, user over quota [mx1] (#5.1.1)", VeridianBounceReasonUnknown, BounceClassificationHard},
		{"5.2.1", "x-unix; 521 Domain not found : SERVFAIL", VeridianBounceReasonUnknown, BounceClassificationHard},
		{"5.0.0", "smtp; 550 5.0.0 the mailbox has been blocked due to inactivity", VeridianBounceReasonUnknown, BounceClassificationHard},
		{"5.0.0", "Bounce 5.0.0", VeridianBounceReasonUnknown, BounceClassificationHard},
	} {
		assert.Equal(t, c.want, VeridianBounceReasonOf(c.code, c.diag), c.diag)
		assert.Equal(t, c.class, ClassifyBounce(BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: c.code, Diagnostic: c.diag}), c.diag)
	}
}

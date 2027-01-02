package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyBounce(t *testing.T) {
	testCases := []struct {
		name     string
		in       BounceInput
		expected BounceClassification
	}{
		// ---- SES: Permanent → Hard ----
		{
			name:     "SES Permanent/General",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "Permanent", Subtype: "General"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SES Permanent/NoEmail",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "Permanent", Subtype: "NoEmail"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SES Permanent/Suppressed",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "Permanent", Subtype: "Suppressed"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SES Permanent/OnAccountSuppressionList",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "Permanent", Subtype: "OnAccountSuppressionList"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SES Permanent/UnsubscribedRecipient",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "Permanent", Subtype: "UnsubscribedRecipient"},
			expected: BounceClassificationHard,
		},

		// ---- SES: Transient — SoftCount ----
		{
			name:     "SES Transient/General no diagnostic → SoftCount",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "Transient", Subtype: "General"},
			expected: BounceClassificationSoftCount,
		},
		{
			name:     "SES Transient/MailboxFull",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "Transient", Subtype: "MailboxFull"},
			expected: BounceClassificationSoftCount,
		},
		{
			name:     "SES Undetermined",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "Undetermined", Subtype: "Undetermined"},
			expected: BounceClassificationSoftCount,
		},

		// ---- SES: Transient — SoftIgnore ----
		{
			name:     "SES Transient/MessageTooLarge",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "Transient", Subtype: "MessageTooLarge"},
			expected: BounceClassificationSoftIgnore,
		},
		{
			name:     "SES Transient/ContentRejected",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "Transient", Subtype: "ContentRejected"},
			expected: BounceClassificationSoftIgnore,
		},
		{
			name:     "SES Transient/AttachmentRejected",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "Transient", Subtype: "AttachmentRejected"},
			expected: BounceClassificationSoftIgnore,
		},

		// ---- SES: Transient/General with retry-exhausted diagnostics → Hard ----
		{
			name: "SES Transient/General with SMTP 4.4.7 → Hard",
			in: BounceInput{
				Provider:   EmailProviderKindSES,
				Type:       "Transient",
				Subtype:    "General",
				Diagnostic: "smtp; 550 4.4.7 Message expired: unable to deliver in 840 minutes. <421 4.4.1 Failed to establish connection>",
			},
			expected: BounceClassificationHard,
		},
		{
			name: "SES Transient/General with 'Message expired' only → Hard",
			in: BounceInput{
				Provider:   EmailProviderKindSES,
				Type:       "Transient",
				Subtype:    "General",
				Diagnostic: "Message expired: unable to deliver after retries",
			},
			expected: BounceClassificationHard,
		},
		{
			name: "SES Transient/General with lowercase '550 4.4.7 message expired' → Hard",
			in: BounceInput{
				Provider:   EmailProviderKindSES,
				Type:       "Transient",
				Subtype:    "General",
				Diagnostic: "550 4.4.7 message expired",
			},
			expected: BounceClassificationHard,
		},
		{
			name: "SES Transient/General mixed case 'MESSAGE EXPIRED' → Hard",
			in: BounceInput{
				Provider:   EmailProviderKindSES,
				Type:       "Transient",
				Subtype:    "General",
				Diagnostic: "smtp; 421 4.0.0 MESSAGE EXPIRED",
			},
			expected: BounceClassificationHard,
		},
		{
			name: "SES Transient/General with unrelated 4.4 code → SoftCount",
			in: BounceInput{
				Provider:   EmailProviderKindSES,
				Type:       "Transient",
				Subtype:    "General",
				Diagnostic: "smtp; 421 4.4.1 connection refused",
			},
			expected: BounceClassificationSoftCount,
		},
		{
			name: "SES Transient/MailboxFull retry-exhaustion diagnostic does NOT promote",
			in: BounceInput{
				Provider:   EmailProviderKindSES,
				Type:       "Transient",
				Subtype:    "MailboxFull",
				Diagnostic: "smtp; 550 4.4.7 Message expired",
			},
			expected: BounceClassificationSoftCount,
		},

		// ---- SES: case-insensitive type/subtype ----
		{
			name:     "SES case-insensitive permanent/general",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "permanent", Subtype: "general"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SES case-insensitive TRANSIENT/MESSAGETOOLARGE",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "TRANSIENT", Subtype: "MESSAGETOOLARGE"},
			expected: BounceClassificationSoftIgnore,
		},

		// ---- Mailgun ----
		{
			name:     "Mailgun hardbounce",
			in:       BounceInput{Provider: EmailProviderKindMailgun, Type: "hardbounce"},
			expected: BounceClassificationHard,
		},
		{
			name:     "Mailgun permanent",
			in:       BounceInput{Provider: EmailProviderKindMailgun, Subtype: "permanent"},
			expected: BounceClassificationHard,
		},
		{
			name:     "Mailgun softbounce",
			in:       BounceInput{Provider: EmailProviderKindMailgun, Type: "softbounce"},
			expected: BounceClassificationSoftCount,
		},
		{
			name:     "Mailgun temporary category",
			in:       BounceInput{Provider: EmailProviderKindMailgun, Subtype: "temporary"},
			expected: BounceClassificationSoftCount,
		},

		// ---- Mailjet ----
		{
			name:     "Mailjet hardbounce",
			in:       BounceInput{Provider: EmailProviderKindMailjet, Type: "hardbounce"},
			expected: BounceClassificationHard,
		},
		{
			name:     "Mailjet softbounce",
			in:       BounceInput{Provider: EmailProviderKindMailjet, Type: "softbounce"},
			expected: BounceClassificationSoftCount,
		},

		// ---- Postmark ----
		{
			name:     "Postmark HardBounce",
			in:       BounceInput{Provider: EmailProviderKindPostmark, Type: "HardBounce"},
			expected: BounceClassificationHard,
		},
		{
			name:     "Postmark Blocked",
			in:       BounceInput{Provider: EmailProviderKindPostmark, Type: "Blocked"},
			expected: BounceClassificationHard,
		},
		{
			name:     "Postmark SoftBounce",
			in:       BounceInput{Provider: EmailProviderKindPostmark, Type: "SoftBounce"},
			expected: BounceClassificationSoftCount,
		},
		{
			name:     "Postmark MessageContent → SoftIgnore",
			in:       BounceInput{Provider: EmailProviderKindPostmark, Type: "MessageContent"},
			expected: BounceClassificationSoftIgnore,
		},
		{
			name:     "Postmark RuleBlocked → SoftIgnore",
			in:       BounceInput{Provider: EmailProviderKindPostmark, Type: "RuleBlocked"},
			expected: BounceClassificationSoftIgnore,
		},

		// ---- SparkPost ----
		{
			name:     "SparkPost class 10 (Invalid Recipient)",
			in:       BounceInput{Provider: EmailProviderKindSparkPost, Subtype: "10"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SparkPost class 30 (No RCPT)",
			in:       BounceInput{Provider: EmailProviderKindSparkPost, Subtype: "30"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SparkPost class 90 (Unsubscribe)",
			in:       BounceInput{Provider: EmailProviderKindSparkPost, Subtype: "90"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SparkPost class 20 (Soft)",
			in:       BounceInput{Provider: EmailProviderKindSparkPost, Subtype: "20"},
			expected: BounceClassificationSoftCount,
		},
		{
			name:     "SparkPost class 50 (Block — treated as soft)",
			in:       BounceInput{Provider: EmailProviderKindSparkPost, Subtype: "50"},
			expected: BounceClassificationSoftCount,
		},

		// ---- SendGrid ----
		{
			name:     "SendGrid type=bounce → Hard",
			in:       BounceInput{Provider: EmailProviderKindSendGrid, Type: "bounce"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SendGrid Invalid Address category → Hard",
			in:       BounceInput{Provider: EmailProviderKindSendGrid, Subtype: "Invalid Address"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SendGrid blocked → SoftCount",
			in:       BounceInput{Provider: EmailProviderKindSendGrid, Type: "blocked"},
			expected: BounceClassificationSoftCount,
		},
		{
			name:     "SendGrid dropped → SoftCount",
			in:       BounceInput{Provider: EmailProviderKindSendGrid, Type: "dropped"},
			expected: BounceClassificationSoftCount,
		},
		{
			name:     "SendGrid technical → SoftCount",
			in:       BounceInput{Provider: EmailProviderKindSendGrid, Subtype: "technical"},
			expected: BounceClassificationSoftCount,
		},

		// ---- SMTP ----
		{
			name:     "SMTP hardbounce",
			in:       BounceInput{Provider: EmailProviderKindSMTP, Type: "hardbounce"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SMTP softbounce",
			in:       BounceInput{Provider: EmailProviderKindSMTP, Type: "softbounce"},
			expected: BounceClassificationSoftCount,
		},
		// Veridian fork — NDR Postfix cold : BounceType forcé à "Bounce" par
		// processSMTPWebhook, classification dérivée du code DSN enrichi.
		{
			name:     "SMTP NDR hard via subtype 5.1.1",
			in:       BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.1.1"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SMTP NDR soft via subtype 4.2.2",
			in:       BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "4.2.2"},
			expected: BounceClassificationSoftCount,
		},
		{
			name:     "SMTP NDR hard via diagnostic 550 5.1.1",
			in:       BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Diagnostic: "smtp; 550 5.1.1 User unknown"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SMTP NDR soft via diagnostic 452 4.2.2",
			in:       BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Diagnostic: "smtp; 452 4.2.2 over quota"},
			expected: BounceClassificationSoftCount,
		},
		{
			name:     "SMTP NDR no DSN code defaults to SoftCount",
			in:       BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Diagnostic: "transient failure, no code"},
			expected: BounceClassificationSoftCount,
		},

		// Veridian fork 06/10/2026 : classement fin des 5.x.x.
		{
			name:     "SMTP NDR 5.1.10 dead address is Hard",
			in:       BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.1.10"},
			expected: BounceClassificationHard,
		},
		{
			name:     "SMTP NDR 5.7.133 policy refusal is not Hard",
			in:       BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.7.133"},
			expected: BounceClassificationPolicyRefusal,
		},
		{
			name:     "SMTP NDR 5.2.2 mailbox full is SoftCount",
			in:       BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.2.2"},
			expected: BounceClassificationSoftCount,
		},
		{
			name:     "SMTP NDR 5.4.14 routing is SoftCount",
			in:       BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Diagnostic: "smtp; 554 5.4.14 Hop count exceeded"},
			expected: BounceClassificationSoftCount,
		},

		// 5.4.1 d'Exchange Online (directory based edge blocking) : l'adresse n'existe pas.
		// Vraies DSN du 08 et 09/10/2026 (adresses anonymisees).
		{
			name: "SMTP NDR 5.4.1 EXO Recipient address rejected (adresse inexistante) is Hard",
			in: BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.4.1",
				Diagnostic: "SMTP; 550 5.4.1 Recipient address rejected: Access denied. For more information see https://aka.ms/EXOSmtpErrors [AB1CD000000.EUROP000.PROD.OUTLOOK.COM 2026-10-08T09:39:04.918Z 08DF22E5AF864A8F]"},
			expected: BounceClassificationHard,
		},
		{
			name: "SMTP NDR 5.4.1 sans libelle d'adresse reste SoftCount",
			in: BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.4.1",
				Diagnostic: "smtp; 550 5.4.1 Relay access denied"},
			expected: BounceClassificationSoftCount,
		},
		{
			// VER-220 (23/11/2026) : le serveur du destinataire n'héberge pas le domaine.
			name: "SMTP NDR 5.7.1 Relay access denied by the recipient server is Hard",
			in: BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.7.1",
				Diagnostic: "smtp; 554 5.7.1 <pax@voyage-essai.example>: Relay access denied [veridian-remote-mta=externe:mx1.mail.ovh.net]"},
			expected: BounceClassificationHard,
		},
		{
			// 25/12/2026 : le même texte émis par notre relais reste temporaire.
			name: "SMTP NDR 5.7.1 Relay access denied by our relay is SoftCount",
			in: BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.7.1",
				Diagnostic: "smtp; 554 5.7.1 <pax@voyage-essai.example>: Relay access denied [veridian-remote-mta=notre-relais:smtp.messagerie-nord-776.fr]"},
			expected: BounceClassificationSoftCount,
		},
		{
			// 25/12/2026 : sans origine lue, le code 5.7.x décide (refus de politique).
			name: "SMTP NDR 5.7.1 Relay access denied of unknown origin is PolicyRefusal",
			in: BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.7.1",
				Diagnostic: "smtp; 554 5.7.1 <pax@voyage-essai.example>: Relay access denied"},
			expected: BounceClassificationPolicyRefusal,
		},
		{
			name: "SMTP NDR 5.1.10 RecipientNotFound is Hard",
			in: BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.1.10",
				Diagnostic: "smtp;550 5.1.10 RESOLVER.ADR.RecipientNotFound; Recipient user@example.test not found by SMTP address lookup"},
			expected: BounceClassificationHard,
		},
		{
			name: "SMTP NDR 5.7.1 reste un refus de politique",
			in: BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.7.1",
				Diagnostic: "smtp; 550 5.7.1 Service unavailable, client host blocked"},
			expected: BounceClassificationPolicyRefusal,
		},

		// ---- Empty / unknown defaults ----
		{
			name:     "Empty input defaults to SoftCount",
			in:       BounceInput{Provider: EmailProviderKindSES},
			expected: BounceClassificationSoftCount,
		},
		{
			name:     "Unknown provider defaults to SoftCount",
			in:       BounceInput{Provider: "made-up", Type: "anything"},
			expected: BounceClassificationSoftCount,
		},
		{
			name:     "SES unknown type defaults to SoftCount",
			in:       BounceInput{Provider: EmailProviderKindSES, Type: "weird"},
			expected: BounceClassificationSoftCount,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyBounce(tc.in)
			assert.Equal(t, tc.expected, got)
		})
	}
}

func TestIsRetryExhaustedDiagnostic(t *testing.T) {
	cases := []struct {
		in       string
		expected bool
	}{
		{"", false},
		{"smtp; 550 4.4.7 Message expired: unable to deliver", true},
		{"550 4.4.7 message expired", true},
		{"Message expired", true},
		{"MESSAGE EXPIRED after retries", true},
		{"smtp; 421 4.4.1 connection refused", false},
		{"4.4.71 not a match", false}, // word-boundary guard
		{"some other error", false},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			assert.Equal(t, c.expected, isRetryExhaustedDiagnostic(c.in))
		})
	}
}

func TestDefaultSoftBounceThreshold(t *testing.T) {
	assert.Equal(t, 5, DefaultSoftBounceThreshold)
}

// TestClassifyDSNCode couvre le helper Veridian de classification par code DSN
// enrichi (Lot 2 cold bounce loop).
func TestClassifyDSNCode(t *testing.T) {
	hard := BounceClassificationHard
	soft := BounceClassificationSoftCount
	policy := BounceClassificationPolicyRefusal
	cases := []struct {
		in   string
		want *BounceClassification
	}{
		{"", nil},
		{"no code at all", nil},
		{"5.1.1", &hard},
		{"4.2.2", &soft},
		{"smtp; 550 5.7.1 blocked", &policy},
		{"smtp; 421 4.4.1 connection timed out", &soft},
		{"Status: 5.0.0", &hard},
		{"2.0.0 success-looking but not a bounce class", nil}, // 2.x is not 4/5
		{"prefix 4.7.28 throttled suffix", &soft},
		// 06/10/2026 : les quatre rejets reels de la campagne.
		{"5.1.10", &hard},                   // cotentin : adresse morte
		{"5.7.133", &policy},                // gizeh : refus de politique
		{"5.2.2", &soft},                    // abh : boite pleine
		{"5.4.14", &soft},                   // dallmayr : routage
		{"smtp; 550 5.2.1 disabled", &hard}, // autre 5.x.x : inchange, hard
		{"5.5.0", &hard},
		{"5.2.20", &hard}, // 5.2.2x != 5.2.2
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			got := classifyDSNCode(c.in)
			if c.want == nil {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, *c.want, *got)
		})
	}
}

// L'ordre des règles SMTP : le texte d'un refus de politique passe avant son code (fiche 124), jamais avant un « Relay access denied »
// dont l'origine est connue, et un libellé explicite du fournisseur garde le dernier mot.
func TestClassifyBounce_SMTP_PolicyTextBeforeCode(t *testing.T) {
	smtp := func(typ, sub, diag string) BounceClassification {
		return ClassifyBounce(BounceInput{Provider: EmailProviderKindSMTP, Type: typ, Subtype: sub, Diagnostic: diag})
	}
	const reputation = "smtp; 554 5.5.4 Your IP address 192.0.2.7 has a bad reputation"
	if got := smtp("Bounce", "5.5.4", reputation); got != BounceClassificationPolicyRefusal {
		t.Errorf("refus de réputation : %v, attendu refus de politique", got)
	}
	if got := smtp("Bounce", "5.5.4", "smtp; 554 5.5.4 Invalid arguments"); got != BounceClassificationHard {
		t.Errorf("même code sans texte de politique : %v, attendu rebond dur", got)
	}
	if got := smtp("HardBounce", "5.5.4", reputation); got != BounceClassificationHard {
		t.Errorf("libellé explicite : %v, attendu rebond dur", got)
	}
	if got := smtp("Bounce", "5.7.1", "554 5.7.1 Relay access denied, black list [veridian-remote-mta=externe:mx1.mail.ovh.net]"); got != BounceClassificationHard {
		t.Errorf("relais refusé par le destinataire : %v, attendu rebond dur", got)
	}
}

// 29/12/2026 : l'ordre des règles SMTP. Le texte passe avant le code dans les deux sens ; les fournisseurs qui rendent leur propre verdict
// ne sont pas concernés.
func TestClassifyBounce_TexteAvantCode(t *testing.T) {
	const morte, nous = "smtp; 550 no such address here", "smtp; 501 5.1.0 Emetteur invalide, Veuillez"
	for _, c := range []struct {
		nom  string
		in   BounceInput
		want BounceClassification
	}{
		{"adresse inexistante sous 5.7.0", BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.7.0", Diagnostic: morte}, BounceClassificationHard},
		{"refus de politique sans adresse en cause", BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.7.1", Diagnostic: "smtp; 554 5.7.1 Spam message rejected"}, BounceClassificationPolicyRefusal},
		{"expéditeur en cause sous 5.1.0", BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.1.0", Diagnostic: nous}, BounceClassificationPolicyRefusal},
		{"boîte pleine, même « inconnue »", BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.2.2", Diagnostic: "smtp; 552 5.2.2 user unknown or mailbox full"}, BounceClassificationSoftCount},
		{"SES garde son verdict", BounceInput{Provider: EmailProviderKindSES, Type: "Transient", Subtype: "General", Diagnostic: morte}, BounceClassificationSoftCount},
	} {
		if got := ClassifyBounce(c.in); got != c.want {
			t.Errorf("%s : %v, attendu %v", c.nom, got, c.want)
		}
	}
}

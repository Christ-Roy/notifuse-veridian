package bounces

import (
	"context"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Chaîne entière (25/12/2026, fiches 17 et 118) : un rapport Postfix RÉEL « 554 5.7.1 <adresse longue>: Relay access
// denied », au Diagnostic-Code replié sur deux lignes, est lu en entier par la boîte unifiée, puis classé selon QUI a
// refusé (Remote-MTA) : le serveur du destinataire, rejet définitif ; un de nos relais, échec temporaire et alerte. Cas
// de blogsanimauxj0 (8 rejets sur 15 coupés en « … : Relay access »).
const relayDeniedFoldedNDR = "From: MAILER-DAEMON@relais.agences-veridian.fr (Mail Delivery System)\r\n" +
	"To: bounce@agences-veridian.fr\r\n" +
	"Subject: Undelivered Mail Returned to Sender\r\n" +
	"Message-ID: <ndr-1@relais.agences-veridian.fr>\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Type: multipart/report; report-type=delivery-status;\r\n" +
	"\tboundary=\"RAD1\"\r\n" +
	"\r\n" +
	"--RAD1\r\n" +
	"Content-Type: text/plain; charset=us-ascii\r\n" +
	"\r\n" +
	"This is the mail system at host relais.agences-veridian.fr.\r\n" +
	"\r\n" +
	"--RAD1\r\n" +
	"Content-Type: message/delivery-status\r\n" +
	"\r\n" +
	"Reporting-MTA: dns; relais.agences-veridian.fr\r\n" +
	"\r\n" +
	"Final-Recipient: rfc822; contact.redaction@association-essai.example\r\n" +
	"Action: failed\r\n" +
	"Status: 5.7.1\r\n" +
	"Remote-MTA: dns; mx.association-essai.example\r\n" +
	"Diagnostic-Code: smtp; 554 5.7.1\r\n" +
	"    <contact.redaction@association-essai.example>: Relay access\r\n" +
	"    denied\r\n" +
	"\r\n" +
	"--RAD1--\r\n"

// relayNDR : le même rapport, Remote-MTA au choix.
func relayNDR(remote string) []byte {
	return []byte(strings.Replace(relayDeniedFoldedNDR, "Remote-MTA: dns; mx.association-essai.example",
		"Remote-MTA: dns; "+remote, 1))
}

// chainApply : la boîte unifiée lit le rapport (ParseRaw, Classify), puis l'applicateur le remet à la chaîne.
func chainApply(t *testing.T, raw []byte) (Outcome, *fakeWebhooks, *recLogger) {
	t.Helper()
	p, err := mailbox.ParseRaw(raw)
	require.NoError(t, err)
	v := mailbox.Classify(p, raw, false)
	require.Equal(t, mailbox.KindBounceHard, v.Kind, "rebond définitif lu : %+v", v)
	require.NotNil(t, v.DSN)
	require.Equal(t, "contact.redaction@association-essai.example", v.Recipient)
	assert.Contains(t, v.DSN.Diagnostic, "Relay access denied", "le diagnostic replié est lu en entier")
	a, wh, _, log := newRelayApplier()
	out, err := a.Apply(context.Background(), "ws", mailbox.Bounce{ProfileID: "smtp-a", SentMessageID: "ws_1",
		Recipient: v.Recipient, Code: v.DSN.Code, Diagnostic: v.DSN.Diagnostic, Severity: v.DSN.Severity,
		RemoteMTA: v.DSN.RemoteMTA, ReportingMTA: v.DSN.ReportingMTA})
	require.NoError(t, err)
	return out, wh, log
}

// Le serveur du destinataire refuse : rejet DÉFINITIF (adresse morte, VER-220), contact bloqué.
func TestRelayAccessDenied_FoldedRealDSN_ByRecipientServerIsHard(t *testing.T) {
	out, wh, log := chainApply(t, relayNDR("mx.association-essai.example"))
	assert.Equal(t, domain.BounceClassificationHard, out.Class)
	assert.Contains(t, wh.got[0].DiagnosticCode, "[veridian-remote-mta=externe:mx.association-essai.example]")
	assert.Empty(t, *log.errors)
}

// Essai rouge (infra, 25/12/2026) : le même texte replié émis par NOTRE relais reste un échec temporaire et sonne.
func TestRelayAccessDenied_FoldedRealDSN_ByOurRelayStaysTemporaryAndAlerts(t *testing.T) {
	for _, remote := range []string{"relais.agences-veridian.fr", "smtp.messagerie-nord-776.fr"} {
		out, wh, log := chainApply(t, relayNDR(remote))
		assert.Equal(t, domain.BounceClassificationSoftCount, out.Class, remote)
		assert.Zero(t, out.Exited, remote)
		assert.Contains(t, wh.got[0].DiagnosticCode, "[veridian-remote-mta=notre-relais:"+remote+"]")
		require.Len(t, *log.errors, 1, remote)
		assert.Contains(t, (*log.errors)[0]["msg"], RelayDeniedByOurRelayLog)
	}
}

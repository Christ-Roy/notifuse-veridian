package veridian_ndr

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Rapport Postfix réel (forme du 24/12, blogsanimauxj0) : adresse longue, Diagnostic-Code replié sur deux lignes.
const foldedRelayDeniedNDR = "From: MAILER-DAEMON@relais.agences-veridian.fr (Mail Delivery System)\r\n" +
	"To: bounce@agences-veridian.fr\r\n" +
	"Subject: Undelivered Mail Returned to Sender\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Type: multipart/report; report-type=delivery-status;\r\n" +
	"\tboundary=\"FOLD1\"\r\n" +
	"\r\n" +
	"--FOLD1\r\n" +
	"Content-Type: text/plain; charset=us-ascii\r\n" +
	"\r\n" +
	"This is the mail system at host relais.agences-veridian.fr.\r\n" +
	"\r\n" +
	"--FOLD1\r\n" +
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
	"--FOLD1--\r\n"

func TestDiagnosticField_FoldedLinesAreJoined(t *testing.T) {
	res := Parse([]byte(foldedRelayDeniedNDR), "MAILER-DAEMON@relais.agences-veridian.fr", "Undelivered Mail Returned to Sender")
	require.True(t, res.IsNDR)
	assert.Equal(t, "5.7.1", res.DSNCode)
	assert.Equal(t, "smtp; 554 5.7.1 <contact.redaction@association-essai.example>: Relay access denied", res.DiagnosticCode)
}

func TestDiagnosticField(t *testing.T) {
	assert.Equal(t, "", diagnosticField("Status: 5.1.1\r\nAction: failed\r\n"))
	assert.Equal(t, "smtp; 550 5.1.1 User unknown", diagnosticField("Status: 5.1.1\r\nDiagnostic-Code: smtp; 550 5.1.1 User unknown\r\nRemote-MTA: x\r\n"))
	assert.Equal(t, "smtp; 554 5.7.1 <a@b.fr>: Relay access denied",
		diagnosticField("diagnostic-code: smtp; 554 5.7.1 <a@b.fr>: Relay\n\taccess denied\nX-Next: 1\n"), "tabulation, LF seul, casse")
	assert.Equal(t, "smtp; 550 x", diagnosticField("Diagnostic-Code: smtp; 550 x\r\n\r\n  pas une continuation\r\n"), "une ligne vide clôt le champ")
}

// Repli heuristique (rapport sans Content-Type structuré) : le champ replié est lu en entier aussi.
func TestDiagnosticField_HeuristicPathUnfolds(t *testing.T) {
	raw := "From: MAILER-DAEMON@x.fr\r\nSubject: Undelivered Mail Returned to Sender\r\n\r\n" +
		"Final-Recipient: rfc822; a@b.fr\r\nStatus: 5.7.1\r\nDiagnostic-Code: smtp; 554 5.7.1 <a@b.fr>:\r\n Relay access denied\r\n"
	res := Parse([]byte(raw), "MAILER-DAEMON@x.fr", "Undelivered Mail Returned to Sender")
	assert.Contains(t, res.DiagnosticCode, "Relay access denied")
}

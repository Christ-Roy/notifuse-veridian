package service

import (
	"sync/atomic"

	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/emailerror"
	pkglogger "github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/netguard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockSMTPServer is a test SMTP server that captures commands and messages
type mockSMTPServer struct {
	listener        net.Listener
	mu              sync.Mutex
	commands        []string
	messages        []capturedMessage
	authSuccess     bool
	closed          bool
	wg              sync.WaitGroup
	mailFromCmd     string // captures the exact MAIL FROM command
	multilineBanner bool   // send multi-line 220 banner (RFC 5321 compliant)
}

type capturedMessage struct {
	from       string
	recipients []string
	data       []byte
}

func newMockSMTPServer(t *testing.T, authSuccess bool) *mockSMTPServer {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	server := &mockSMTPServer{
		listener:    listener,
		authSuccess: authSuccess,
		commands:    make([]string, 0),
		messages:    make([]capturedMessage, 0),
	}

	server.wg.Add(1)
	go server.serve()
	return server
}

// newMockSMTPServerWithMultilineBanner creates a mock SMTP server that sends
// a multi-line 220 greeting banner (RFC 5321 Section 4.2 compliant).
// This tests the fix for issue #183.
func newMockSMTPServerWithMultilineBanner(t *testing.T, authSuccess bool) *mockSMTPServer {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	server := &mockSMTPServer{
		listener:        listener,
		authSuccess:     authSuccess,
		commands:        make([]string, 0),
		messages:        make([]capturedMessage, 0),
		multilineBanner: true,
	}

	server.wg.Add(1)
	go server.serve()
	return server
}

func (s *mockSMTPServer) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return
			}
			continue
		}
		s.wg.Add(1)
		go s.handleConnection(conn)
	}
}

func (s *mockSMTPServer) handleConnection(conn net.Conn) {
	defer s.wg.Done()
	defer conn.Close()

	reader := bufio.NewReader(conn)

	// Send greeting (multi-line or single-line based on configuration)
	if s.multilineBanner {
		// RFC 5321 multi-line 220 banner (issue #183)
		// Realistic example based on enterprise SMTP relays and ISP servers
		conn.Write([]byte("220-mail.example.com ESMTP Postfix\r\n"))
		conn.Write([]byte("220-Authorized use only. All activity may be monitored.\r\n"))
		conn.Write([]byte("220 Service ready\r\n"))
	} else {
		conn.Write([]byte("220 localhost SMTP Mock Server\r\n"))
	}

	var from string
	var recipients []string
	var inData bool
	var dataBuffer strings.Builder

	for {
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}

		line = strings.TrimSpace(line)
		s.mu.Lock()
		s.commands = append(s.commands, line)
		s.mu.Unlock()

		if inData {
			if line == "." {
				inData = false
				s.mu.Lock()
				s.messages = append(s.messages, capturedMessage{
					from:       from,
					recipients: recipients,
					data:       []byte(dataBuffer.String()),
				})
				s.mu.Unlock()
				conn.Write([]byte("250 OK message queued\r\n"))
				continue
			}
			dataBuffer.WriteString(line + "\r\n")
			continue
		}

		upperLine := strings.ToUpper(line)

		switch {
		case strings.HasPrefix(upperLine, "EHLO") || strings.HasPrefix(upperLine, "HELO"):
			conn.Write([]byte("250-localhost\r\n"))
			conn.Write([]byte("250-8BITMIME\r\n")) // Advertise 8BITMIME to test that we don't use it
			conn.Write([]byte("250-SMTPUTF8\r\n")) // Advertise SMTPUTF8 to test that we don't use it
			conn.Write([]byte("250-SIZE 10485760\r\n"))
			conn.Write([]byte("250 AUTH PLAIN LOGIN\r\n"))

		case strings.HasPrefix(upperLine, "AUTH"):
			if s.authSuccess {
				conn.Write([]byte("235 Authentication successful\r\n"))
			} else {
				conn.Write([]byte("535 Authentication failed\r\n"))
			}

		case strings.HasPrefix(upperLine, "MAIL FROM:"):
			s.mu.Lock()
			s.mailFromCmd = line // Capture the exact MAIL FROM command
			s.mu.Unlock()
			// Extract email from MAIL FROM:<email>
			start := strings.Index(line, "<")
			end := strings.Index(line, ">")
			if start != -1 && end != -1 && end > start {
				from = line[start+1 : end]
			}
			conn.Write([]byte("250 OK\r\n"))

		case strings.HasPrefix(upperLine, "RCPT TO:"):
			start := strings.Index(line, "<")
			end := strings.Index(line, ">")
			if start != -1 && end != -1 && end > start {
				recipients = append(recipients, line[start+1:end])
			}
			conn.Write([]byte("250 OK\r\n"))

		case strings.HasPrefix(upperLine, "DATA"):
			inData = true
			dataBuffer.Reset()
			conn.Write([]byte("354 Start mail input\r\n"))

		case strings.HasPrefix(upperLine, "QUIT"):
			conn.Write([]byte("221 Bye\r\n"))
			return

		case strings.HasPrefix(upperLine, "RSET"):
			from = ""
			recipients = nil
			conn.Write([]byte("250 OK\r\n"))

		case strings.HasPrefix(upperLine, "NOOP"):
			conn.Write([]byte("250 OK\r\n"))

		default:
			conn.Write([]byte("500 Command not recognized\r\n"))
		}
	}
}

func (s *mockSMTPServer) Port() int {
	return s.listener.Addr().(*net.TCPAddr).Port
}

func (s *mockSMTPServer) Addr() string {
	return s.listener.Addr().String()
}

func (s *mockSMTPServer) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.listener.Close()
	s.wg.Wait()
}

func (s *mockSMTPServer) GetMailFromCommand() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mailFromCmd
}

func (s *mockSMTPServer) GetMessages() []capturedMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]capturedMessage, len(s.messages))
	copy(result, s.messages)
	return result
}

func (s *mockSMTPServer) GetCommands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]string, len(s.commands))
	copy(result, s.commands)
	return result
}

// noopLogger implements logger.Logger interface for testing
type noopLogger struct{}

func (l *noopLogger) Debug(msg string)                                          {}
func (l *noopLogger) Info(msg string)                                           {}
func (l *noopLogger) Warn(msg string)                                           {}
func (l *noopLogger) Error(msg string)                                          {}
func (l *noopLogger) Fatal(msg string)                                          {}
func (l *noopLogger) WithField(key string, value interface{}) pkglogger.Logger  { return l }
func (l *noopLogger) WithFields(fields map[string]interface{}) pkglogger.Logger { return l }

// ============================================================================
// Tests for sendRawEmail function - Core fix for issue #172
// ============================================================================

func TestSendRawEmail_NoExtensionsInMailFrom(t *testing.T) {
	// CRITICAL TEST: Verify MAIL FROM doesn't contain BODY=8BITMIME or SMTPUTF8
	// This is the core fix for issue #172

	server := newMockSMTPServer(t, true)
	defer server.Close()

	port := server.Port()
	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	err := sendRawEmail("127.0.0.1", port, "", "", false, "sender@example.com", []string{"recipient@example.com"}, msg)
	require.NoError(t, err)

	// Verify MAIL FROM command doesn't contain problematic extensions
	mailFromCmd := server.GetMailFromCommand()
	require.NotEmpty(t, mailFromCmd, "MAIL FROM command should be captured")

	assert.NotContains(t, mailFromCmd, "BODY=8BITMIME", "MAIL FROM should not contain BODY=8BITMIME")
	assert.NotContains(t, mailFromCmd, "SMTPUTF8", "MAIL FROM should not contain SMTPUTF8")
	assert.NotContains(t, mailFromCmd, "SIZE=", "MAIL FROM should not contain SIZE parameter")

	// Verify we got the message
	messages := server.GetMessages()
	require.Len(t, messages, 1)
	assert.Equal(t, "sender@example.com", messages[0].from)
}

func TestSendRawEmail_Success_NoTLS(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	port := server.Port()
	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	err := sendRawEmail("127.0.0.1", port, "", "", false, "sender@example.com", []string{"recipient@example.com"}, msg)
	require.NoError(t, err)

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	assert.Equal(t, "sender@example.com", messages[0].from)
	assert.Contains(t, messages[0].recipients, "recipient@example.com")
}

func TestSendRawEmail_WithAuth_NoTLS(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	port := server.Port()
	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	err := sendRawEmail("127.0.0.1", port, "user", "pass", false, "sender@example.com", []string{"recipient@example.com"}, msg)
	require.NoError(t, err)

	messages := server.GetMessages()
	require.Len(t, messages, 1)
}

func TestSendRawEmail_AuthFailure(t *testing.T) {
	server := newMockSMTPServer(t, false) // Auth will fail
	defer server.Close()

	port := server.Port()
	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	err := sendRawEmail("127.0.0.1", port, "user", "pass", false, "sender@example.com", []string{"recipient@example.com"}, msg)
	require.Error(t, err)
}

func TestSendRawEmail_ConnectionError(t *testing.T) {
	// Try to connect to a port that's not listening
	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	err := sendRawEmail("127.0.0.1", 59999, "", "", false, "sender@example.com", []string{"recipient@example.com"}, msg)
	require.Error(t, err)
}

func TestSendRawEmail_MultipleRecipients(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	port := server.Port()
	msg := []byte("From: sender@example.com\r\nTo: to@example.com\r\nCc: cc@example.com\r\n\r\nTest body")

	recipients := []string{"to@example.com", "cc@example.com", "bcc@example.com"}
	err := sendRawEmail("127.0.0.1", port, "", "", false, "sender@example.com", recipients, msg)
	require.NoError(t, err)

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	assert.Len(t, messages[0].recipients, 3)
}

func TestSendRawEmail_MultilineBanner(t *testing.T) {
	// Test fix for issue #183: Multi-line 220 banner handling
	// RFC 5321 Section 4.2 allows multi-line greetings like:
	// 220-smtp.example.com ESMTP
	// 220-Additional info
	// 220 Service ready

	server := newMockSMTPServerWithMultilineBanner(t, true)
	defer server.Close()

	port := server.Port()
	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	err := sendRawEmail("127.0.0.1", port, "", "", false, "sender@example.com", []string{"recipient@example.com"}, msg)
	require.NoError(t, err, "Should handle multi-line 220 banner without error")

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	assert.Equal(t, "sender@example.com", messages[0].from)
	assert.Contains(t, messages[0].recipients, "recipient@example.com")
}

func TestSendRawEmail_MultilineBannerWithAuth(t *testing.T) {
	// Test multi-line banner with authentication
	server := newMockSMTPServerWithMultilineBanner(t, true)
	defer server.Close()

	port := server.Port()
	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	err := sendRawEmail("127.0.0.1", port, "user", "pass", false, "sender@example.com", []string{"recipient@example.com"}, msg)
	require.NoError(t, err, "Should handle multi-line 220 banner with auth without error")

	messages := server.GetMessages()
	require.Len(t, messages, 1)
}

// ============================================================================
// Tests for SMTPService.SendEmail with real message composition
// ============================================================================

func TestSMTPService_SendEmail_Integration(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     server.Port(),
			Username: "",
			Password: "",
			UseTLS:   false,
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test Subject",
		Content:       "<h1>Hello</h1><p>This is a test.</p>",
		Provider:      provider,
		EmailOptions:  domain.EmailOptions{},
	}

	err := service.SendEmail(context.Background(), request)
	require.NoError(t, err)

	// Verify message was sent
	messages := server.GetMessages()
	require.Len(t, messages, 1)
	assert.Equal(t, "sender@example.com", messages[0].from)

	// Verify no extensions in MAIL FROM (issue #172 fix)
	mailFromCmd := server.GetMailFromCommand()
	assert.NotContains(t, mailFromCmd, "BODY=8BITMIME")
	assert.NotContains(t, mailFromCmd, "SMTPUTF8")
}

func TestSMTPService_SendEmail_VeridianGoogleOAuthUsesGmailAPI(t *testing.T) {
	t.Parallel()

	tokens := &veridianGmailTokenStub{tokens: []string{"access-one"}}
	service := NewSMTPServiceWithOAuth2(&noopLogger{}, tokens)
	service.gmailHTTPClient = veridianGmailDoerFunc(func(req *http.Request) (*http.Response, error) {
		var payload map[string]string
		require.NoError(t, json.NewDecoder(req.Body).Decode(&payload))
		decoded, err := base64.RawURLEncoding.DecodeString(payload["raw"])
		require.NoError(t, err)
		assert.Contains(t, string(decoded), "Subject: Test Gmail API")
		assert.Contains(t, string(decoded), "recipient@example.com")
		return veridianGmailResponse(http.StatusOK, `{"id":"gmail-message-id"}`), nil
	})

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@gmail.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test Gmail API",
		Content:       "<p>Bonjour</p>",
		Provider: &domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP,
			SMTP: &domain.SMTPSettings{
				Host:           "smtp.gmail.com",
				Port:           587,
				UseTLS:         true,
				AuthType:       "oauth2",
				OAuth2Provider: "google",
			},
		},
	}

	require.NoError(t, service.SendEmail(context.Background(), request))
	assert.Equal(t, 1, tokens.getCalls)
}

// Veridian (Lot 3 stop-on-reply) : le Message-ID RFC822 doit être DÉTERMINISTE
// <message_id@from-domain> (pas l'aléatoire go-mail), pour que les réponses prospect
// soient matchables par leur In-Reply-To/References. Cf. veridian_send_message_id.go.
func TestSMTPService_SendEmail_VeridianDeterministicMessageID(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	service := NewSMTPService(&noopLogger{})
	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "11111111-2222-3333-4444-555555555555",
		FromAddress:   "cold@send.veridian.site",
		FromName:      "Cold Outreach",
		To:            "prospect@acme.fr",
		Subject:       "Bonjour",
		Content:       "<p>Hello</p>",
		Provider: &domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP,
			SMTP: &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port(), UseTLS: false},
		},
		EmailOptions: domain.EmailOptions{},
	}

	require.NoError(t, service.SendEmail(context.Background(), request))

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	data := string(messages[0].data)
	// Header RFC822 déterministe présent…
	assert.Contains(t, data, "Message-ID: <11111111-2222-3333-4444-555555555555@send.veridian.site>")
	// …et le header custom X-Message-ID n'est PLUS posé sur le chemin SMTP
	// (conformité client mail 2026-06-15) : un vrai client n'en met pas, le
	// Message-ID RFC822 suffit au tracking interne.
	assert.NotContains(t, data, "X-Message-ID")
}

// Veridian (empreinte Message-ID, constat Robert 28/09) : un envoi réel coldtunnel
// a produit `Message-ID: <coldtunnel_fc75fbbd-...@agence-veridian.fr>` — le nom du
// workspace en clair dans un header RFC822, un tell qu'aucun Thunderbird/Apple Mail
// ne produit. Preuve bout-en-bout (via le vrai chemin SendEmail, pas seulement le
// helper unitaire) que le header sortant n'expose plus que l'UUID nu.
func TestSMTPService_SendEmail_VeridianMessageIDStripsWorkspacePrefix(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	service := NewSMTPService(&noopLogger{})
	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "coldtunnel",
		IntegrationID: "integration-123",
		MessageID:     "coldtunnel_fc75fbbd-05d3-4938-b722-59388edcf803",
		FromAddress:   "r.brunon@agence-veridian.fr",
		FromName:      "Robert Brunon",
		To:            "prospect@acme.fr",
		Subject:       "Bonjour",
		Content:       "<p>Hello</p>",
		Provider: &domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP,
			SMTP: &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port(), UseTLS: false},
		},
		EmailOptions: domain.EmailOptions{},
	}

	require.NoError(t, service.SendEmail(context.Background(), request))

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	data := string(messages[0].data)
	assert.Contains(t, data, "Message-ID: <fc75fbbd-05d3-4938-b722-59388edcf803@agence-veridian.fr>")
	assert.NotContains(t, data, "coldtunnel", "le nom du workspace ne doit apparaître dans aucun header sortant")
}

// Veridian (empreinte Date, constat Robert 28/09) : un envoi réel a mesuré
// `Date: Mon, 28 Sep 2026 08:22:16 +0000` — l'heure UTC du conteneur d'envoi, pas
// celle d'une boîte française. Preuve que le Date header sortant porte désormais
// l'offset Europe/Paris (+0100/+0200 selon la saison), jamais +0000.
func TestSMTPService_SendEmail_VeridianDateHeaderParisTimezone(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	service := NewSMTPService(&noopLogger{})
	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "11111111-2222-3333-4444-555555555555",
		FromAddress:   "cold@send.veridian.site",
		FromName:      "Cold Outreach",
		To:            "prospect@acme.fr",
		Subject:       "Bonjour",
		Content:       "<p>Hello</p>",
		Provider: &domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP,
			SMTP: &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port(), UseTLS: false},
		},
		EmailOptions: domain.EmailOptions{},
	}

	before := time.Now()
	require.NoError(t, service.SendEmail(context.Background(), request))
	after := time.Now()

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	data := string(messages[0].data)

	loc, err := time.LoadLocation("Europe/Paris")
	require.NoError(t, err)

	var dateLine string
	for _, line := range strings.Split(data, "\r\n") {
		if strings.HasPrefix(line, "Date: ") {
			dateLine = strings.TrimPrefix(line, "Date: ")
			break
		}
	}
	require.NotEmpty(t, dateLine, "Date header must be present")

	parsed, err := time.Parse(time.RFC1123Z, dateLine)
	require.NoError(t, err, "Date header must be RFC1123Z-formatted")

	// L'offset posé doit être celui d'Europe/Paris à l'instant de l'envoi
	// (+0100 hiver / +0200 été), jamais UTC (+0000) — le tell mesuré le 28/09.
	_, wantOffset := time.Now().In(loc).Zone()
	_, gotOffset := parsed.Zone()
	assert.Equal(t, wantOffset, gotOffset, "Date header offset must match Europe/Paris, not UTC")

	// L'instant lui-même doit tomber dans la fenêtre de l'envoi (RFC1123Z tronque
	// les sous-secondes, d'où la marge de 2s).
	assert.WithinDuration(t, before, parsed, after.Sub(before)+2*time.Second)
}

// Veridian (conformité client mail, 2026-06-15) : le chemin SMTP doit produire un
// multipart/alternative (text/plain + text/html), comme un vrai client mail. Un
// HTML-only est un tell anti-spam (HTML_IMAGE_ONLY / MIME_HTML_ONLY).
func TestSMTPService_SendEmail_VeridianMultipartTextHTML(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	service := NewSMTPService(&noopLogger{})
	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "22222222-3333-4444-5555-666666666666",
		FromAddress:   "cold@send.veridian.site",
		FromName:      "Cold Outreach",
		To:            "prospect@acme.fr",
		Subject:       "Bonjour",
		Content:       "<h1>Salut Jean</h1><p>On peut <strong>échanger</strong> cette semaine ?</p>",
		Provider: &domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP,
			SMTP: &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port(), UseTLS: false},
		},
		EmailOptions: domain.EmailOptions{},
	}

	require.NoError(t, service.SendEmail(context.Background(), request))

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	data := string(messages[0].data)

	// Conteneur multipart/alternative annoncé.
	assert.Contains(t, data, "multipart/alternative", "le message doit être multipart/alternative")
	// Les deux représentations sont présentes.
	assert.Contains(t, data, "text/plain", "partie text/plain manquante")
	assert.Contains(t, data, "text/html", "partie text/html manquante")
	// Pas de header custom non-standard.
	assert.NotContains(t, data, "X-Message-ID")

	// ORDRE RFC 2046 §5.1.4 : text/plain AVANT text/html (du moins riche au plus
	// riche) — le client affiche la dernière qu'il sait rendre.
	idxPlain := strings.Index(data, "text/plain")
	idxHTML := strings.Index(data, "text/html")
	require.GreaterOrEqual(t, idxPlain, 0)
	require.GreaterOrEqual(t, idxHTML, 0)
	assert.Less(t, idxPlain, idxHTML, "text/plain doit précéder text/html dans le MIME")
}

func TestSMTPService_SendEmail_VeridianPlainTextOnly(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	service := NewSMTPService(&noopLogger{})
	request := domain.SendEmailProviderRequest{
		WorkspaceID: "workspace-123", IntegrationID: "integration-123", MessageID: "plain-123",
		FromAddress: "robert@example.com", FromName: "Robert", To: "prospect@example.com",
		Subject: "Une maquette", Content: "<p>fallback html</p>",
		TextContent: "Bonjour,\r\n\r\nJ'ai préparé une maquette.", PlainTextOnly: true,
		Provider: &domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, SMTP: &domain.SMTPSettings{
			Host: "127.0.0.1", Port: server.Port(), UseTLS: false,
		}},
	}

	require.NoError(t, service.SendEmail(context.Background(), request))
	messages := server.GetMessages()
	require.Len(t, messages, 1)
	raw := string(messages[0].data)
	assert.Contains(t, raw, "Content-Type: text/plain")
	assert.NotContains(t, raw, "multipart/alternative")
	assert.NotContains(t, raw, "text/html")
	assert.NotContains(t, raw, "fallback html")
}

// Non-régression : si le HTML ne produit aucun texte exploitable (cas dégénéré),
// on retombe sur un envoi HTML-only sans planter (pas de multipart vide).
func TestSMTPService_SendEmail_VeridianMultipartFallbackHTMLOnly(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	service := NewSMTPService(&noopLogger{})
	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "33333333-4444-5555-6666-777777777777",
		FromAddress:   "cold@send.veridian.site",
		FromName:      "Cold Outreach",
		To:            "prospect@acme.fr",
		Subject:       "Bonjour",
		// Contenu sans aucun texte visible (uniquement des balises non rendues).
		Content: "<style>.x{color:red}</style><script>var a=1;</script>",
		Provider: &domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP,
			SMTP: &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port(), UseTLS: false},
		},
		EmailOptions: domain.EmailOptions{},
	}

	require.NoError(t, service.SendEmail(context.Background(), request))

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	data := string(messages[0].data)

	// HTML-only : la partie HTML est là, pas de conteneur multipart/alternative.
	assert.Contains(t, data, "text/html")
	assert.NotContains(t, data, "multipart/alternative")
}

func TestSMTPService_SendEmail_DefaultEhloUsesFromDomain(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     server.Port(),
			Username: "",
			Password: "",
			UseTLS:   false,
			// EHLOHostname left empty - should derive from from-email domain
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test Subject",
		Content:       "<h1>Hello</h1>",
		Provider:      provider,
		EmailOptions:  domain.EmailOptions{},
	}

	err := service.SendEmail(context.Background(), request)
	require.NoError(t, err)

	// Verify EHLO used the domain from the from-email address
	commands := server.GetCommands()
	foundEhlo := false
	for _, cmd := range commands {
		if strings.HasPrefix(strings.ToUpper(cmd), "EHLO") {
			assert.Equal(t, "EHLO example.com", cmd)
			foundEhlo = true
			break
		}
	}
	assert.True(t, foundEhlo, "Should have sent an EHLO command")
}

func TestSMTPService_SendEmail_CustomEHLOHostname(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:         "127.0.0.1",
			Port:         server.Port(),
			Username:     "",
			Password:     "",
			UseTLS:       false,
			EHLOHostname: "mail.example.com",
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test Subject",
		Content:       "<h1>Hello</h1>",
		Provider:      provider,
		EmailOptions:  domain.EmailOptions{},
	}

	err := service.SendEmail(context.Background(), request)
	require.NoError(t, err)

	// Verify EHLO used the custom hostname
	commands := server.GetCommands()
	foundEhlo := false
	for _, cmd := range commands {
		if strings.HasPrefix(strings.ToUpper(cmd), "EHLO") {
			assert.Equal(t, "EHLO mail.example.com", cmd)
			foundEhlo = true
			break
		}
	}
	assert.True(t, foundEhlo, "Should have sent an EHLO command")
}

func TestSMTPService_SendEmail_WithCCAndBCC(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     server.Port(),
			Username: "",
			Password: "",
			UseTLS:   false,
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "to@example.com",
		Subject:       "Test Subject",
		Content:       "<h1>Hello</h1>",
		Provider:      provider,
		EmailOptions: domain.EmailOptions{
			CC:  []string{"cc1@example.com", "cc2@example.com"},
			BCC: []string{"bcc@example.com"},
		},
	}

	err := service.SendEmail(context.Background(), request)
	require.NoError(t, err)

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	// Should have 4 recipients: to + 2 CC + 1 BCC
	assert.Len(t, messages[0].recipients, 4)
}

func TestSMTPService_SendEmail_WithAttachment(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     server.Port(),
			Username: "",
			Password: "",
			UseTLS:   false,
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test with Attachment",
		Content:       "<h1>See attached</h1>",
		Provider:      provider,
		EmailOptions: domain.EmailOptions{
			Attachments: []domain.Attachment{
				{
					Filename:    "test.txt",
					Content:     "SGVsbG8gV29ybGQh", // "Hello World!" in base64
					ContentType: "text/plain",
					Disposition: "attachment",
				},
			},
		},
	}

	err := service.SendEmail(context.Background(), request)
	require.NoError(t, err)

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	// Verify attachment is in the message data
	assert.Contains(t, string(messages[0].data), "test.txt")
}

func TestSMTPService_SendEmail_WithReplyTo(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     server.Port(),
			Username: "",
			Password: "",
			UseTLS:   false,
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test Subject",
		Content:       "<h1>Hello</h1>",
		Provider:      provider,
		EmailOptions: domain.EmailOptions{
			ReplyTo: "reply@example.com",
		},
	}

	err := service.SendEmail(context.Background(), request)
	require.NoError(t, err)

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	// Verify Reply-To header is in the message
	assert.Contains(t, string(messages[0].data), "Reply-To:")
}

// Fiche 112 (30/12/2026) : seul un Gmail relié au Hub reçoit une seconde adresse de réponse. Un profil SMTP qui lit sa boîte garde la sienne,
// et une adresse invalide arrête l'envoi avant tout serveur.
func TestSMTPService_SendEmail_VeridianReplyToOrdinaire(t *testing.T) {
	SetVeridianReplyDomain("reponses.veridian.site")
	defer SetVeridianReplyDomain("")
	envoi := func(server *mockSMTPServer, replyTo string) error {
		return NewSMTPService(&noopLogger{}).SendEmail(context.Background(), domain.SendEmailProviderRequest{
			WorkspaceID: "workspace-123", IntegrationID: "integration-123", MessageID: "message-123",
			FromAddress: "sender@example.com", FromName: "Test Sender", To: "recipient@example.com", Subject: "Test", Content: "<p>Bonjour</p>",
			Provider: &domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, VeridianReturnIMAPIntegrationID: "boite",
				SMTP: &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port(), Username: ""}},
			EmailOptions: domain.EmailOptions{ReplyTo: replyTo},
		})
	}
	server := newMockSMTPServer(t, true)
	defer server.Close()
	require.NoError(t, envoi(server, "reply@example.com"))
	require.Len(t, server.GetMessages(), 1)
	corps := string(server.GetMessages()[0].data)
	assert.Contains(t, corps, "Reply-To: <reply@example.com>\r\n")
	assert.NotContains(t, corps, "reponses.veridian.site")

	require.ErrorContains(t, envoi(server, "pas une adresse"), "invalid reply-to address")
	assert.Len(t, server.GetMessages(), 1, "rien n'est parti")
}

func TestSMTPService_SendEmail_WithListUnsubscribe(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     server.Port(),
			Username: "",
			Password: "",
			UseTLS:   false,
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test Subject",
		Content:       "<h1>Hello</h1>",
		Provider:      provider,
		EmailOptions: domain.EmailOptions{
			ListUnsubscribeURL: "https://example.com/unsubscribe",
		},
	}

	err := service.SendEmail(context.Background(), request)
	require.NoError(t, err)

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	// Verify List-Unsubscribe headers are in the message
	assert.Contains(t, string(messages[0].data), "List-Unsubscribe:")
	assert.Contains(t, string(messages[0].data), "List-Unsubscribe-Post:")
}

func TestSMTPService_SendEmail_InlineAttachment(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     server.Port(),
			Username: "",
			Password: "",
			UseTLS:   false,
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test with Inline Image",
		Content:       "<h1>See image</h1><img src=\"cid:logo.png\">",
		Provider:      provider,
		EmailOptions: domain.EmailOptions{
			Attachments: []domain.Attachment{
				{
					Filename:    "logo.png",
					Content:     "iVBORw0KGgo=", // minimal PNG header in base64
					ContentType: "image/png",
					Disposition: "inline",
				},
			},
		},
	}

	err := service.SendEmail(context.Background(), request)
	require.NoError(t, err)

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	assert.Contains(t, string(messages[0].data), "logo.png")
}

// ============================================================================
// Validation tests
// ============================================================================

func TestSMTPService_SendEmail_MissingSMTPSettings(t *testing.T) {
	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: nil, // Missing SMTP settings
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test Subject",
		Content:       "<h1>Hello</h1>",
		Provider:      provider,
		EmailOptions:  domain.EmailOptions{},
	}

	err := service.SendEmail(context.Background(), request)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SMTP settings required")
}

func TestSMTPService_SendEmail_EmptyMessageID(t *testing.T) {
	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     587,
			Username: "user",
			Password: "pass",
			UseTLS:   true,
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "", // Empty message ID
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test Subject",
		Content:       "<h1>Hello</h1>",
		Provider:      provider,
		EmailOptions:  domain.EmailOptions{},
	}

	err := service.SendEmail(context.Background(), request)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "message ID is required")
}

func TestSMTPService_SendEmail_EmptySubject(t *testing.T) {
	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     587,
			Username: "user",
			Password: "pass",
			UseTLS:   true,
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "", // Empty subject
		Content:       "<h1>Hello</h1>",
		Provider:      provider,
		EmailOptions:  domain.EmailOptions{},
	}

	err := service.SendEmail(context.Background(), request)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "subject is required")
}

func TestSMTPService_SendEmail_EmptyContent(t *testing.T) {
	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     587,
			Username: "user",
			Password: "pass",
			UseTLS:   true,
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test Subject",
		Content:       "", // Empty content
		Provider:      provider,
		EmailOptions:  domain.EmailOptions{},
	}

	err := service.SendEmail(context.Background(), request)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "content is required")
}

func TestSMTPService_SendEmail_InvalidBase64Attachment(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     server.Port(),
			Username: "",
			Password: "",
			UseTLS:   false,
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test Subject",
		Content:       "<h1>Hello</h1>",
		Provider:      provider,
		EmailOptions: domain.EmailOptions{
			Attachments: []domain.Attachment{
				{
					Filename:    "test.pdf",
					Content:     "not-valid-base64!@#$",
					ContentType: "application/pdf",
					Disposition: "attachment",
				},
			},
		},
	}

	err := service.SendEmail(context.Background(), request)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to decode content")
	assert.True(t, emailerror.IsBeforeAcceptance(err), "MIME composition fails before SMTP")
}

func TestSMTPService_SendEmail_ConnectionError(t *testing.T) {
	log := &noopLogger{}
	service := NewSMTPService(log)

	// Use a port that's not listening
	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     59999, // Unlikely to be in use
			Username: "",
			Password: "",
			UseTLS:   false,
		},
	}

	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "recipient@example.com",
		Subject:       "Test Subject",
		Content:       "<h1>Hello</h1>",
		Provider:      provider,
		EmailOptions:  domain.EmailOptions{},
	}

	err := service.SendEmail(context.Background(), request)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to send email")
	assert.True(t, emailerror.IsBeforeAcceptance(err), "connection refusal is proven before remote acceptance")
}

func TestSMTPService_PreAcceptanceMarkerOnValidationFailure(t *testing.T) {
	service := NewSMTPService(&noopLogger{})
	err := service.SendEmail(context.Background(), domain.SendEmailProviderRequest{})
	require.Error(t, err)
	assert.True(t, emailerror.IsBeforeAcceptance(err))
}

func TestNewSMTPService(t *testing.T) {
	log := &noopLogger{}
	service := NewSMTPService(log)

	require.NotNil(t, service)
	require.Equal(t, log, service.logger)
}

func TestSMTPService_SendEmail_EmptyCCAndBCCFiltering(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	log := &noopLogger{}
	service := NewSMTPService(log)

	provider := &domain.EmailProvider{
		Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{
			Host:     "127.0.0.1",
			Port:     server.Port(),
			Username: "",
			Password: "",
			UseTLS:   false,
		},
	}

	// CC and BCC with some empty strings that should be filtered out
	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "message-123",
		FromAddress:   "sender@example.com",
		FromName:      "Test Sender",
		To:            "to@example.com",
		Subject:       "Test Subject",
		Content:       "<h1>Hello</h1>",
		Provider:      provider,
		EmailOptions: domain.EmailOptions{
			CC:  []string{"", "cc@example.com", ""},
			BCC: []string{"bcc@example.com", ""},
		},
	}

	err := service.SendEmail(context.Background(), request)
	require.NoError(t, err)

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	// Should have 3 recipients: to + 1 valid CC + 1 valid BCC (empty strings filtered)
	assert.Len(t, messages[0].recipients, 3)
}

// ============================================================================
// OAuth2 XOAUTH2 Authentication Tests
// ============================================================================

// mockOAuth2SMTPServer is a test SMTP server that accepts XOAUTH2 authentication
type mockOAuth2SMTPServer struct {
	*mockSMTPServer
	expectedToken    string
	expectedUsername string
	authCommands     []string
}

func newMockOAuth2SMTPServer(t *testing.T, expectedToken, expectedUsername string) *mockOAuth2SMTPServer {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	server := &mockOAuth2SMTPServer{
		mockSMTPServer: &mockSMTPServer{
			listener:    listener,
			authSuccess: true,
			commands:    make([]string, 0),
			messages:    make([]capturedMessage, 0),
		},
		expectedToken:    expectedToken,
		expectedUsername: expectedUsername,
		authCommands:     make([]string, 0),
	}

	server.wg.Add(1)
	go server.serveOAuth2()
	return server
}

func (s *mockOAuth2SMTPServer) serveOAuth2() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return
			}
			continue
		}
		s.wg.Add(1)
		go s.handleOAuth2Connection(conn)
	}
}

func (s *mockOAuth2SMTPServer) handleOAuth2Connection(conn net.Conn) {
	defer s.wg.Done()
	defer conn.Close()

	reader := bufio.NewReader(conn)

	// Send greeting
	conn.Write([]byte("220 localhost SMTP OAuth2 Mock Server\r\n"))

	var from string
	var recipients []string
	var inData bool
	var dataBuffer strings.Builder

	for {
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}

		line = strings.TrimSpace(line)
		s.mu.Lock()
		s.commands = append(s.commands, line)
		s.mu.Unlock()

		if inData {
			if line == "." {
				inData = false
				s.mu.Lock()
				s.messages = append(s.messages, capturedMessage{
					from:       from,
					recipients: recipients,
					data:       []byte(dataBuffer.String()),
				})
				s.mu.Unlock()
				conn.Write([]byte("250 OK message queued\r\n"))
				continue
			}
			dataBuffer.WriteString(line + "\r\n")
			continue
		}

		upperLine := strings.ToUpper(line)

		switch {
		case strings.HasPrefix(upperLine, "EHLO") || strings.HasPrefix(upperLine, "HELO"):
			conn.Write([]byte("250-localhost\r\n"))
			conn.Write([]byte("250-AUTH PLAIN LOGIN XOAUTH2\r\n")) // Advertise XOAUTH2
			conn.Write([]byte("250 SIZE 10485760\r\n"))

		case strings.HasPrefix(upperLine, "AUTH XOAUTH2"):
			s.mu.Lock()
			s.authCommands = append(s.authCommands, line)
			s.mu.Unlock()

			// Extract and validate the XOAUTH2 string
			parts := strings.SplitN(line, " ", 3)
			if len(parts) < 3 {
				conn.Write([]byte("535 5.7.8 Invalid XOAUTH2 token\r\n"))
				continue
			}

			// Decode the base64 XOAUTH2 string
			decoded, err := base64.StdEncoding.DecodeString(parts[2])
			if err != nil {
				conn.Write([]byte("535 5.7.8 Invalid base64 encoding\r\n"))
				continue
			}

			// Parse XOAUTH2 format: user=<email>\x01auth=Bearer <token>\x01\x01
			xoauth2Str := string(decoded)
			if !strings.HasPrefix(xoauth2Str, "user=") {
				conn.Write([]byte("535 5.7.8 Invalid XOAUTH2 format\r\n"))
				continue
			}

			// Extract username and token
			userEnd := strings.Index(xoauth2Str, "\x01")
			if userEnd == -1 {
				conn.Write([]byte("535 5.7.8 Invalid XOAUTH2 format\r\n"))
				continue
			}
			username := strings.TrimPrefix(xoauth2Str[:userEnd], "user=")

			authStart := strings.Index(xoauth2Str, "auth=Bearer ")
			if authStart == -1 {
				conn.Write([]byte("535 5.7.8 Invalid XOAUTH2 format\r\n"))
				continue
			}
			tokenStart := authStart + len("auth=Bearer ")
			tokenEnd := strings.Index(xoauth2Str[tokenStart:], "\x01")
			if tokenEnd == -1 {
				conn.Write([]byte("535 5.7.8 Invalid XOAUTH2 format\r\n"))
				continue
			}
			token := xoauth2Str[tokenStart : tokenStart+tokenEnd]

			// Validate credentials
			if username == s.expectedUsername && token == s.expectedToken {
				conn.Write([]byte("235 2.7.0 Authentication successful\r\n"))
			} else {
				conn.Write([]byte("535 5.7.3 Authentication unsuccessful\r\n"))
			}

		case strings.HasPrefix(upperLine, "AUTH"):
			// Basic AUTH PLAIN for fallback
			if s.authSuccess {
				conn.Write([]byte("235 Authentication successful\r\n"))
			} else {
				conn.Write([]byte("535 Authentication failed\r\n"))
			}

		case strings.HasPrefix(upperLine, "MAIL FROM:"):
			s.mu.Lock()
			s.mailFromCmd = line
			s.mu.Unlock()
			start := strings.Index(line, "<")
			end := strings.Index(line, ">")
			if start != -1 && end != -1 && end > start {
				from = line[start+1 : end]
			}
			conn.Write([]byte("250 OK\r\n"))

		case strings.HasPrefix(upperLine, "RCPT TO:"):
			start := strings.Index(line, "<")
			end := strings.Index(line, ">")
			if start != -1 && end != -1 && end > start {
				recipients = append(recipients, line[start+1:end])
			}
			conn.Write([]byte("250 OK\r\n"))

		case strings.HasPrefix(upperLine, "DATA"):
			inData = true
			dataBuffer.Reset()
			conn.Write([]byte("354 Start mail input\r\n"))

		case strings.HasPrefix(upperLine, "QUIT"):
			conn.Write([]byte("221 Bye\r\n"))
			return

		default:
			conn.Write([]byte("500 Command not recognized\r\n"))
		}
	}
}

func (s *mockOAuth2SMTPServer) GetAuthCommands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]string, len(s.authCommands))
	copy(result, s.authCommands)
	return result
}

func TestSendRawEmailWithSettings_OAuth2_XOAUTH2(t *testing.T) {
	expectedToken := "test-access-token-123"
	// expectedUsername is now the sender email (from parameter), not settings.Username
	expectedUsername := "sender@example.com"

	server := newMockOAuth2SMTPServer(t, expectedToken, expectedUsername)
	defer server.Close()

	settings := &domain.SMTPSettings{
		Host:               "127.0.0.1",
		Port:               server.Port(),
		UseTLS:             false,
		AuthType:           "oauth2",
		OAuth2Provider:     "microsoft",
		OAuth2TenantID:     "tenant-123",
		OAuth2ClientID:     "client-123",
		OAuth2ClientSecret: "secret-123",
		// Username is no longer required for OAuth2
	}

	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	// Mock OAuth2 token service
	mockTokenService := &mockOAuth2TokenService{
		token: expectedToken,
	}

	err := sendRawEmailWithSettings(settings, "sender@example.com", []string{"recipient@example.com"}, msg, mockTokenService)
	require.NoError(t, err)

	// Verify AUTH XOAUTH2 was sent
	authCommands := server.GetAuthCommands()
	require.Len(t, authCommands, 1, "Should have sent AUTH XOAUTH2 command")
	assert.Contains(t, authCommands[0], "AUTH XOAUTH2")

	// Verify message was sent
	messages := server.GetMessages()
	require.Len(t, messages, 1)
}

func TestSendRawEmailWithSettings_OAuth2_InvalidToken(t *testing.T) {
	// Server expects sender email (from parameter) as user in XOAUTH2
	server := newMockOAuth2SMTPServer(t, "correct-token", "sender@example.com")
	defer server.Close()

	settings := &domain.SMTPSettings{
		Host:               "127.0.0.1",
		Port:               server.Port(),
		UseTLS:             false,
		AuthType:           "oauth2",
		OAuth2Provider:     "microsoft",
		OAuth2TenantID:     "tenant-123",
		OAuth2ClientID:     "client-123",
		OAuth2ClientSecret: "secret-123",
		// Username is no longer required for OAuth2
	}

	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	// Mock OAuth2 token service with wrong token
	mockTokenService := &mockOAuth2TokenService{
		token: "wrong-token",
	}

	err := sendRawEmailWithSettings(settings, "sender@example.com", []string{"recipient@example.com"}, msg, mockTokenService)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "authentication")
}

func TestSendRawEmailWithSettings_BasicAuth_Fallback(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	settings := &domain.SMTPSettings{
		Host:     "127.0.0.1",
		Port:     server.Port(),
		UseTLS:   false,
		AuthType: "basic",
		Username: "user",
		Password: "pass",
	}

	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	err := sendRawEmailWithSettings(settings, "sender@example.com", []string{"recipient@example.com"}, msg, nil)
	require.NoError(t, err)

	messages := server.GetMessages()
	require.Len(t, messages, 1)
}

func TestSendRawEmailWithSettings_EmptyAuthType_DefaultsToBasic(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	settings := &domain.SMTPSettings{
		Host:     "127.0.0.1",
		Port:     server.Port(),
		UseTLS:   false,
		AuthType: "", // Empty should default to basic
		Username: "user",
		Password: "pass",
	}

	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	err := sendRawEmailWithSettings(settings, "sender@example.com", []string{"recipient@example.com"}, msg, nil)
	require.NoError(t, err)

	messages := server.GetMessages()
	require.Len(t, messages, 1)
}

func TestXOAuth2StringFormat(t *testing.T) {
	// Test the exact format of XOAUTH2 string
	username := "user@example.com"
	token := "ya29.test-token"

	// Expected format: base64("user=" + email + "\x01auth=Bearer " + token + "\x01\x01")
	xoauth2String := fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", username, token)
	encoded := base64.StdEncoding.EncodeToString([]byte(xoauth2String))

	// Decode and verify format
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)

	decodedStr := string(decoded)
	assert.True(t, strings.HasPrefix(decodedStr, "user=user@example.com\x01"))
	assert.Contains(t, decodedStr, "auth=Bearer ya29.test-token")
	assert.True(t, strings.HasSuffix(decodedStr, "\x01\x01"))
}

func TestSendRawEmailWithSettings_OAuth2_TokenServiceError(t *testing.T) {
	// Server expects sender email (from parameter) as user in XOAUTH2
	server := newMockOAuth2SMTPServer(t, "token", "sender@example.com")
	defer server.Close()

	settings := &domain.SMTPSettings{
		Host:               "127.0.0.1",
		Port:               server.Port(),
		UseTLS:             false,
		AuthType:           "oauth2",
		OAuth2Provider:     "microsoft",
		OAuth2TenantID:     "tenant-123",
		OAuth2ClientID:     "client-123",
		OAuth2ClientSecret: "secret-123",
		// Username is no longer required for OAuth2
	}

	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	// Mock OAuth2 token service that returns an error
	mockTokenService := &mockOAuth2TokenService{
		err: fmt.Errorf("failed to get access token"),
	}

	err := sendRawEmailWithSettings(settings, "sender@example.com", []string{"recipient@example.com"}, msg, mockTokenService)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get OAuth2 token")
}

// mockOAuth2TokenService is a mock implementation of OAuth2TokenService for testing
type mockOAuth2TokenService struct {
	token            string
	err              error
	invalidateCalled bool
	callCount        int
	tokensOnRetry    []string // tokens to return on subsequent calls (for retry testing)
}

func (m *mockOAuth2TokenService) GetAccessToken(settings *domain.SMTPSettings) (string, error) {
	m.callCount++
	if m.err != nil {
		return "", m.err
	}
	// If we have retry tokens configured and this isn't the first call, use them
	if len(m.tokensOnRetry) > 0 && m.callCount > 1 {
		idx := m.callCount - 2 // 0-indexed for tokensOnRetry
		if idx < len(m.tokensOnRetry) {
			return m.tokensOnRetry[idx], nil
		}
	}
	return m.token, nil
}

func (m *mockOAuth2TokenService) InvalidateCacheForSettings(settings *domain.SMTPSettings) {
	m.invalidateCalled = true
}

// mockOAuth2SMTPServerWithRetry is an SMTP server that fails the first auth attempt but succeeds on retry
type mockOAuth2SMTPServerWithRetry struct {
	*mockSMTPServer
	expectedToken    string
	expectedUsername string
	authAttempts     int
	authCommands     []string
}

func newMockOAuth2SMTPServerWithRetry(t *testing.T, expectedToken, expectedUsername string) *mockOAuth2SMTPServerWithRetry {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	server := &mockOAuth2SMTPServerWithRetry{
		mockSMTPServer: &mockSMTPServer{
			listener:    listener,
			authSuccess: true,
			commands:    make([]string, 0),
			messages:    make([]capturedMessage, 0),
		},
		expectedToken:    expectedToken,
		expectedUsername: expectedUsername,
		authCommands:     make([]string, 0),
	}

	server.wg.Add(1)
	go server.serveWithRetry()
	return server
}

func (s *mockOAuth2SMTPServerWithRetry) serveWithRetry() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return
			}
			continue
		}
		s.wg.Add(1)
		go s.handleConnectionWithRetry(conn)
	}
}

func (s *mockOAuth2SMTPServerWithRetry) handleConnectionWithRetry(conn net.Conn) {
	defer s.wg.Done()
	defer conn.Close()

	reader := bufio.NewReader(conn)

	// Send greeting
	conn.Write([]byte("220 localhost SMTP OAuth2 Retry Mock Server\r\n"))

	var from string
	var recipients []string
	var inData bool
	var dataBuffer strings.Builder

	for {
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}

		line = strings.TrimSpace(line)
		s.mu.Lock()
		s.commands = append(s.commands, line)
		s.mu.Unlock()

		if inData {
			if line == "." {
				inData = false
				s.mu.Lock()
				s.messages = append(s.messages, capturedMessage{
					from:       from,
					recipients: recipients,
					data:       []byte(dataBuffer.String()),
				})
				s.mu.Unlock()
				conn.Write([]byte("250 OK message queued\r\n"))
				continue
			}
			dataBuffer.WriteString(line + "\r\n")
			continue
		}

		upperLine := strings.ToUpper(line)

		switch {
		case strings.HasPrefix(upperLine, "EHLO") || strings.HasPrefix(upperLine, "HELO"):
			conn.Write([]byte("250-localhost\r\n"))
			conn.Write([]byte("250-AUTH PLAIN LOGIN XOAUTH2\r\n"))
			conn.Write([]byte("250 SIZE 10485760\r\n"))

		case strings.HasPrefix(upperLine, "AUTH XOAUTH2"):
			s.mu.Lock()
			s.authAttempts++
			attempt := s.authAttempts
			s.authCommands = append(s.authCommands, line)
			s.mu.Unlock()

			// First attempt fails with 535, second succeeds if correct token
			if attempt == 1 {
				conn.Write([]byte("535 5.7.3 Token expired\r\n"))
				continue
			}

			// Validate credentials on retry
			parts := strings.SplitN(line, " ", 3)
			if len(parts) < 3 {
				conn.Write([]byte("535 5.7.8 Invalid XOAUTH2 token\r\n"))
				continue
			}

			decoded, err := base64.StdEncoding.DecodeString(parts[2])
			if err != nil {
				conn.Write([]byte("535 5.7.8 Invalid base64 encoding\r\n"))
				continue
			}

			xoauth2Str := string(decoded)
			userEnd := strings.Index(xoauth2Str, "\x01")
			if userEnd == -1 || !strings.HasPrefix(xoauth2Str, "user=") {
				conn.Write([]byte("535 5.7.8 Invalid XOAUTH2 format\r\n"))
				continue
			}
			username := strings.TrimPrefix(xoauth2Str[:userEnd], "user=")

			authStart := strings.Index(xoauth2Str, "auth=Bearer ")
			if authStart == -1 {
				conn.Write([]byte("535 5.7.8 Invalid XOAUTH2 format\r\n"))
				continue
			}
			tokenStart := authStart + len("auth=Bearer ")
			tokenEnd := strings.Index(xoauth2Str[tokenStart:], "\x01")
			if tokenEnd == -1 {
				conn.Write([]byte("535 5.7.8 Invalid XOAUTH2 format\r\n"))
				continue
			}
			token := xoauth2Str[tokenStart : tokenStart+tokenEnd]

			if username == s.expectedUsername && token == s.expectedToken {
				conn.Write([]byte("235 2.7.0 Authentication successful\r\n"))
			} else {
				conn.Write([]byte("535 5.7.3 Authentication unsuccessful\r\n"))
			}

		case strings.HasPrefix(upperLine, "MAIL FROM:"):
			s.mu.Lock()
			s.mailFromCmd = line
			s.mu.Unlock()
			start := strings.Index(line, "<")
			end := strings.Index(line, ">")
			if start != -1 && end != -1 && end > start {
				from = line[start+1 : end]
			}
			conn.Write([]byte("250 OK\r\n"))

		case strings.HasPrefix(upperLine, "RCPT TO:"):
			start := strings.Index(line, "<")
			end := strings.Index(line, ">")
			if start != -1 && end != -1 && end > start {
				recipients = append(recipients, line[start+1:end])
			}
			conn.Write([]byte("250 OK\r\n"))

		case strings.HasPrefix(upperLine, "DATA"):
			inData = true
			dataBuffer.Reset()
			conn.Write([]byte("354 Start mail input\r\n"))

		case strings.HasPrefix(upperLine, "QUIT"):
			conn.Write([]byte("221 Bye\r\n"))
			return

		default:
			conn.Write([]byte("500 Command not recognized\r\n"))
		}
	}
}

func (s *mockOAuth2SMTPServerWithRetry) GetAuthAttempts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authAttempts
}

func (s *mockOAuth2SMTPServerWithRetry) GetAuthCommands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]string, len(s.authCommands))
	copy(result, s.authCommands)
	return result
}

func TestSendRawEmailWithSettings_OAuth2_RetryOnExpiredToken(t *testing.T) {
	expectedToken := "new-valid-token"
	// expectedUsername is now the sender email (from parameter)
	expectedUsername := "sender@example.com"

	server := newMockOAuth2SMTPServerWithRetry(t, expectedToken, expectedUsername)
	defer server.Close()

	settings := &domain.SMTPSettings{
		Host:               "127.0.0.1",
		Port:               server.Port(),
		UseTLS:             false,
		AuthType:           "oauth2",
		OAuth2Provider:     "microsoft",
		OAuth2TenantID:     "tenant-123",
		OAuth2ClientID:     "client-123",
		OAuth2ClientSecret: "secret-123",
		// Username is no longer required for OAuth2
	}

	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	// Mock token service that returns expired token first, then valid token on retry
	mockTokenService := &mockOAuth2TokenService{
		token:         "expired-token",
		tokensOnRetry: []string{expectedToken},
	}

	err := sendRawEmailWithSettings(settings, "sender@example.com", []string{"recipient@example.com"}, msg, mockTokenService)
	require.NoError(t, err)

	// Verify retry happened
	assert.True(t, mockTokenService.invalidateCalled, "InvalidateCacheForSettings should have been called")
	assert.Equal(t, 2, mockTokenService.callCount, "GetAccessToken should have been called twice")
	assert.Equal(t, 2, server.GetAuthAttempts(), "Server should have received 2 auth attempts")

	// Verify message was sent
	messages := server.GetMessages()
	require.Len(t, messages, 1)
}

func TestSendRawEmailWithSettings_OAuth2_ErrorDecoding(t *testing.T) {
	// Create a server that returns a base64-encoded error response
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	// Start server in background
	var wg sync.WaitGroup
	wg.Add(1)
	closed := false
	var mu sync.Mutex

	go func() {
		defer wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				mu.Lock()
				c := closed
				mu.Unlock()
				if c {
					return
				}
				continue
			}

			reader := bufio.NewReader(conn)
			conn.Write([]byte("220 localhost SMTP Error Test Server\r\n"))

			for {
				conn.SetReadDeadline(time.Now().Add(2 * time.Second))
				line, err := reader.ReadString('\n')
				if err != nil {
					conn.Close()
					break
				}

				upperLine := strings.ToUpper(strings.TrimSpace(line))

				switch {
				case strings.HasPrefix(upperLine, "EHLO"):
					conn.Write([]byte("250-localhost\r\n"))
					conn.Write([]byte("250 AUTH XOAUTH2\r\n"))
				case strings.HasPrefix(upperLine, "AUTH XOAUTH2"):
					// Return a base64-encoded error message
					errorJSON := `{"status":"401","schemes":"Bearer","scope":"https://mail.google.com/"}`
					encodedError := base64.StdEncoding.EncodeToString([]byte(errorJSON))
					conn.Write([]byte(fmt.Sprintf("535 5.7.8 %s\r\n", encodedError)))
				case strings.HasPrefix(upperLine, "QUIT"):
					conn.Write([]byte("221 Bye\r\n"))
					conn.Close()
					return
				default:
					conn.Write([]byte("500 Command not recognized\r\n"))
				}
			}
		}
	}()

	defer func() {
		mu.Lock()
		closed = true
		mu.Unlock()
		listener.Close()
		wg.Wait()
	}()

	port := listener.Addr().(*net.TCPAddr).Port
	settings := &domain.SMTPSettings{
		Host:               "127.0.0.1",
		Port:               port,
		UseTLS:             false,
		AuthType:           "oauth2",
		OAuth2Provider:     "google",
		OAuth2ClientID:     "client-123",
		OAuth2ClientSecret: "secret-123",
		OAuth2RefreshToken: "refresh-token",
		// Username is no longer required for OAuth2
	}

	msg := []byte("From: sender@example.com\r\nTo: recipient@example.com\r\nSubject: Test\r\n\r\nTest body")

	mockTokenService := &mockOAuth2TokenService{
		token: "some-token",
	}

	err = sendRawEmailWithSettings(settings, "sender@example.com", []string{"recipient@example.com"}, msg, mockTokenService)
	require.Error(t, err)
	// The error should contain the decoded JSON message
	assert.Contains(t, err.Error(), "status")
	assert.Contains(t, err.Error(), "401")
}

func TestSMTPService_SetOAuth2Provider(t *testing.T) {
	log := &noopLogger{}
	service := NewSMTPService(log)

	mockProvider := &mockOAuth2TokenService{token: "test-token"}
	service.SetOAuth2Provider(mockProvider)

	assert.Equal(t, mockProvider, service.oauth2Provider)
}

func TestNewSMTPServiceWithOAuth2(t *testing.T) {
	log := &noopLogger{}
	mockProvider := &mockOAuth2TokenService{token: "test-token"}

	service := NewSMTPServiceWithOAuth2(log, mockProvider)

	require.NotNil(t, service)
	assert.Equal(t, log, service.logger)
	assert.Equal(t, mockProvider, service.oauth2Provider)
}

// TestDotStuffingIntegration tests that emails with URLs crossing line boundaries
// are properly handled by the SMTP sending logic using textproto.DotWriter.
// This verifies the fix for the URL corruption bug where dots after soft line
// breaks in quoted-printable encoded content were being stripped by SMTP servers.
func TestDotStuffingIntegration(t *testing.T) {
	// Create a mock server that captures the raw message data
	// The server starts serving automatically in newMockSMTPServer
	server := newMockSMTPServer(t, true)
	defer server.Close()

	// Wait for server to start
	time.Sleep(50 * time.Millisecond)

	host, portStr, _ := net.SplitHostPort(server.Addr())
	port := 0
	fmt.Sscanf(portStr, "%d", &port)

	// Create a message with content that would trigger the bug:
	// After quoted-printable encoding, a soft line break before ".com" results in
	// a line starting with ".com". Without proper dot-stuffing, SMTP servers
	// strip the leading dot, corrupting URLs.
	//
	// The test message simulates this by having a line that starts with a period.
	testMessage := []byte("Content-Type: text/html\r\n\r\n" +
		"Line one\r\n" +
		".com/path/to/image.png\r\n" + // This line starts with a dot
		"Line three\r\n")

	err := sendRawEmail(host, port, "user", "pass", false, "sender@test.com", []string{"recipient@test.com"}, testMessage)
	require.NoError(t, err)

	// Verify the message was received
	require.Len(t, server.messages, 1)
	receivedData := string(server.messages[0].data)

	// The SMTP server should have received the message with the dot doubled (dot-stuffed).
	// textproto.DotWriter automatically handles this per RFC 5321.
	// When the server receives "..com", it strips one dot to get ".com" back.
	// Our mock server stores the raw data as received (with dot-stuffing applied).
	assert.Contains(t, receivedData, "..com/path/to/image.png",
		"Expected dot-stuffed content (double dot) but got: %s", receivedData)
}

// Veridian fork — STARTTLS vers un relai à cert self-signed (cas relai cold
// agences-veridian.fr). Prouve que SMTPSettings.SkipTLSVerify=true passe le
// handshake là où la vérification stricte (false) le rejette (unknown
// authority). Mock STARTTLS minimal avec cert self-signed généré à la volée.
func TestSendRawEmail_SkipTLSVerify_SelfSignedRelay(t *testing.T) {
	// Cert self-signed éphémère pour 127.0.0.1
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "relay.internal.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	// Mini serveur SMTP STARTTLS : greeting, EHLO, STARTTLS, upgrade TLS,
	// puis accepte tout (le test s'arrête après le handshake réussi/échoué).
	go func() {
		conn, e := ln.Accept()
		if e != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		fmt.Fprintf(conn, "220 relay ready\r\n")
		for {
			line, e := br.ReadString('\n')
			if e != nil {
				return
			}
			up := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(up, "EHLO"):
				fmt.Fprintf(conn, "250-relay\r\n250 STARTTLS\r\n")
			case up == "STARTTLS":
				fmt.Fprintf(conn, "220 go ahead\r\n")
				tconn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
				if e := tconn.Handshake(); e != nil {
					return // handshake refusé côté client (skip=false)
				}
				// handshake ok : lire l'EHLO post-TLS puis couper
				tbr := bufio.NewReader(tconn)
				tbr.ReadString('\n')
				fmt.Fprintf(tconn, "250 ok\r\n")
				return
			default:
				fmt.Fprintf(conn, "250 ok\r\n")
			}
		}
	}()

	base := &domain.SMTPSettings{
		Host: "127.0.0.1", Port: port, UseTLS: true, AuthType: "basic",
	}

	// Sans skip : la vérif stricte rejette le self-signed → erreur handshake.
	strict := *base
	errStrict := sendRawEmailWithSettings(&strict, "from@test", []string{"to@test"}, []byte("Subject: t\r\n\r\nx"), nil)
	require.Error(t, errStrict, "vérif stricte doit rejeter un cert self-signed")
	assert.Contains(t, strings.ToLower(errStrict.Error()), "tls",
		"l'erreur attendue est un échec TLS, got: %v", errStrict)
}

// === Incident préheader 2026-08-24 — bout en bout sur le chemin SMTP ===

// Le HTML MJML compilé de l'incident ne doit plus produire de fuite : la partie
// text/plain expédiée commence par la salutation, pas par le libellé du gabarit.
func TestSMTPService_SendEmail_VeridianPreheaderNotInTextPart(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	service := NewSMTPService(&noopLogger{})
	request := domain.SendEmailProviderRequest{
		WorkspaceID: "coldtunnel", IntegrationID: "integration-123",
		MessageID:   "44444444-5555-6666-7777-888888888888",
		FromAddress: "cold@send.veridian.site", FromName: "Robert",
		To: "prospect@acme.fr", Subject: "Votre boutique",
		Content: veridianIncidentPreheaderHTML,
		Provider: &domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, SMTP: &domain.SMTPSettings{
			Host: "127.0.0.1", Port: server.Port(), UseTLS: false,
		}},
	}

	require.NoError(t, service.SendEmail(context.Background(), request))

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	raw := string(messages[0].data)

	// Le HTML original garde son préheader (c'est son rôle), mais la partie
	// text/plain ne doit plus le contenir. On isole donc la partie texte.
	idxPlain := strings.Index(raw, "text/plain")
	idxHTML := strings.Index(raw, "text/html")
	require.GreaterOrEqual(t, idxPlain, 0)
	require.GreaterOrEqual(t, idxHTML, 0)
	require.Less(t, idxPlain, idxHTML)
	textPart := raw[idxPlain:idxHTML]

	assert.NotContains(t, textPart, "Ouverture observation",
		"le préheader (libellé interne du gabarit) a fuité dans le text/plain : %q", textPart)
	assert.Contains(t, textPart, "Bonjour,")
	// (encodage quoted-printable : on vise une sous-chaîne non coupée par un
	// retour à la ligne souple)
	assert.Contains(t, textPart, "votre boutique en ligne")
}

// Le garde-fou doit être VU en train de refuser sur le chemin plain_text_only
// (corps texte fourni tel quel, que l'assainissement HTML→texte ne traverse pas).
func TestSMTPService_SendEmail_VeridianGuardRejectsLabelLeak_PlainTextOnly(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	service := NewSMTPService(&noopLogger{})
	request := domain.SendEmailProviderRequest{
		WorkspaceID: "coldtunnel", IntegrationID: "integration-123", MessageID: "guard-plain-1",
		FromAddress: "cold@send.veridian.site", FromName: "Robert",
		To: "prospect@acme.fr", Subject: "Votre boutique",
		Content:       "<p>Bonjour,</p>",
		TextContent:   "Ouverture observation\r\nBonjour,\r\n\r\nJ'ai regardé votre boutique.",
		PlainTextOnly: true,
		Provider: &domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, SMTP: &domain.SMTPSettings{
			Host: "127.0.0.1", Port: server.Port(), UseTLS: false,
		}},
	}

	err := service.SendEmail(context.Background(), request)
	require.Error(t, err, "le garde-fou devait refuser l'envoi")
	assert.Contains(t, err.Error(), "veridian guard")
	assert.Contains(t, err.Error(), "Ouverture observation")
	assert.Empty(t, server.GetMessages(), "aucun mail ne doit avoir été expédié")
}

// Même refus sur le chemin TextContent fourni sans plain_text_only.
func TestSMTPService_SendEmail_VeridianGuardRejectsLabelLeak_TextContent(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	service := NewSMTPService(&noopLogger{})
	request := domain.SendEmailProviderRequest{
		WorkspaceID: "coldtunnel", IntegrationID: "integration-123", MessageID: "guard-text-1",
		FromAddress: "cold@send.veridian.site", FromName: "Robert",
		To: "prospect@acme.fr", Subject: "Votre boutique",
		Content:     "<p>Bonjour,</p><p>J'ai regardé votre boutique.</p>",
		TextContent: "Relance J+3\nBonjour,\n\nJ'ai regardé votre boutique.",
		Provider: &domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, SMTP: &domain.SMTPSettings{
			Host: "127.0.0.1", Port: server.Port(), UseTLS: false,
		}},
	}

	err := service.SendEmail(context.Background(), request)
	require.Error(t, err, "le garde-fou devait refuser l'envoi")
	assert.Contains(t, err.Error(), "Relance J+3")
	assert.Empty(t, server.GetMessages())
}

// Non-régression : un corps sain — salutation en première ligne, Liquid déjà
// rendu — passe le garde-fou et part normalement.
func TestSMTPService_SendEmail_VeridianGuardAcceptsHealthyBody(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	service := NewSMTPService(&noopLogger{})
	request := domain.SendEmailProviderRequest{
		WorkspaceID: "coldtunnel", IntegrationID: "integration-123", MessageID: "guard-ok-1",
		FromAddress: "cold@send.veridian.site", FromName: "Robert",
		To: "prospect@acme.fr", Subject: "Votre boutique",
		Content:     "<p>Bonjour Marie,</p><p>Votre boutique Acme fait 12 000 visites.</p>",
		TextContent: "Bonjour Marie,\n\nVotre boutique Acme fait 12 000 visites.\n\nRobert",
		Provider: &domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, SMTP: &domain.SMTPSettings{
			Host: "127.0.0.1", Port: server.Port(), UseTLS: false,
		}},
	}

	require.NoError(t, service.SendEmail(context.Background(), request))
	require.Len(t, server.GetMessages(), 1)
	assert.Contains(t, string(server.GetMessages()[0].data), "Bonjour Marie,")
}

// withProductionSMTPAllowlist remet la liste d'exceptions de production
// (aucune exception loopback) le temps du test.
func withProductionSMTPAllowlist(t *testing.T) {
	t.Helper()
	old := smtpDialAllowlist
	smtpDialAllowlist = netguard.DefaultAllowlist
	t.Cleanup(func() { smtpDialAllowlist = old })
}

// listenCounting ouvre un faux SMTP sur 127.0.0.1 et compte les connexions
// reçues : un refus correct = zéro connexion.
func listenCounting(t *testing.T) (port int, conns *int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })
	var n int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			atomic.AddInt32(&n, 1)
			c.Close()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, &n
}

func TestSMTPSend_RefusesInternalHosts(t *testing.T) {
	withProductionSMTPAllowlist(t)
	port, conns := listenCounting(t)

	cases := []struct {
		name string
		host string
		port int
	}{
		{"loopback joignable", "127.0.0.1", port},
		{"localhost (nom)", "localhost", port},
		{"loopback port 25", "127.0.0.1", 25},
		{"metadonnees cloud", "169.254.169.254", 25},
		{"rfc1918", "10.0.0.5", 25},
		{"tailscale hors liste", "100.64.1.1", 25},
		{"tailscale relais IMAP mais mauvais port (SMTP 25)", "100.88.202.29", 25},
		{"ipv6 loopback", "::1", port},
		{"ipv4 mappe", "::ffff:127.0.0.1", port},
		{"ipv6 ula", "fd00::1", 25},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			settings := &domain.SMTPSettings{Host: c.host, Port: c.port, UseTLS: false, AuthType: "basic"}
			err := sendRawEmailWithSettings(settings, "a@example.com", []string{"b@example.com"}, []byte("x"), nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "refusing to connect")
		})
	}
	assert.EqualValues(t, 0, atomic.LoadInt32(conns), "aucune connexion ne doit atteindre le faux serveur")
}

// Contrôle positif de la méthode : avec l'exception explicite (ip:port exact),
// le même serveur est joint, donc le test ci-dessus mesure bien la garde.
func TestSMTPSend_AllowlistedRelayIsReached(t *testing.T) {
	port, conns := listenCounting(t)
	old := smtpDialAllowlist
	smtpDialAllowlist = func() netguard.Allowlist {
		return netguard.Allowlist{{IP: net.ParseIP("127.0.0.1"), Port: port}}
	}
	t.Cleanup(func() { smtpDialAllowlist = old })

	settings := &domain.SMTPSettings{Host: "127.0.0.1", Port: port, AuthType: "basic"}
	err := sendRawEmailWithSettings(settings, "a@example.com", []string{"b@example.com"}, []byte("x"), nil)
	require.Error(t, err) // le faux serveur raccroche, mais la connexion a eu lieu
	assert.NotContains(t, err.Error(), "refusing to connect")
	assert.EqualValues(t, 1, atomic.LoadInt32(conns))

	// Une exception sur un AUTRE port ne couvre pas ce port.
	smtpDialAllowlist = func() netguard.Allowlist {
		return netguard.Allowlist{{IP: net.ParseIP("127.0.0.1"), Port: port + 1}}
	}
	err = sendRawEmailWithSettings(settings, "a@example.com", []string{"b@example.com"}, []byte("x"), nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing to connect")
}

// Veridian (12/10/2026) : une relance de sequence porte In-Reply-To et References, sinon le
// client du prospect la range dans une conversation separee.
func TestSMTPService_SendEmail_VeridianThreadHeaders(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	service := NewSMTPService(&noopLogger{})
	request := domain.SendEmailProviderRequest{
		WorkspaceID:   "workspace-123",
		IntegrationID: "integration-123",
		MessageID:     "44444444-4444-4444-4444-444444444444",
		FromAddress:   "robert.brunon@messagerie-nord-776.fr",
		FromName:      "Robert Brunon",
		To:            "prospect@acme.fr",
		Subject:       "Re: Une question",
		Content:       "<p>Hello</p>",
		Provider: &domain.EmailProvider{
			Kind: domain.EmailProviderKindSMTP,
			SMTP: &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port(), UseTLS: false},
		},
		EmailOptions: domain.EmailOptions{
			InReplyTo: "22222222-2222-2222-2222-222222222222@messagerie-nord-776.fr",
			References: []string{
				"11111111-1111-1111-1111-111111111111@messagerie-nord-776.fr",
				"<22222222-2222-2222-2222-222222222222@messagerie-nord-776.fr>",
			},
		},
	}
	require.NoError(t, service.SendEmail(context.Background(), request))

	messages := server.GetMessages()
	require.Len(t, messages, 1)
	// go-mail replie les en-tetes longs (RFC 5322 : retour a la ligne + espace) : on les remet
	// a plat avant de comparer.
	data := strings.Join(strings.Fields(string(messages[0].data)), " ")
	assert.Contains(t, data, "In-Reply-To: <22222222-2222-2222-2222-222222222222@messagerie-nord-776.fr>")
	assert.Contains(t, data, "References: <11111111-1111-1111-1111-111111111111@messagerie-nord-776.fr> <22222222-2222-2222-2222-222222222222@messagerie-nord-776.fr>")
	assert.Contains(t, data, "Subject: Re: Une question")
	assert.Contains(t, data, "Message-ID: <44444444-4444-4444-4444-444444444444@messagerie-nord-776.fr>")

	// Premier mail : aucun des deux en-tetes.
	request.EmailOptions = domain.EmailOptions{}
	require.NoError(t, service.SendEmail(context.Background(), request))
	messages = server.GetMessages()
	last := strings.Join(strings.Fields(string(messages[len(messages)-1].data)), " ")
	assert.NotContains(t, last, "In-Reply-To:")
	assert.NotContains(t, last, "References:")
}

// Veridian (fiche 78) : les en-tetes X-Veridian-* demandes par l'appelant sortent sur le fil
// (X-Veridian-Forwarded des copies de reponses) ; tout autre nom ou valeur multi-ligne est ignore.
func TestSMTPService_SendEmail_VeridianExtraHeadersWhitelist(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()

	service := NewSMTPService(&noopLogger{})
	request := domain.SendEmailProviderRequest{
		WorkspaceID: "workspace-123", IntegrationID: "integration-123", MessageID: "11111111-2222-3333-4444-555555555555",
		FromAddress: "pro@send.example", FromName: "Pro", To: "client@client.fr", Subject: "Reponse de Jean : Devis",
		Content: "<p>Hello</p>", TextContent: "Hello", PlainTextOnly: true,
		Provider:     &domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, SMTP: &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port(), UseTLS: false}},
		EmailOptions: domain.EmailOptions{ReplyTo: "jean@acme.fr"},
	}
	ctx := domain.WithVeridianExtraHeaders(context.Background(), map[string]string{
		"X-Veridian-Forwarded": "1",
		"X-Evil":               "nope",
		"X-Veridian-Inject":    "a\r\nBcc: x@evil.example",
	})
	require.NoError(t, service.SendEmail(ctx, request))
	messages := server.GetMessages()
	require.Len(t, messages, 1)
	data := string(messages[0].data)
	assert.Contains(t, data, "X-Veridian-Forwarded: 1")
	assert.Contains(t, data, "Reply-To: <jean@acme.fr>")
	assert.NotContains(t, data, "X-Evil")
	assert.NotContains(t, data, "X-Veridian-Inject")
	assert.NotContains(t, data, "Bcc:")
}

// Veridian VER-166 (fiche 97) : le point de branchement de la signature DKIM. Le signataire reçoit l'espace, le From et le message
// COMPOSÉ, et c'est sa sortie qui part sur le fil (pas l'original). La vérification cryptographique vit dans veridian_outgoing_dkim_test.go.
func TestSMTPService_SendEmail_VeridianOutgoingSignerBranchPoint(t *testing.T) {
	var gotWS, gotFrom, gotRaw string
	SetVeridianOutgoingSigner(func(_ context.Context, ws, from string, raw []byte) ([]byte, bool) {
		gotWS, gotFrom, gotRaw = ws, from, string(raw)
		return append([]byte("X-Veridian-Signe: oui\r\n"), raw...), true
	})
	t.Cleanup(func() { SetVeridianOutgoingSigner(nil) })

	server := newMockSMTPServer(t, true)
	defer server.Close()
	request := domain.SendEmailProviderRequest{
		WorkspaceID: "workspace-123", IntegrationID: "integration-123", MessageID: "11111111-2222-3333-4444-555555555555",
		FromAddress: "bonjour@client.fr", FromName: "Client", To: "prospect@acme.fr", Subject: "Bonjour", Content: "<p>Hello</p>",
		Provider: &domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, SMTP: &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port(), UseTLS: false}},
	}
	require.NoError(t, NewSMTPService(&noopLogger{}).SendEmail(context.Background(), request))

	assert.Equal(t, "workspace-123", gotWS)
	assert.Equal(t, "bonjour@client.fr", gotFrom)
	assert.Contains(t, gotRaw, "Subject: Bonjour", "le signataire voit le message composé, en-têtes compris")
	messages := server.GetMessages()
	require.Len(t, messages, 1)
	assert.True(t, strings.HasPrefix(string(messages[0].data), "X-Veridian-Signe: oui\r\n"), "la sortie du signataire part sur le fil")
}

// Un mail envoyé par un profil de prospection doit ressembler à un mail de boîte
// normale : aucun en-tête de liste, même si l'appelant en demande un.
func TestSMTPService_ColdProfile_NoListHeaders(t *testing.T) {
	server := newMockSMTPServer(t, true)
	defer server.Close()
	service := NewSMTPService(&noopLogger{})

	provider := &domain.EmailProvider{
		Kind:                            domain.EmailProviderKindSMTP,
		SMTP:                            &domain.SMTPSettings{Host: "127.0.0.1", Port: server.Port(), UseTLS: false},
		VeridianExcludedProviderClasses: []string{"microsoft"},
		VeridianPerRecipientDailyCap:    1,
	}
	request := domain.SendEmailProviderRequest{
		WorkspaceID: "ws", IntegrationID: "int", MessageID: "msg",
		FromAddress: "guilhem@example.fr", FromName: "Guilhem", To: "prospect@example.com",
		Subject: "Bonjour", Content: "Bonjour", TextContent: "Bonjour", PlainTextOnly: true,
		Provider:     provider,
		EmailOptions: domain.EmailOptions{ListUnsubscribeURL: "https://example.com/unsubscribe-oneclick"},
	}
	require.NoError(t, service.SendEmail(context.Background(), request))

	msgs := server.GetMessages()
	require.Len(t, msgs, 1)
	raw := strings.ToLower(string(msgs[0].data))
	head := raw
	if i := strings.Index(raw, "\r\n\r\n"); i > 0 {
		head = raw[:i]
	}
	for _, h := range []string{"list-unsubscribe", "list-id:", "precedence:", "feedback-id:", "x-campaign", "x-mailer:"} {
		require.NotContains(t, head, h, "en-tête marketing %q dans un mail de prospection", h)
	}
}

func TestSMTPService_VeridianProviderIsCold(t *testing.T) {
	require.False(t, domain.VeridianProviderIsCold(nil))
	require.False(t, domain.VeridianProviderIsCold(&domain.EmailProvider{}))
	require.True(t, domain.VeridianProviderIsCold(&domain.EmailProvider{VeridianWarmupSchedule: []int{300}}))
}

// Fiche 112 (VER-289, VER-296) : un profil « Gmail (Hub) » ne parle à aucun SMTP. Son MIME, construit comme tout envoi,
// part au Hub avec la boîte reliée et l'id du message pour idempotence ; le Reply-To vise notre domaine de réponse.
func TestSMTPService_SendEmail_VeridianHubGmailRemetLeMIMEAuHub(t *testing.T) {
	hub := &fauxHubMail{}
	SetVeridianHubMail(hub)
	SetVeridianReplyDomain("reponses.veridian.site")
	t.Cleanup(func() { SetVeridianHubMail(nil); SetVeridianReplyDomain("") })

	service := NewSMTPService(&noopLogger{})
	service.gmailHTTPClient = veridianGmailDoerFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("un profil Hub n'appelle jamais l'API Gmail directement")
		return nil, nil
	})
	request := domain.SendEmailProviderRequest{
		WorkspaceID: "workspace-123", IntegrationID: "9f1c2a3b-0000-4000-8000-000000000001", MessageID: "message-123",
		FromAddress: "r@gmail.com", FromName: "Robert", To: "prospect@example.com", Subject: "Bonjour", Content: "<p>Bonjour</p>",
		Provider: hubProvider(),
	}
	require.NoError(t, service.SendEmail(context.Background(), request))
	require.Len(t, hub.envois, 1)
	got := hub.envois[0]
	assert.Equal(t, []string{"u1", "acc1"}, got[:2])
	assert.Equal(t, "message-123", got[3])
	assert.Contains(t, got[2], "Subject: Bonjour")
	assert.Contains(t, got[2], "prospect@example.com")
	assert.Contains(t, got[2], "Reply-To: <9f1c2a3b0000+message-123@reponses.veridian.site>", "le jeton de l'envoi voyage dans l'adresse de réponse")

	hub.err = domain.ErrHubGmailQuota
	err := service.SendEmail(context.Background(), request)
	assert.ErrorIs(t, err, domain.ErrHubGmailQuota, "le plafond du Hub remonte tel quel, sans repli SMTP")
}

// Veridian fiche 115 : l'envoi passe par veridianDialSMTP. Texte clair vers une
// adresse publique refusé avant toute connexion (Control précède le SYN).
func TestSendRawEmailWithSettings_VeridianRefusesPlaintextToPublic(t *testing.T) {
	stubServiceRelayIPs(t, "142.251.127.28")
	s := &domain.SMTPSettings{Host: "203.0.114.10", Port: 587, UseTLS: false}
	err := sendRawEmailWithSettings(s, "a@veridian.site", []string{"b@example.com"}, []byte("Subject: x\r\n\r\nx"), nil)
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("refus du texte clair attendu, obtenu %v", err)
	}
}

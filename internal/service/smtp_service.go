package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/textproto"
	"os"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/emailerror"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/netguard"
	"github.com/wneessen/go-mail"
)

// getSMTPDialTimeout returns the SMTP dial timeout.
// Can be overridden via SMTP_DIAL_TIMEOUT environment variable for testing.
// Default is 30 seconds (industry standard for SMTP).
func getSMTPDialTimeout() time.Duration {
	if timeout := os.Getenv("SMTP_DIAL_TIMEOUT"); timeout != "" {
		if d, err := time.ParseDuration(timeout); err == nil {
			return d
		}
	}
	return 30 * time.Second
}

// smtpConnection wraps a connection to an SMTP server and provides low-level
// command sending that avoids the SMTP extension issues (BODY=8BITMIME, SMTPUTF8)
// that both go-mail and net/smtp.Client.Mail() add when the server advertises
// support for them. This causes problems with strict SMTP servers like Sender.net
// (issue #172).
type smtpConnection struct {
	conn   net.Conn
	reader *bufio.Reader
}

func newSMTPConnection(conn net.Conn) *smtpConnection {
	return &smtpConnection{
		conn:   conn,
		reader: bufio.NewReader(conn),
	}
}

func (c *smtpConnection) readResponse() (int, string, error) {
	line, err := c.reader.ReadString('\n')
	if err != nil {
		return 0, "", err
	}

	if len(line) < 4 {
		return 0, "", fmt.Errorf("short response: %s", line)
	}

	code := 0
	if _, err := fmt.Sscanf(line[:3], "%d", &code); err != nil {
		return 0, "", fmt.Errorf("invalid response code: %s", line)
	}

	return code, strings.TrimSpace(line[4:]), nil
}

func (c *smtpConnection) readMultilineResponse() (int, error) {
	for {
		line, err := c.reader.ReadString('\n')
		if err != nil {
			return 0, err
		}

		if len(line) < 4 {
			return 0, fmt.Errorf("short response: %s", line)
		}

		code := 0
		if _, err := fmt.Sscanf(line[:3], "%d", &code); err != nil {
			return 0, fmt.Errorf("invalid response code: %s", line)
		}

		// If the 4th char is a space, it's the last line
		if line[3] == ' ' {
			return code, nil
		}
		// If it's a dash, continue reading
	}
}

func (c *smtpConnection) sendCommand(cmd string) (int, string, error) {
	if _, err := fmt.Fprintf(c.conn, "%s\r\n", cmd); err != nil {
		return 0, "", err
	}
	return c.readResponse()
}

func (c *smtpConnection) sendCommandMultiline(cmd string) (int, error) {
	if _, err := fmt.Fprintf(c.conn, "%s\r\n", cmd); err != nil {
		return 0, err
	}
	return c.readMultilineResponse()
}

func (c *smtpConnection) Close() error {
	return c.conn.Close()
}

// OAuth2TokenProvider is an interface for getting OAuth2 access tokens
type OAuth2TokenProvider interface {
	GetAccessToken(settings *domain.SMTPSettings) (string, error)
	InvalidateCacheForSettings(settings *domain.SMTPSettings)
}

// sendRawEmail sends an email using raw SMTP commands without the problematic
// SMTP extensions (BODY=8BITMIME, SMTPUTF8) that cause issues with strict SMTP
// servers like Sender.net (issue #172).
//
// Both go-mail and Go's standard library smtp.Client.Mail() automatically add
// these extensions when the server advertises support, so we need to bypass
// them by sending raw SMTP commands.
//
// Deprecated: Use sendRawEmailWithSettings for new code that needs OAuth2 support.
func sendRawEmail(host string, port int, username, password string, useTLS bool, from string, to []string, msg []byte) error {
	settings := &domain.SMTPSettings{
		Host:     host,
		Port:     port,
		Username: username,
		Password: password,
		UseTLS:   useTLS,
		AuthType: "basic",
	}
	return sendRawEmailWithSettings(settings, from, to, msg, nil)
}

// sendRawEmailWithSettings sends an email using raw SMTP commands with full settings support.
// It supports both basic authentication and OAuth2 (XOAUTH2) authentication.
func sendRawEmailWithSettings(settings *domain.SMTPSettings, from string, to []string, msg []byte, oauth2Provider OAuth2TokenProvider) error {
	preAcceptance := func(err error) error { return emailerror.BeforeAcceptance(err) }
	addr := net.JoinHostPort(settings.Host, fmt.Sprintf("%d", settings.Port))

	// Connect to SMTP server with configurable timeout
	// Fiche 64 : l'hôte SMTP est saisi par le locataire. La garde réseau
	// partagée (pkg/netguard) refuse toute IP interne APRÈS résolution, au
	// moment de la connexion ; seuls nos relais de la liste d'exceptions
	// explicite passent.
	conn, err := veridianDialSMTP(settings, addr) // + relais Google et TLS strict, fiche 115
	if err != nil {
		return preAcceptance(fmt.Errorf("failed to connect: %w", err))
	}

	smtpConn := newSMTPConnection(conn)
	defer smtpConn.Close()

	// Read greeting (use multiline to handle RFC 5321 multi-line banners - issue #183)
	code, err := smtpConn.readMultilineResponse()
	if err != nil {
		return preAcceptance(fmt.Errorf("failed to read greeting: %w", err))
	}
	if code != 220 {
		return preAcceptance(fmt.Errorf("unexpected greeting code: %d", code))
	}

	// Send EHLO - use configured hostname, fall back to from-email domain, then SMTP host
	hostname := settings.EHLOHostname
	if hostname == "" {
		if idx := strings.LastIndex(from, "@"); idx >= 0 {
			hostname = from[idx+1:]
		}
	}
	if hostname == "" {
		hostname = settings.Host
	}
	code, err = smtpConn.sendCommandMultiline(fmt.Sprintf("EHLO %s", hostname))
	if err != nil {
		return preAcceptance(fmt.Errorf("EHLO failed: %w", err))
	}
	if code != 250 {
		return preAcceptance(fmt.Errorf("EHLO rejected with code: %d", code))
	}

	// STARTTLS if enabled
	if settings.UseTLS {
		code, _, err = smtpConn.sendCommand("STARTTLS")
		if err != nil {
			return preAcceptance(fmt.Errorf("STARTTLS command failed: %w", err))
		}
		if code != 220 {
			return preAcceptance(fmt.Errorf("STARTTLS rejected with code: %d", code))
		}

		// Upgrade connection to TLS
		// Veridian fork: SkipTLSVerify (opt-in, défaut false) désactive la
		// vérification du cert pour un relai interne self-signed sur réseau
		// privé (cf. domain.SMTPSettings.SkipTLSVerify + garde-fou Validate
		// qui refuse skip vers un host public).
		tlsConfig := &tls.Config{
			ServerName:         settings.Host,
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: settings.SkipTLSVerify, //nolint:gosec // opt-in, host privé only (Validate)
		}
		tlsConn := tls.Client(conn, tlsConfig)
		if err := tlsConn.Handshake(); err != nil {
			return preAcceptance(fmt.Errorf("TLS handshake failed: %w", err))
		}

		// Replace connection with TLS connection
		smtpConn = newSMTPConnection(tlsConn)
		defer smtpConn.Close()

		// Send EHLO again after TLS
		code, err = smtpConn.sendCommandMultiline(fmt.Sprintf("EHLO %s", hostname))
		if err != nil {
			return preAcceptance(fmt.Errorf("EHLO after TLS failed: %w", err))
		}
		if code != 250 {
			return preAcceptance(fmt.Errorf("EHLO after TLS rejected with code: %d", code))
		}
	}

	// Authentication
	if settings.AuthType == "oauth2" {
		// OAuth2 XOAUTH2 authentication
		if oauth2Provider == nil {
			return preAcceptance(fmt.Errorf("OAuth2 authentication requires a token provider"))
		}

		accessToken, err := oauth2Provider.GetAccessToken(settings)
		if err != nil {
			return preAcceptance(fmt.Errorf("failed to get OAuth2 token: %w", err))
		}

		// XOAUTH2 format: base64("user=" + email + "\x01auth=Bearer " + token + "\x01\x01")
		// Use the sender email (from) as the user, not settings.Username
		// This ensures emails are sent from the correct mailbox and stored in its Sent folder
		xoauth2String := fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", from, accessToken)
		encoded := base64.StdEncoding.EncodeToString([]byte(xoauth2String))

		code, response, err := smtpConn.sendCommand(fmt.Sprintf("AUTH XOAUTH2 %s", encoded))
		if err != nil {
			return preAcceptance(fmt.Errorf("XOAUTH2 AUTH failed: %w", err))
		}
		if code != 235 {
			// Try refresh once if this looks like a token expiry (535)
			if code == 535 && oauth2Provider != nil {
				oauth2Provider.InvalidateCacheForSettings(settings)
				if newToken, retryErr := oauth2Provider.GetAccessToken(settings); retryErr == nil {
					retryXoauth2 := fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", from, newToken)
					retryEncoded := base64.StdEncoding.EncodeToString([]byte(retryXoauth2))
					if retryCode, _, retryErr := smtpConn.sendCommand(fmt.Sprintf("AUTH XOAUTH2 %s", retryEncoded)); retryErr == nil && retryCode == 235 {
						goto authComplete
					}
				}
			}
			// Decode error response for debugging (XOAUTH2 errors may be base64-encoded JSON)
			// The response may include an enhanced status code like "5.7.8 <base64>" so try both
			responseToTry := response
			if parts := strings.SplitN(response, " ", 2); len(parts) == 2 {
				responseToTry = parts[1] // Try the part after the status code
			}
			if decoded, decodeErr := base64.StdEncoding.DecodeString(responseToTry); decodeErr == nil && len(decoded) > 0 {
				return preAcceptance(fmt.Errorf("XOAUTH2 authentication failed: %s", string(decoded)))
			}
			// Also try the full response in case it's just base64
			if decoded, decodeErr := base64.StdEncoding.DecodeString(response); decodeErr == nil && len(decoded) > 0 {
				return preAcceptance(fmt.Errorf("XOAUTH2 authentication failed: %s", string(decoded)))
			}
			return preAcceptance(fmt.Errorf("XOAUTH2 authentication failed with code: %d, response: %s", code, response))
		}
	authComplete:
	} else {
		// Basic authentication (default)
		if settings.Username != "" && settings.Password != "" {
			// Use AUTH PLAIN
			authString := fmt.Sprintf("\x00%s\x00%s", settings.Username, settings.Password)
			encoded := base64.StdEncoding.EncodeToString([]byte(authString))
			code, _, err = smtpConn.sendCommand(fmt.Sprintf("AUTH PLAIN %s", encoded))
			if err != nil {
				return preAcceptance(fmt.Errorf("AUTH failed: %w", err))
			}
			if code != 235 {
				return preAcceptance(fmt.Errorf("authentication failed with code: %d", code))
			}
		}
	}

	// MAIL FROM - without any extensions (this is the key fix for issue #172)
	code, _, err = smtpConn.sendCommand(fmt.Sprintf("MAIL FROM:<%s>", from))
	if err != nil {
		return preAcceptance(fmt.Errorf("MAIL FROM failed: %w", err))
	}
	if code != 250 {
		return preAcceptance(fmt.Errorf("MAIL FROM rejected with code: %d", code))
	}

	// RCPT TO for each recipient
	for _, recipient := range to {
		if recipient == "" {
			continue
		}
		code, _, err = smtpConn.sendCommand(fmt.Sprintf("RCPT TO:<%s>", recipient))
		if err != nil {
			return preAcceptance(fmt.Errorf("RCPT TO failed for %s: %w", recipient, err))
		}
		if code != 250 && code != 251 {
			return preAcceptance(fmt.Errorf("RCPT TO rejected for %s with code: %d", recipient, code))
		}
	}

	// DATA
	code, _, err = smtpConn.sendCommand("DATA")
	if err != nil {
		return preAcceptance(fmt.Errorf("DATA command failed: %w", err))
	}
	if code != 354 {
		return preAcceptance(fmt.Errorf("DATA rejected with code: %d", code))
	}

	// Send message body using textproto.DotWriter for automatic dot-stuffing
	// Per RFC 5321 Section 4.5.2, lines starting with a period must be escaped
	// by doubling the period. This prevents the SMTP server from stripping
	// leading periods or misinterpreting them as end-of-message markers.
	// The DotWriter handles this automatically and also sends the terminating
	// CRLF.CRLF sequence when Close() is called.
	// See: https://datatracker.ietf.org/doc/html/rfc5321#section-4.5.2
	tw := textproto.NewWriter(bufio.NewWriter(smtpConn.conn))
	dw := tw.DotWriter()
	if _, err := dw.Write(msg); err != nil {
		dw.Close()
		return fmt.Errorf("failed to write message: %w", err)
	}
	if err := dw.Close(); err != nil {
		return fmt.Errorf("failed to close message: %w", err)
	}

	// Read response after DATA
	code, _, err = smtpConn.readResponse()
	if err != nil {
		return fmt.Errorf("failed to read DATA response: %w", err)
	}
	if code != 250 {
		return preAcceptance(fmt.Errorf("message rejected with code: %d", code))
	}

	// QUIT
	_, _, _ = smtpConn.sendCommand("QUIT")

	return nil
}

// SMTPService implements the domain.EmailProviderService interface for SMTP
type SMTPService struct {
	logger          logger.Logger
	oauth2Provider  OAuth2TokenProvider
	gmailHTTPClient veridianGmailHTTPDoer
}

// NewSMTPService creates a new instance of SMTPService
func NewSMTPService(logger logger.Logger) *SMTPService {
	return &SMTPService{
		logger:          logger,
		gmailHTTPClient: &http.Client{Timeout: 30 * time.Second},
	}
}

// NewSMTPServiceWithOAuth2 creates a new instance of SMTPService with OAuth2 support
func NewSMTPServiceWithOAuth2(logger logger.Logger, oauth2Provider OAuth2TokenProvider) *SMTPService {
	return &SMTPService{
		logger:          logger,
		oauth2Provider:  oauth2Provider,
		gmailHTTPClient: &http.Client{Timeout: 30 * time.Second},
	}
}

// SetOAuth2Provider sets the OAuth2 token provider for the SMTP service
func (s *SMTPService) SetOAuth2Provider(provider OAuth2TokenProvider) {
	s.oauth2Provider = provider
}

// SendEmail sends an email using SMTP
func (s *SMTPService) SendEmail(ctx context.Context, request domain.SendEmailProviderRequest) (sendErr error) {
	remoteAttempted := false
	defer func() {
		// Validation/MIME composition failures happen before any remote command.
		// Once a remote transport starts, only its explicit stage marker may prove
		// non-acceptance; unmarked post-DATA failures remain ambiguous.
		if sendErr != nil && !remoteAttempted && !emailerror.IsBeforeAcceptance(sendErr) {
			sendErr = emailerror.BeforeAcceptance(sendErr)
		}
	}()
	// Validate the request
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid request: %w", err)
	}

	if request.Provider.SMTP == nil {
		return fmt.Errorf("SMTP settings required")
	}

	smtpSettings := request.Provider.SMTP

	// Create and configure the message using go-mail for MIME composition
	msg := mail.NewMsg(mail.WithNoDefaultUserAgent())

	if err := msg.FromFormat(request.FromName, request.FromAddress); err != nil {
		return fmt.Errorf("invalid sender: %w", err)
	}
	if err := msg.To(request.To); err != nil {
		return fmt.Errorf("invalid recipient: %w", err)
	}

	// Collect all recipients for SMTP envelope
	recipients := []string{request.To}

	// Add CC recipients if specified (filter out empty strings)
	if len(request.EmailOptions.CC) > 0 {
		validCC := make([]string, 0, len(request.EmailOptions.CC))
		for _, ccAddr := range request.EmailOptions.CC {
			if ccAddr != "" {
				validCC = append(validCC, ccAddr)
			}
		}
		if len(validCC) > 0 {
			if err := msg.Cc(validCC...); err != nil {
				return fmt.Errorf("invalid CC recipients: %w", err)
			}
			recipients = append(recipients, validCC...)
		}
	}

	// Add BCC recipients if specified (filter out empty strings)
	if len(request.EmailOptions.BCC) > 0 {
		validBCC := make([]string, 0, len(request.EmailOptions.BCC))
		for _, bccAddr := range request.EmailOptions.BCC {
			if bccAddr != "" {
				validBCC = append(validBCC, bccAddr)
			}
		}
		if len(validBCC) > 0 {
			if err := msg.Bcc(validBCC...); err != nil {
				return fmt.Errorf("invalid BCC recipients: %w", err)
			}
			recipients = append(recipients, validBCC...)
		}
	}

	request.EmailOptions.ReplyTo = veridianDefaultReplyTo(request) // Veridian VER-296 : réponses sur notre domaine, fiche 112
	// Add Reply-To if specified
	if request.EmailOptions.ReplyTo != "" {
		if err := veridianSetReplyTo(msg, request); err != nil {
			return fmt.Errorf("invalid reply-to address: %w", err)
		}
	}

	// === Veridian (04/11/2026) === en-tetes X-Veridian-* (ex. X-Veridian-Forwarded des
	// copies de reponses). Liste blanche stricte : prefixe X-Veridian-, valeur sur une ligne.
	for k, v := range domain.VeridianExtraHeadersFromContext(ctx) {
		if strings.HasPrefix(k, "X-Veridian-") && !strings.ContainsAny(k, " :\r\n") && !strings.ContainsAny(v, "\r\n") {
			msg.SetGenHeader(mail.Header(k), v)
		}
	}

	// === Veridian (12/10/2026) === FIL DE CONVERSATION des relances de sequence.
	// In-Reply-To = Message-ID du mail precedent envoye a ce contact, References = la
	// chaine complete. Sans eux, le client du prospect (Gmail, Outlook, Apple Mail)
	// range chaque relance dans une conversation separee. Vides = rien n'est pose.
	if irt := veridianNormalizeMessageIDHeader(request.EmailOptions.InReplyTo); irt != "" {
		msg.SetGenHeader("In-Reply-To", irt)
	}
	if refs := veridianReferencesHeader(request.EmailOptions.References); refs != "" {
		msg.SetGenHeader("References", refs)
	}

	// === Veridian cold (conformité client mail, 2026-06-15) ===
	// Pas de header custom X-Message-ID sur le chemin SMTP : un vrai client mail
	// (Thunderbird/Apple Mail) n'en pose pas — c'est un tell de machine. Le
	// Message-ID RFC822 standard (posé juste en dessous) suffit au tracking interne
	// (réponses matchées via In-Reply-To/References, bounces cold via NDR IMAP).
	// Le fallback webhook SES qui relit X-Message-ID (extractXMessageIDFromHeaders
	// dans inbound_webhook_event_service.go) ne concerne QUE le chemin SES
	// (ses_service.go pose toujours le header) — pas le relai SMTP/cold, donc le
	// retrait ici est sans impact sur le tracking SES.

	// === Veridian cold (Lot 3 stop-on-reply) === Message-ID RFC822 DÉTERMINISTE.
	// Par défaut go-mail générerait un Message-ID aléatoire qu'on ne pourrait pas
	// relier à une réponse. On le rend matchable : <message_history.id@domaine>.
	// La réponse du prospect recopiera ce Message-ID dans In-Reply-To/References,
	// que le reply-detection retrouve par sa local-part. Vide => fallback go-mail
	// (non-régression). Cf. internal/service/veridian_send_message_id.go.
	if mid := veridianMessageIDForSend(request.MessageID, request.FromAddress); mid != "" {
		msg.SetMessageIDWithValue(mid)
	}

	// === Veridian cold (constat Robert 28/09, Date UTC mesurée sur un envoi
	// coldtunnel réel) === go-mail pose sinon `Date:` au fuseau du SERVEUR au
	// moment du WriteTo (UTC ici, un conteneur Docker) — un tell d'infra d'envoi,
	// jamais l'heure d'un poste utilisateur. On la pose nous-mêmes en heure locale
	// française (Europe/Paris), comme une boîte OVH/Gmail envoyée depuis la France.
	// Best-effort : tzdata absent (LoadLocation échoue) retombe sur l'heure serveur
	// — jamais d'échec d'envoi pour cette raison.
	sendLoc, sendLocErr := time.LoadLocation("Europe/Paris")
	if sendLocErr != nil {
		sendLoc = time.Local
	}
	msg.SetDateWithValue(time.Now().In(sendLoc))

	// Add RFC-8058 List-Unsubscribe headers for one-click unsubscribe.
	// Veridian : jamais sur un profil de prospection (verrou de classe, 29/11/2026).
	if request.EmailOptions.ListUnsubscribeURL != "" && !domain.VeridianProviderIsCold(request.Provider) {
		msg.SetGenHeader("List-Unsubscribe", fmt.Sprintf("<%s>", request.EmailOptions.ListUnsubscribeURL))
		msg.SetGenHeader("List-Unsubscribe-Post", "List-Unsubscribe=One-Click")
	}

	msg.Subject(request.Subject)

	// === Veridian cold (conformité client mail, 2026-06-15) ===
	// multipart/alternative : partie text/plain D'ABORD, partie text/html ENSUITE.
	// RFC 2046 §5.1.4 : les alternatives vont du moins riche au plus riche, le
	// client affiche la dernière qu'il sait rendre (donc le HTML pour un webmail,
	// le texte pour un client texte). go-mail écrit les parts dans l'ordre du
	// slice (SetBodyString = part[0], AddAlternativeString = append). Un HTML-only
	// est un tell anti-spam (HTML_IMAGE_ONLY / MIME_HTML_ONLY côté SpamAssassin).
	// Best-effort : pas de texte dérivable → on reste HTML-only (non-régression,
	// l'envoi n'échoue jamais pour cette raison).
	//
	// === Veridian (incident préheader 2026-08-24) ===
	// Le corps texte est résolu D'ABORD, puis passé au garde-fou « libellé de
	// gabarit résiduel » AVANT d'être posé sur le message — de sorte que les
	// TROIS chemins soient couverts : plain_text_only (texte fourni tel quel),
	// TextContent fourni, et texte dérivé du HTML. Un corps qui s'ouvre sur un
	// libellé interne placé avant la salutation fait ÉCHOUER l'envoi : on ne
	// répare pas en douce un gabarit cassé, on refuse de l'expédier.
	//
	// Discriminant d'ORIGINE sur le chemin « dérivé du HTML » : la seule forme de
	// la première ligne ne distingue pas une fuite d'un en-tête de marque
	// légitime (« Céline Gaetan » puis « Bonjour, » a exactement la signature de
	// l'incident). On n'y refuse donc l'envoi que si la ligne suspecte provient
	// bien d'un nœud NON RENDU du HTML (ou du <title>) — cf.
	// veridianHTMLHiddenTexts. Sur les deux chemins où le texte est fourni tel
	// quel, il n'y a pas de HTML à interroger et aucune ambiguïté d'origine : le
	// garde-fou s'applique sans condition.
	plainOnly := request.PlainTextOnly && strings.TrimSpace(request.TextContent) != ""
	var plainPart string
	derivedFromHTML := false
	switch {
	case plainOnly:
		plainPart = request.TextContent
	case strings.TrimSpace(request.TextContent) != "":
		plainPart = strings.TrimSpace(request.TextContent)
	default:
		plainPart = veridianHTMLToText(request.Content)
		derivedFromHTML = true
	}

	if leak := veridianTemplateLabelLeak(plainPart); leak != "" {
		if !derivedFromHTML || veridianTextComesFromHiddenNode(leak, request.Content) {
			return fmt.Errorf(
				"veridian guard: envoi refusé — la première ligne du corps texte est un libellé de gabarit résiduel (%q) placé avant la salutation ; corrigez le gabarit (préheader/mj-preview) avant d'envoyer",
				leak,
			)
		}
	}

	switch {
	case plainOnly:
		msg.SetBodyString(mail.TypeTextPlain, plainPart)
	case plainPart != "":
		msg.SetBodyString(mail.TypeTextPlain, plainPart)
		msg.AddAlternativeString(mail.TypeTextHTML, request.Content)
	default:
		msg.SetBodyString(mail.TypeTextHTML, request.Content)
	}

	// Add attachments if specified
	for i, att := range request.EmailOptions.Attachments {
		// Decode base64 content
		content, err := att.DecodeContent()
		if err != nil {
			return fmt.Errorf("attachment %d: failed to decode content: %w", i, err)
		}

		// Prepare file options for go-mail
		var fileOpts []mail.FileOption

		// Set content type if provided
		if att.ContentType != "" {
			fileOpts = append(fileOpts, mail.WithFileContentType(mail.ContentType(att.ContentType)))
		}

		// Add attachment or embed inline
		if att.Disposition == "inline" {
			// For inline attachments, set Content-ID for HTML references
			contentID := att.Filename
			fileOpts = append(fileOpts, mail.WithFileContentID(contentID))
			if err := msg.EmbedReader(att.Filename, bytes.NewReader(content), fileOpts...); err != nil {
				return fmt.Errorf("attachment %d: failed to embed inline: %w", i, err)
			}
		} else {
			if err := msg.AttachReader(att.Filename, bytes.NewReader(content), fileOpts...); err != nil {
				return fmt.Errorf("attachment %d: failed to attach: %w", i, err)
			}
		}
	}

	// Write the composed message to a buffer
	var buf bytes.Buffer
	if _, err := msg.WriteTo(&buf); err != nil {
		return fmt.Errorf("failed to write message: %w", err)
	}
	veridianSignOutgoing(ctx, request, &buf)                                    // Veridian VER-166 : DKIM du domaine vérifié de l'espace (fiche 97)
	if handled, err := veridianSendViaHub(ctx, request, buf.Bytes()); handled { // Veridian VER-289 : Gmail (Hub), fiche 112
		remoteAttempted = true
		return err
	}

	// Google requires the broad mail.google.com scope for SMTP XOAUTH2 and asks
	// send-only applications to use the Gmail API with gmail.send instead. Keep
	// the existing SMTP integration shape, but route Google OAuth2 MIME messages
	// through the minimal-scope API transport.
	if veridianUsesGmailAPI(smtpSettings) {
		remoteAttempted = true
		if err := veridianSendViaGmailAPI(ctx, smtpSettings, buf.Bytes(), s.oauth2Provider, s.gmailHTTPClient); err != nil {
			return fmt.Errorf("failed to send email: %w", err)
		}
		return nil
	}

	// Send using native net/smtp (avoids BODY=8BITMIME extension issues - fix for issue #172)
	// Use sendRawEmailWithSettings for Microsoft OAuth2 and basic SMTP support.
	remoteAttempted = true
	if err := sendRawEmailWithSettings(
		smtpSettings,
		request.FromAddress,
		recipients,
		buf.Bytes(),
		s.oauth2Provider,
	); err != nil {
		return fmt.Errorf("failed to send email: %w", err)
	}

	return nil
}

// smtpDialAllowlist donne les exceptions de la garde réseau pour la connexion
// SMTP. Variable de paquet uniquement pour que les tests joignent un faux
// serveur local explicitement autorisé ; la production ne la change jamais.
var smtpDialAllowlist = netguard.DefaultAllowlist

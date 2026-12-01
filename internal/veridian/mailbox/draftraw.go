package mailbox

import (
	"bytes"
	"fmt"
	"mime"
	"mime/multipart"
	"net/textproto"
	"strings"
	"time"

	"github.com/google/uuid"
)

// DraftInput : un brouillon de réponse, avant son rendu RFC 822.
type DraftInput struct {
	FromName    string
	FromAddress string
	To          []string
	Cc          []string
	Subject     string
	InReplyTo   string   // avec chevrons, "" si aucun
	References  []string // avec chevrons
	Date        time.Time
	Text        string
	HTML        string
	// Origin : « ia » ajoute X-Veridian-Draft-Origin ; un brouillon humain n'en porte pas.
	Origin string
}

// BuildDraftRaw rend le brouillon au format RFC 822 (multipart/alternative si HTML). Le Message-ID est neuf, de même domaine
// que l'expéditeur. Les octets sont ceux que Apple Mail, iOS et Thunderbird liront dans Brouillons.
func BuildDraftRaw(in DraftInput) ([]byte, error) {
	if strings.TrimSpace(in.FromAddress) == "" || len(in.To) == 0 {
		return nil, fmt.Errorf("brouillon sans expéditeur ou sans destinataire")
	}
	domain := in.FromAddress
	if i := strings.LastIndex(domain, "@"); i >= 0 {
		domain = domain[i+1:]
	}
	var head bytes.Buffer
	hdr := func(k, v string) { head.WriteString(k + ": " + v + "\r\n") }
	hdr("From", formatAddr(in.FromName, in.FromAddress))
	hdr("To", strings.Join(in.To, ", "))
	if len(in.Cc) > 0 {
		hdr("Cc", strings.Join(in.Cc, ", "))
	}
	hdr("Subject", mime.QEncoding.Encode("utf-8", in.Subject))
	hdr("Date", in.Date.UTC().Format(time.RFC1123Z))
	hdr("Message-ID", "<"+uuid.NewString()+"@"+domain+">")
	if in.InReplyTo != "" {
		hdr("In-Reply-To", in.InReplyTo)
	}
	if len(in.References) > 0 {
		hdr("References", strings.Join(in.References, " "))
	}
	hdr("MIME-Version", "1.0")
	if in.Origin == DraftOriginIA {
		hdr("X-Veridian-Draft-Origin", DraftOriginIA)
	}
	var buf bytes.Buffer
	if strings.TrimSpace(in.HTML) == "" {
		hdr("Content-Type", "text/plain; charset=utf-8")
		hdr("Content-Transfer-Encoding", "base64")
		head.WriteString("\r\n")
		if err := writeBase64Lines(&buf, []byte(in.Text)); err != nil {
			return nil, err
		}
		return append(head.Bytes(), buf.Bytes()...), nil
	}
	mw := multipart.NewWriter(&buf)
	hdr("Content-Type", "multipart/alternative; boundary="+mw.Boundary())
	head.WriteString("\r\n")
	for _, part := range []struct{ typ, body string }{{"text/plain", in.Text}, {"text/html", in.HTML}} {
		ph := textproto.MIMEHeader{}
		ph.Set("Content-Type", part.typ+"; charset=utf-8")
		ph.Set("Content-Transfer-Encoding", "base64")
		pw, err := mw.CreatePart(ph)
		if err != nil {
			return nil, err
		}
		if err := writeBase64Lines(pw, []byte(part.body)); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return append(head.Bytes(), buf.Bytes()...), nil
}

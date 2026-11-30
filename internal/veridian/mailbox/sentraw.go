package mailbox

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"mime"
	"mime/multipart"
	"net/textproto"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
)

// BuildSentRaw reconstitue le message envoyé (corps + pièces jointes) au format RFC 822, pour que les pièces jointes d'un
// mail écrit dans la boîte restent ouvrables dans « Envoyés » (30/11/2026, Robert : « il faut qu'on puisse mettre des
// pièces jointes dans les mails quand on utilise la boîte notifuse »). Le relais a reçu le même contenu ; seuls les
// en-têtes de transport diffèrent. Les pièces sont relues par ReadAttachment, dans l'ordre où elles ont été jointes.
func BuildSentRaw(in SentInput, atts []domain.Attachment) ([]byte, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := []string{
		"MIME-Version: 1.0",
		"Subject: " + mime.QEncoding.Encode("utf-8", in.Subject),
		"From: " + formatAddr(in.FromName, in.FromAddress),
		"Content-Type: multipart/mixed; boundary=" + mw.Boundary(),
	}
	var head bytes.Buffer
	for _, h := range hdr {
		head.WriteString(h + "\r\n")
	}
	head.WriteString("\r\n")

	bodyType, body := "text/plain", in.Text
	if strings.TrimSpace(in.HTML) != "" {
		bodyType, body = "text/html", in.HTML
	}
	bh := textproto.MIMEHeader{}
	bh.Set("Content-Type", bodyType+"; charset=utf-8")
	bh.Set("Content-Transfer-Encoding", "base64")
	pw, err := mw.CreatePart(bh)
	if err != nil {
		return nil, err
	}
	if err := writeBase64Lines(pw, []byte(body)); err != nil {
		return nil, err
	}

	for i, a := range atts {
		content, err := a.DecodeContent()
		if err != nil {
			return nil, fmt.Errorf("pièce jointe %d illisible: %w", i, err)
		}
		ct := strings.TrimSpace(a.ContentType)
		if ct == "" {
			ct = "application/octet-stream"
		}
		ah := textproto.MIMEHeader{}
		ah.Set("Content-Type", mime.FormatMediaType(ct, map[string]string{"name": a.Filename}))
		ah.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Filename}))
		ah.Set("Content-Transfer-Encoding", "base64")
		ap, err := mw.CreatePart(ah)
		if err != nil {
			return nil, err
		}
		if err := writeBase64Lines(ap, content); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return append(head.Bytes(), buf.Bytes()...), nil
}

// writeBase64Lines écrit le contenu en base64, en lignes de 76 caractères (RFC 2045).
func writeBase64Lines(w interface{ Write([]byte) (int, error) }, b []byte) error {
	enc := base64.StdEncoding.EncodeToString(b)
	for len(enc) > 76 {
		if _, err := w.Write([]byte(enc[:76] + "\r\n")); err != nil {
			return err
		}
		enc = enc[76:]
	}
	_, err := w.Write([]byte(enc + "\r\n"))
	return err
}

// withSentAttachments range le message reconstitué et ses pièces jointes RELISIBLES dans le mail sortant. Un échec garde
// les seuls noms (pièces non relisibles), jamais une erreur : le mail est déjà parti.
func withSentAttachments(in SentInput, atts []domain.Attachment) SentInput {
	if len(atts) == 0 {
		return in
	}
	raw, err := BuildSentRaw(in, atts)
	if err != nil || len(raw) > MaxRawBytes {
		return in
	}
	p, err := ParseRaw(raw)
	if err != nil || len(p.Attachments) != len(atts) {
		return in
	}
	in.Raw = raw
	in.AttachmentNames = p.Attachments
	return in
}

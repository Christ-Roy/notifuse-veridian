package mailbox

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
)

// 30/11/2026 : les pièces jointes d'un mail écrit dans la boîte s'ouvrent dans « Envoyés », octet pour octet.
func TestWithSentAttachments_ReadableInSent(t *testing.T) {
	pdf := []byte("%PDF-1.4\n" + string(bytes.Repeat([]byte{0, 1, 2, 250}, 300)))
	atts := []domain.Attachment{
		{Filename: "devis été 2026.pdf", Content: base64.StdEncoding.EncodeToString(pdf), ContentType: "application/pdf"},
		{Filename: "note.txt", Content: base64.StdEncoding.EncodeToString([]byte("bonjour")), ContentType: "text/plain"},
	}
	in := SentInput{FromAddress: "hugo@asd.fr", FromName: "Hugo", Subject: "Votre devis", HTML: "<p>Ci-joint</p>", Text: "Ci-joint"}
	out := withSentAttachments(in, atts)
	if len(out.Raw) == 0 || len(out.AttachmentNames) != 2 {
		t.Fatalf("message reconstitué et 2 pièces attendus: raw=%d pièces=%+v", len(out.Raw), out.AttachmentNames)
	}
	for i, want := range [][]byte{pdf, []byte("bonjour")} {
		a, b, err := ReadAttachment(out.Raw, i)
		if err != nil || !bytes.Equal(b, want) || !a.Available {
			t.Fatalf("pièce %d : %v %+v (%d octets)", i, err, a, len(b))
		}
	}
	if out.AttachmentNames[0].Name != "devis été 2026.pdf" || out.AttachmentNames[1].Name != "note.txt" {
		t.Fatalf("noms gardés, accents compris: %+v", out.AttachmentNames)
	}
}

func TestWithSentAttachments_NoneOrUnreadable(t *testing.T) {
	in := SentInput{Subject: "S", Text: "T"}
	if out := withSentAttachments(in, nil); out.Raw != nil {
		t.Fatal("sans pièce jointe, rien n'est reconstitué")
	}
	bad := []domain.Attachment{{Filename: "a.pdf", Content: "%%%"}}
	in.AttachmentNames = []Attachment{{Name: "a.pdf"}}
	if out := withSentAttachments(in, bad); out.Raw != nil || len(out.AttachmentNames) != 1 || out.AttachmentNames[0].Available {
		t.Fatalf("pièce illisible : les noms restent, rien de relisible: %+v", out)
	}
}

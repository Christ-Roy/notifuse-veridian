package mailapi

import (
	"encoding/base64"
	"strings"
	"testing"
)

// 30/11/2026 (Robert : « il faut qu'on puisse mettre des pièces jointes dans les mails quand on utilise la boîte
// notifuse ») : les pièces jointes d'un envoi ou d'une réponse partent au relais, jointes, avec leur type.
func TestSend_AttachmentsReachTheRelay(t *testing.T) {
	e, _ := newEnv(t)
	pdf := base64.StdEncoding.EncodeToString([]byte("%PDF-1.4 devis"))
	code, out, _ := e.do(t, "POST", "/api/veridian/mail.messages.send", map[string]any{
		"workspace_id": ws, "profile_id": "prof1", "to": "paul@cabinet.fr", "subject": "Votre devis", "text": "Ci-joint le devis.",
		"attachments": []map[string]any{
			{"filename": "devis-2026-118.pdf", "content": pdf},
			{"filename": "plan.png", "content": base64.StdEncoding.EncodeToString([]byte("png")), "content_type": "image/png", "disposition": "inline"},
		},
	})
	if code != 202 {
		t.Fatalf("%d %v", code, out)
	}
	atts := e.queue.entries[0].Payload.EmailOptions.Attachments
	if len(atts) != 2 {
		t.Fatalf("2 pièces jointes attendues dans la file: %+v", atts)
	}
	if atts[0].Filename != "devis-2026-118.pdf" || atts[0].Content != pdf || atts[0].ContentType != "application/pdf" || atts[0].Disposition != "attachment" {
		t.Fatalf("pièce 1 : type déduit de l'extension, toujours jointe: %+v", atts[0])
	}
	if atts[1].ContentType != "image/png" || atts[1].Disposition != "attachment" {
		t.Fatalf("pièce 2 : jamais « inline » pour un mail écrit à la main: %+v", atts[1])
	}
}

func TestReply_CarriesAttachments(t *testing.T) {
	e, _ := newEnv(t)
	reply, _ := seed(t, e)
	code, out, _ := e.do(t, "POST", "/api/veridian/mail.messages.reply", map[string]any{
		"workspace_id": ws, "in_reply_to_message": reply.ID, "text": "Voici le catalogue.",
		"attachments": []map[string]any{{"filename": "catalogue.pdf", "content": base64.StdEncoding.EncodeToString([]byte("pdf"))}},
	})
	if code != 202 {
		t.Fatalf("%d %v", code, out)
	}
	if a := e.queue.entries[0].Payload.EmailOptions.Attachments; len(a) != 1 || a[0].Filename != "catalogue.pdf" {
		t.Fatalf("%+v", a)
	}
}

func TestSend_AttachmentRefusals(t *testing.T) {
	e, _ := newEnv(t)
	b64 := func(n int) string { return base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", n))) }
	one := func(a map[string]any) map[string]any {
		return map[string]any{"workspace_id": ws, "profile_id": "prof1", "to": "ok@x.fr", "subject": "S", "text": "T", "attachments": []map[string]any{a}}
	}
	many := make([]map[string]any, 21)
	for i := range many {
		many[i] = map[string]any{"filename": "f.txt", "content": b64(1)}
	}
	cases := []struct {
		name string
		body map[string]any
	}{
		{"exécutable", one(map[string]any{"filename": "facture.exe", "content": b64(10)})},
		{"plus de 3 Mo", one(map[string]any{"filename": "gros.pdf", "content": b64(3*1024*1024 + 1)})},
		{"contenu qui n'est pas du base64", one(map[string]any{"filename": "a.pdf", "content": "%%%"})},
		{"nom absent", one(map[string]any{"content": b64(10)})},
		{"nom avec un chemin", one(map[string]any{"filename": "../etc/passwd", "content": b64(10)})},
		{"nom multiligne", one(map[string]any{"filename": "a.pdf\r\nBcc: z@x.fr", "content": b64(10)})},
		{"21 pièces", map[string]any{"workspace_id": ws, "profile_id": "prof1", "to": "ok@x.fr", "subject": "S", "text": "T", "attachments": many}},
		{"liste mal formée", map[string]any{"workspace_id": ws, "profile_id": "prof1", "to": "ok@x.fr", "subject": "S", "text": "T", "attachments": "devis.pdf"}},
	}
	for _, c := range cases {
		code, out, _ := e.do(t, "POST", "/api/veridian/mail.messages.send", c.body)
		if code != 400 {
			t.Errorf("%s : 400 attendu, %d %v", c.name, code, out)
		}
	}
	if len(e.queue.entries) != 0 {
		t.Fatalf("rien ne part quand une pièce est refusée: %d", len(e.queue.entries))
	}
}

package mailbox

import (
	"strings"
	"testing"
	"time"
)

// Épreuves du rendu RFC 822 d'un brouillon (sans base).

func TestBuildDraftRaw_FilEtEnteteIA(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	raw, err := BuildDraftRaw(DraftInput{FromName: "Hugo", FromAddress: "hugo@asd.fr", To: []string{"marie@exemple.fr"},
		Subject: "Re: Présentation ASD", InReplyTo: "<rep1@exemple.fr>", References: []string{"<j0@asd.fr>", "<rep1@exemple.fr>"},
		Date: at, Text: "Bonjour, quand puis-je vous appeler ?", Origin: DraftOriginIA})
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseRaw(raw)
	if err != nil {
		t.Fatal(err)
	}
	if p.From != "hugo@asd.fr" || len(p.To) != 1 || p.To[0] != "marie@exemple.fr" {
		t.Fatalf("expéditeur ou destinataire : %q %v", p.From, p.To)
	}
	if p.Subject != "Re: Présentation ASD" {
		t.Fatalf("objet relu : %q", p.Subject)
	}
	if p.InReplyTo != "<rep1@exemple.fr>" || len(p.References) != 2 {
		t.Fatalf("fil : irt=%q refs=%v", p.InReplyTo, p.References)
	}
	if !strings.Contains(p.Text, "quand puis-je vous appeler") {
		t.Fatalf("corps : %q", p.Text)
	}
	if !strings.Contains(string(raw), "X-Veridian-Draft-Origin: ia\r\n") {
		t.Fatal("en-tête IA absent d'un brouillon IA")
	}
}

func TestBuildDraftRaw_HumainSansEnteteEtHTML(t *testing.T) {
	raw, err := BuildDraftRaw(DraftInput{FromAddress: "hugo@asd.fr", To: []string{"marie@exemple.fr"}, Subject: "Re: X",
		Date: time.Now(), Text: "texte", HTML: "<p>html</p>", Origin: DraftOriginHuman})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "X-Veridian-Draft-Origin") {
		t.Fatal("un brouillon humain ne porte pas l'en-tête IA")
	}
	p, err := ParseRaw(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Text, "texte") || !strings.Contains(p.HTML, "<p>html</p>") {
		t.Fatalf("texte et HTML relus : %q / %q", p.Text, p.HTML)
	}
}

func TestBuildDraftRaw_RefusSansDestinataire(t *testing.T) {
	if _, err := BuildDraftRaw(DraftInput{FromAddress: "hugo@asd.fr", Text: "x"}); err == nil {
		t.Fatal("un brouillon sans destinataire est refusé")
	}
}

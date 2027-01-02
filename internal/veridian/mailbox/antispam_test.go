package mailbox

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Challenge anti-spam reçu le 01/12/2026 (Mailinblack) : expéditeur sous invitations.mailinblack.com, Message-ID du moteur
// Mailinblack, objet « Re: Re: … » (une réponse liée à un envoi), corps HTML seul avec un bloc <style>.
func challengeMailinblack() *Parsed {
	return &Parsed{
		From:      "ap_corporate_gecitech@invitations.mailinblack.com",
		Subject:   "Re: Re: Eurobinox et la vente en ligne",
		MessageID: "<2113032163.24189.1796130417357@mib-daemon-engine-54c5f64c84-nhp5j>",
		HTML:      `<html><head><style>Invitation body{width:100% !important;-webkit-text-size-adjust:100%}</style></head><body><p>Vérification de l'expéditeur : merci de confirmer.</p></body></html>`,
	}
}

func TestIsAntispam_MailinblackReel(t *testing.T) {
	if !IsAntispamChallenge(challengeMailinblack()) {
		t.Fatal("challenge Mailinblack réel non reconnu")
	}
}

// Motif isolé : l'expéditeur sous invitations.mailinblack.com suffit, sans le Message-ID du moteur.
func TestIsAntispam_MailinblackParExpediteurSeul(t *testing.T) {
	p := &Parsed{From: "ap_corporate_gecitech@invitations.mailinblack.com", Subject: "Re: devis", MessageID: "<x@exemple.fr>"}
	if !IsAntispamChallenge(p) {
		t.Fatal("expéditeur Mailinblack seul non reconnu")
	}
}

// Motif isolé : le Message-ID du moteur Mailinblack suffit, sans expéditeur reconnu.
func TestIsAntispam_MessageIDMailinblackSeul(t *testing.T) {
	p := &Parsed{From: "service@exemple.fr", Subject: "Re: devis", MessageID: "<1@mib-daemon-engine-abc>"}
	if !IsAntispamChallenge(p) {
		t.Fatal("Message-ID mib-daemon-engine seul non reconnu")
	}
}

// Un challenge relié à un envoi (objet Re:) sort des réponses humaines : reply_auto, jamais reply_human.
func TestClassify_ChallengeLieEstAuto(t *testing.T) {
	v := Classify(challengeMailinblack(), nil, true)
	if v.Kind != KindReplyAuto {
		t.Fatalf("challenge : reply_auto attendu, reçu %s", v.Kind)
	}
}

func TestIsAntispam_VerificationDeLExpediteur(t *testing.T) {
	p := &Parsed{From: "service@exemple.fr", Subject: "Vérification de l'expéditeur", MessageID: "<a@exemple.fr>"}
	if !IsAntispamChallenge(p) {
		t.Fatal("objet « Vérification de l'expéditeur » non reconnu")
	}
}

func TestIsAntispam_XefiAntispam(t *testing.T) {
	p := &Parsed{From: "antispam@xefi.fr", Subject: "Confirmez votre adresse", MessageID: "<b@xefi.fr>"}
	if !IsAntispamChallenge(p) {
		t.Fatal("challenge Xefi antispam non reconnu")
	}
}

// Régression : un vrai humain qui répond reste reply_human, même à un envoi lié.
func TestClassify_HumainLieResteHumain(t *testing.T) {
	p := &Parsed{From: "marie@exemple.fr", Subject: "Re: votre devis", MessageID: "<c@exemple.fr>", Text: "Pouvez-vous m'envoyer un prix ?"}
	if IsAntispamChallenge(p) {
		t.Fatal("un humain ne doit pas être pris pour un challenge")
	}
	if v := Classify(p, nil, true); v.Kind != KindReplyHuman {
		t.Fatalf("humain : reply_human attendu, reçu %s", v.Kind)
	}
}

// Le texte d'un mail HTML seul ne contient ni CSS ni balise de style : c'est ce qui part au classifieur et ce qui s'affiche.
func TestHTMLToText_SansCSS(t *testing.T) {
	got := HTMLToText(challengeMailinblack().HTML)
	if strings.Contains(got, "width") || strings.Contains(got, "{") || strings.Contains(got, "Invitation body") {
		t.Fatalf("CSS dans le texte : %q", got)
	}
	if !strings.Contains(got, "Vérification de l'expéditeur") {
		t.Fatalf("le texte utile doit rester : %q", got)
	}
}

// Challenge réel (en-têtes d'origine, corps réduit) passé par le vrai parseur : le kind doit être reply_auto.
func TestClassify_ChallengeReelPasseParLeParseur(t *testing.T) {
	raw, err := os.ReadFile("testdata/challenge-mailinblack.eml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseRaw(raw)
	if err != nil {
		t.Fatal(err)
	}
	// Sans rattachement (cas de production : pas d'In-Reply-To, expéditeur inconnu) comme avec rattachement : reply_auto.
	for _, linked := range []bool{false, true} {
		if v := finalVerdict(Verdict{}, p, raw, linked, linked); v.Kind != KindReplyAuto {
			t.Fatalf("challenge réel (lié=%v) : reply_auto attendu, reçu %s (from=%q msgid=%q)", linked, v.Kind, p.From, p.MessageID)
		}
	}
}

// Un mail non relié reste « other » hors challenge : la règle anti-spam n'élargit pas le périmètre des réponses.
func TestFinalVerdict_NonLieSansChallengeEstOther(t *testing.T) {
	p := &Parsed{From: "inconnu@exemple.fr", Subject: "Bonjour", MessageID: "<z@exemple.fr>", Text: "Un message"}
	if v := finalVerdict(Verdict{}, p, nil, false, false); v.Kind != KindOther {
		t.Fatalf("non relié : other attendu, reçu %s", v.Kind)
	}
}

// Un contact connu envoie sa lettre d'information ou sa facture : ce n'est pas une réponse. S'il écrit lui-même, c'en est une.
func TestFinalVerdict_ContactConnuSansCiter(t *testing.T) {
	for corps, veut := range map[string]Kind{
		"Subject: Facture 12\r\n\r\nVotre facture est jointe.":                        KindReplyAuto,
		"Subject: Nos offres\r\nList-Unsubscribe: <https://x.fr/u>\r\n\r\nDécouvrez.": KindReplyAuto,
		"Subject: Bonjour\r\n\r\nRappelez-moi svp.":                                   KindReplyHuman,
	} {
		raw := []byte("From: jean@exemple.fr\r\n" + corps)
		p, err := ParseRaw(raw)
		require.NoError(t, err)
		require.Equal(t, veut, finalVerdict(Classify(p, raw, true), p, raw, true, false).Kind, corps)
	}
}

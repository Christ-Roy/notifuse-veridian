package domain

import "testing"

// VER-220 (23/11/2026), origine exigée le 25/12/2026 : « Relay access denied » ne fait une adresse
// morte que si le serveur du DESTINATAIRE l'a émis. Diagnostics réels relevés en prod (robertbrunon,
// guilhemjacquet).
var relayDeniedDiagnostics = []string{
	"smtp; 554 5.7.1 <pax@voyage-essai.example>: Relay access denied",
	"smtp; 554 5.7.1 <contact@qualite-essai.example>: Relay access denied",
	"554 5.7.1 <x@y.fr>: Relay access denied (in reply to RCPT TO command)",
}

func classifySMTP(diag string) BounceClassification {
	return ClassifyBounce(BounceInput{Provider: EmailProviderKindSMTP, Type: "Bounce", Subtype: "5.7.1", Diagnostic: diag})
}

func TestClassifyBounce_RelayAccessDenied_ByRecipientServerIsHard(t *testing.T) {
	for _, diag := range relayDeniedDiagnostics {
		d := VeridianAnnotateRelayOrigin(diag, VeridianRelayOriginExternal, "mx1.mail.ovh.net.")
		if got := classifySMTP(d); got != BounceClassificationHard {
			t.Fatalf("%q : attendu Hard, obtenu %v", d, got)
		}
	}
}

// Essai rouge (infra, 25/12/2026) : le même texte émis par NOTRE relais reste un échec temporaire.
func TestClassifyBounce_RelayAccessDenied_ByOurRelayStaysTemporary(t *testing.T) {
	for _, diag := range relayDeniedDiagnostics {
		d := VeridianAnnotateRelayOrigin(diag, VeridianRelayOriginOurs, "smtp.messagerie-nord-776.fr")
		if got := classifySMTP(d); got != BounceClassificationSoftCount {
			t.Fatalf("%q : attendu SoftCount (temporaire), obtenu %v", d, got)
		}
	}
}

// Sans origine lue (aucune annotation), la règle ne s'applique pas : le code 5.7.x décide, refus
// de politique (le contact reste dans ses listes), comme avant VER-220.
func TestClassifyBounce_RelayAccessDenied_UnknownOriginIsNotHard(t *testing.T) {
	for _, diag := range relayDeniedDiagnostics {
		if got := classifySMTP(diag); got != BounceClassificationPolicyRefusal {
			t.Fatalf("%q : attendu PolicyRefusal, obtenu %v", diag, got)
		}
	}
}

func TestClassifyBounce_RelayAccessDenied_OtherRulesUnchanged(t *testing.T) {
	// Un vrai refus de politique (filtre, liste noire) reste un refus de politique, même annoté.
	for _, diag := range []string{
		"smtp; 554 5.7.1 Spam message rejected",
		"smtp; 554 5.7.1 Client host 37.187.199.185 blocked using ZEN",
		"smtp; 554 5.7.1 Service unavailable; Client host [51.210.7.44] blocked",
	} {
		d := VeridianAnnotateRelayOrigin(diag, VeridianRelayOriginExternal, "mx1.mail.ovh.net")
		if got := classifySMTP(d); got != BounceClassificationPolicyRefusal {
			t.Fatalf("%q : attendu PolicyRefusal, obtenu %v", d, got)
		}
	}
	if VeridianIsRelayAccessDenied("4.7.1", "451 4.7.1 Relay access denied, try later") {
		t.Fatal("un refus temporaire (4.x) n'est pas une adresse morte")
	}
	if VeridianIsRelayAccessDenied("5.4.1", "smtp; 550 5.4.1 Relay access denied") {
		t.Fatal("un 5.4.1 garde la règle d'octobre (TestClassifyBounce)")
	}
}

func TestVeridianAnnotateRelayOrigin(t *testing.T) {
	d := VeridianAnnotateRelayOrigin("smtp; 554 5.7.1 <a@b.fr>: Relay access denied", VeridianRelayOriginExternal, "mx4.mail.ovh.net. (178.32.124.207, the server for the domain b.fr.)")
	if want := "smtp; 554 5.7.1 <a@b.fr>: Relay access denied [veridian-remote-mta=externe:mx4.mail.ovh.net]"; d != want {
		t.Fatalf("annotation : %q, attendu %q", d, want)
	}
	if VeridianRelayOriginOf(d) != VeridianRelayOriginExternal {
		t.Fatal("origine non relue")
	}
	// Une seconde annotation ne s'ajoute pas (rejeu du réconciliateur) ; sans origine, rien ne change.
	if again := VeridianAnnotateRelayOrigin(d, VeridianRelayOriginOurs, "x"); again != d {
		t.Fatalf("seconde annotation : %q", again)
	}
	if plain := VeridianAnnotateRelayOrigin("x", VeridianRelayOriginUnknown, "h"); plain != "x" {
		t.Fatalf("origine inconnue : %q", plain)
	}
	if VeridianRelayOriginOf("[veridian-remote-mta=autre:x]") != VeridianRelayOriginUnknown {
		t.Fatal("une origine hors liste n'est pas lue")
	}
}

// Les 62 couples (Reporting-MTA, Remote-MTA) distincts des 164 rapports « Relay access denied » relus
// en prod le 25/12/2026 : tous refusés par le serveur du destinataire (aucun Remote-MTA n'est un de nos
// relais). Hôtes SMTP des profils de la prod, fournisseurs publics compris.
var prodSMTPHosts = []string{
	"gmail.hub.veridian.internal", "mail.infomaniak.com", "mail.plomberie-essai.example", "smtp.agences-veridian.fr",
	"smtp.agence-veridian.fr", "smtp.distribution-essai.example", "smtp.contact.distribution-essai.example",
	"smtp.contacto.photos-essai.example", "smtp.gmail.com", "smtp.hostinger.com", "smtp.mail.ovh.net",
	"smtp.messagerie-nord-776.fr", "smtp-relay.brevo.com", "ssl0.ovh.net",
}

var prodRelayDeniedPairs = [][2]string{
	{"googlemail.com", "dynamite-agency.fr."},
	{"googlemail.com", "mx4.mail.ovh.net."},
	{"googlemail.com", "womendirect-it.mail.eo.outlook.com."},
	{"mail.plomberie-essai.example", "altair-mail01.eskemm.net"},
	{"mail.plomberie-essai.example", "eforward3.registrar-servers.com"},
	{"mail.plomberie-essai.example", "mail.octa2-solutions.fr"},
	{"mail.plomberie-essai.example", "mail.webador.com"},
	{"mail.plomberie-essai.example", "mx1.hostinger.com"},
	{"mail.plomberie-essai.example", "mx1.mail.ovh.net"},
	{"mail.plomberie-essai.example", "mx1.ovh.net"},
	{"mail.plomberie-essai.example", "mx4.mail.ovh.net"},
	{"mail.plomberie-essai.example", "spool.mail.gandi.net"},
	{"mo558.mail-out.ovh.net", "mx4.mail.ovh.net"},
	{"relay.mailchannels.net", "mx1.mail.ovh.net"},
	{"smtp.agence-veridian.fr", "mail.chienscosmopolites.fr"},
	{"smtp.agence-veridian.fr", "mx1.hostinger.com"},
	{"smtp.agence-veridian.fr", "mx1.hostinger.fr"},
	{"smtp.agence-veridian.fr", "mx1.mail.ovh.net"},
	{"smtp.agence-veridian.fr", "mx2.chronotech.net"},
	{"smtp.agence-veridian.fr", "mx2.netim.net"},
	{"smtp.agence-veridian.fr", "mx4.mail.ovh.net"},
	{"smtp.agence-veridian.fr", "spool.mail.gandi.net"},
	{"smtp.agences-veridian.fr", "mx1.mail.ovh.net"},
	{"smtp.agences-veridian.fr", "mx4.mail.ovh.net"},
	{"smtp.agences-veridian.fr", "spool.mail.gandi.net"},
	{"smtp.distribution-essai.example", "mx1.hostinger.com"},
	{"smtp.distribution-essai.example", "mx1.hostinger.fr"},
	{"smtp.distribution-essai.example", "mx1.mail.ovh.net"},
	{"smtp.distribution-essai.example", "mx1.privateemail.com"},
	{"smtp.distribution-essai.example", "spool.mail.gandi.net"},
	{"smtp.contact.distribution-essai.example", "altair-mail01.eskemm.net"},
	{"smtp.contact.distribution-essai.example", "antares-mail01.proxi.technology"},
	{"smtp.contact.distribution-essai.example", "mail.octa-solutions.fr"},
	{"smtp.contact.distribution-essai.example", "mx.hiwit.net"},
	{"smtp.contact.distribution-essai.example", "mx1.hosting24.com"},
	{"smtp.contact.distribution-essai.example", "mx1.hostinger.com"},
	{"smtp.contact.distribution-essai.example", "mx1.hostinger.fr"},
	{"smtp.contact.distribution-essai.example", "mx1.mail.ovh.net"},
	{"smtp.contact.distribution-essai.example", "mx1.ovh.net"},
	{"smtp.contact.distribution-essai.example", "mx4.mail.ovh.net"},
	{"smtp.contact.distribution-essai.example", "spool.mail.gandi.net"},
	{"smtp.contacto.photos-essai.example", "eforward1.registrar-servers.com"},
	{"smtp.contacto.photos-essai.example", "eforward2.registrar-servers.com"},
	{"smtp.messagerie-nord-776.fr", "altair-mail01.eskemm.net"},
	{"smtp.messagerie-nord-776.fr", "antares-mail01.proxi.technology"},
	{"smtp.messagerie-nord-776.fr", "eforward2.registrar-servers.com"},
	{"smtp.messagerie-nord-776.fr", "mail.lecastellan.com"},
	{"smtp.messagerie-nord-776.fr", "mail.misesurorbite.net"},
	{"smtp.messagerie-nord-776.fr", "mail.octa-solutions.fr"},
	{"smtp.messagerie-nord-776.fr", "mail.webador.com"},
	{"smtp.messagerie-nord-776.fr", "mx0.mail.ovh.net"},
	{"smtp.messagerie-nord-776.fr", "mx02.cloud.vadesecure.com"},
	{"smtp.messagerie-nord-776.fr", "mx1.addonline.fr"},
	{"smtp.messagerie-nord-776.fr", "mx1.hostinger.com"},
	{"smtp.messagerie-nord-776.fr", "mx1.hostinger.fr"},
	{"smtp.messagerie-nord-776.fr", "mx1.mail.ovh.net"},
	{"smtp.messagerie-nord-776.fr", "mx1.ovh.net"},
	{"smtp.messagerie-nord-776.fr", "mx4.mail.ovh.net"},
	{"smtp.messagerie-nord-776.fr", "pmg1.siteparc.fr"},
	{"smtp.messagerie-nord-776.fr", "pmg2.siteparc.fr"},
	{"smtp.messagerie-nord-776.fr", "spool.mail.gandi.net"},
	{"smtp.messagerie-nord-776.fr", "vade-mx-fr02.hornetsecurity.com"},
}

func TestVeridianRelayOriginFrom_ProdReportsAreRecipientServers(t *testing.T) {
	for _, p := range prodRelayDeniedPairs {
		if got := VeridianRelayOriginFrom(p[1], p[0], prodSMTPHosts); got != VeridianRelayOriginExternal {
			t.Errorf("Reporting-MTA %q, Remote-MTA %q : attendu externe, obtenu %q", p[0], p[1], got)
		}
	}
}

// Essai rouge (infra, 25/12/2026) : un refus émis par un de nos relais n'est jamais pris pour le
// serveur du destinataire.
func TestVeridianRelayOriginFrom_OurRelays(t *testing.T) {
	for _, c := range [][2]string{
		{"smtp.messagerie-nord-776.fr", "smtp.messagerie-nord-776.fr."},                        // le relais se refuse à lui-même
		{"smtp.contact.distribution-essai.example", "mx.distribution-essai.example"}, // même domaine que le rapporteur
		{"mail.plomberie-essai.example", "smtp.agence-veridian.fr"},                          // relais SMTP d'un profil de l'espace
		{"mail.plomberie-essai.example", "relay.veridian.site (51.210.7.44)"},                // relais d'infrastructure
	} {
		if got := VeridianRelayOriginFrom(c[1], c[0], prodSMTPHosts); got != VeridianRelayOriginOurs {
			t.Errorf("Reporting-MTA %q, Remote-MTA %q : attendu notre relais, obtenu %q", c[0], c[1], got)
		}
	}
	for _, remote := range []string{"", "  ", "[51.210.7.44]", "localhost"} {
		if got := VeridianRelayOriginFrom(remote, "smtp.messagerie-nord-776.fr", prodSMTPHosts); got != VeridianRelayOriginUnknown {
			t.Errorf("Remote-MTA %q : attendu inconnu, obtenu %q", remote, got)
		}
	}
}

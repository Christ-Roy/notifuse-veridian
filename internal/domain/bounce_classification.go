// Package domain — bounce classification.
//
// ClassifyBounce maps a provider-specific (bounceType, bounceSubType, diagnostic)
// tuple to one of three outcomes used by the inbound webhook pipeline:
//
//   - BounceClassificationHard       — escalate immediately (mark contact_lists
//     as bounced and flip message_history to bounced).
//   - BounceClassificationSoftCount  — temporary failure attributable to the
//     recipient (mailbox full, transient, undetermined, …). Counts toward the
//     workspace-configured soft-bounce threshold; the caller decides whether
//     repeated occurrences should escalate to Hard.
//   - BounceClassificationSoftIgnore — temporary failure attributable to the
//     message itself (too large, content rejected, attachment rejected, …).
//     Never counts, never escalates.
//
// Per-provider mapping summary:
//
//   - SES        — `Permanent/*` → Hard. `Transient/MessageTooLarge|ContentRejected|
//     AttachmentRejected` → SoftIgnore. `Transient/General` → Hard if diagnostic
//     matches retry exhaustion (SMTP `4.4.7` or "message expired"); otherwise
//     SoftCount. Other `Transient/*` and `Undetermined` → SoftCount.
//   - Mailgun    — `hardbounce`/`permanent` → Hard. `softbounce`/`temporary` →
//     SoftCount.
//   - Mailjet    — `hardbounce` → Hard. `softbounce` → SoftCount.
//   - Postmark   — `HardBounce`/`Blocked`, or any value containing "hard" → Hard.
//     `MessageContent`/`RuleBlocked` (message-level rejections) → SoftIgnore.
//     `SoftBounce` and other "soft" values → SoftCount.
//   - SparkPost  — bounce class codes 10/30/90 → Hard. 1/20-25/40/50-54/60/70/
//     80/100 → SoftCount.
//   - SendGrid   — `bounce` or category "invalid address" → Hard.
//     `blocked`/`dropped` and the documented temporary categories → SoftCount.
//   - SMTP       — `hardbounce` → Hard, otherwise SoftCount. Cold Veridian
//     (NDR du relai Postfix) : classement par code DSN, voir classifyDSNCode
//     (5.1.x Hard, 5.2.2 et 5.4.x SoftCount, 5.7.x PolicyRefusal).
//
// Unknown/empty inputs default to SoftCount: the threshold check still gives
// repeated failures a chance to escalate, but we do not unilaterally mark a
// list as bounced from a single ambiguous event.
package domain

import (
	"regexp"
	"strings"
)

// BounceClassification is the outcome of classifying an inbound bounce event.
type BounceClassification int

const (
	// BounceClassificationHard means the bounce is permanent or otherwise
	// should immediately mark the recipient as bounced.
	BounceClassificationHard BounceClassification = iota
	// BounceClassificationSoftCount means the bounce is temporary but
	// attributable to the recipient and counts toward the soft-bounce
	// threshold.
	BounceClassificationSoftCount
	// BounceClassificationSoftIgnore means the bounce describes a problem
	// with the message (too large, content rejected, …) and must not count
	// against the recipient.
	BounceClassificationSoftIgnore
	// BounceClassificationPolicyRefusal (Veridian fork, 2026-10-06) means the
	// receiving server refused the message for a POLICY reason (RFC 3463 class
	// 5.7.x : spam filter, sender reputation, authentication, relay denied).
	// The mailbox is not dead: the contact must NOT be suppressed, but the
	// refusal says something about OUR sender reputation, so it is recorded on
	// message_history (bounce_type "PolicyBounce", bounced_at left NULL) and
	// counted by the reputation gate.
	BounceClassificationPolicyRefusal
)

// DefaultSoftBounceThreshold is the fallback consecutive-soft-bounce count
// after which a contact is escalated to Hard. Workspace settings may override
// this value in the range [1, 20].
const DefaultSoftBounceThreshold = 5

// BounceInput carries the raw, provider-specific signal that ClassifyBounce
// inspects.
type BounceInput struct {
	Provider   EmailProviderKind
	Type       string
	Subtype    string
	Diagnostic string
}

// retryExhaustedRe matches the SMTP enhanced status code SES emits after it
// has retried for 840 minutes and given up.
var retryExhaustedRe = regexp.MustCompile(`\b4\.4\.7\b`)

// dsnEnhancedCodeRe matches an RFC 3463 enhanced status code (e.g. "5.1.1",
// "4.2.2") anywhere in a string. Used by the Veridian SMTP path to classify
// Postfix NDR diagnostics that carry no hardbounce/softbounce label.
var dsnEnhancedCodeRe = regexp.MustCompile(`\b([45])\.(\d{1,3})\.(\d{1,3})\b`)

// classifyDSNCode extracts an enhanced DSN status code from s and maps it to a
// bounce classification. Veridian fork, cold bounce loop; refined 2026-10-06
// after three contacts (gizeh 5.7.133, abh 5.2.2, dallmayr 5.4.14) were
// suppressed although their mailbox was fine (only cotentin, 5.1.10, was a
// really dead address):
//
//	4.x.x       SoftCount (transient)
//	5.1.x       Hard (bad destination address: unknown user, bad domain)
//	5.2.2       SoftCount (mailbox full)
//	5.4.x       SoftCount (routing / network problem on the recipient side)
//	5.7.x       PolicyRefusal (policy rejection: reputation event, no suppression)
//	other 5.x.x Hard (unchanged behaviour: permanent failure)
//
// Returns nil when no code is present (caller falls through to the safe default).
func classifyDSNCode(s string) *BounceClassification {
	if s == "" {
		return nil
	}
	m := dsnEnhancedCodeRe.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	var c BounceClassification
	switch m[1] {
	case "4":
		c = BounceClassificationSoftCount
	case "5":
		switch {
		case m[2] == "1":
			c = BounceClassificationHard
		case m[2] == "2" && m[3] == "2":
			c = BounceClassificationSoftCount
		case m[2] == "4":
			c = BounceClassificationSoftCount
		case m[2] == "7":
			c = BounceClassificationPolicyRefusal
		default:
			c = BounceClassificationHard
		}
	default:
		return nil
	}
	return &c
}

// isRecipientRejected541 : code 5.4.1 (dans le sous-type ou le diagnostic) ET libelle
// « recipient address rejected » dans le diagnostic.
func isRecipientRejected541(subtype, diagnostic string) bool {
	if !strings.Contains(strings.ToLower(diagnostic), "recipient address rejected") {
		return false
	}
	return dsn541Re.MatchString(subtype) || dsn541Re.MatchString(diagnostic)
}

var dsn541Re = regexp.MustCompile(`\b5\.4\.1\b`)

// isRetryExhaustedDiagnostic reports whether the SMTP diagnostic indicates
// SES retry exhaustion (effectively undeliverable).
func isRetryExhaustedDiagnostic(diagnostic string) bool {
	if diagnostic == "" {
		return false
	}
	lower := strings.ToLower(diagnostic)
	if strings.Contains(lower, "message expired") {
		return true
	}
	return retryExhaustedRe.MatchString(lower)
}

// ClassifyBounce decides how a bounce event should affect downstream state.
// The function is pure and safe for concurrent use.
func ClassifyBounce(in BounceInput) BounceClassification {
	bounceType := strings.ToLower(strings.TrimSpace(in.Type))
	subtype := strings.ToLower(strings.TrimSpace(in.Subtype))

	switch in.Provider {
	case EmailProviderKindSES:
		switch bounceType {
		case "permanent":
			return BounceClassificationHard
		case "transient":
			switch subtype {
			case "messagetoolarge", "contentrejected", "attachmentrejected":
				return BounceClassificationSoftIgnore
			case "general":
				if isRetryExhaustedDiagnostic(in.Diagnostic) {
					return BounceClassificationHard
				}
				return BounceClassificationSoftCount
			default:
				return BounceClassificationSoftCount
			}
		case "undetermined":
			return BounceClassificationSoftCount
		}

	case EmailProviderKindMailgun:
		if bounceType == "hardbounce" || bounceType == "permanent" ||
			subtype == "hardbounce" || subtype == "permanent" {
			return BounceClassificationHard
		}
		if bounceType == "softbounce" || bounceType == "temporary" ||
			subtype == "softbounce" || subtype == "temporary" {
			return BounceClassificationSoftCount
		}

	case EmailProviderKindMailjet:
		if bounceType == "hardbounce" {
			return BounceClassificationHard
		}
		if bounceType == "softbounce" {
			return BounceClassificationSoftCount
		}

	case EmailProviderKindPostmark:
		// Message-level rejections — the recipient is fine, the payload isn't.
		switch bounceType {
		case "messagecontent", "ruleblocked":
			return BounceClassificationSoftIgnore
		}
		if bounceType == "blocked" || subtype == "blocked" {
			return BounceClassificationHard
		}
		if strings.Contains(bounceType, "hard") || strings.Contains(subtype, "hard") {
			return BounceClassificationHard
		}
		if strings.Contains(bounceType, "soft") || strings.Contains(subtype, "soft") {
			return BounceClassificationSoftCount
		}

	case EmailProviderKindSparkPost:
		switch subtype {
		case "10", "30", "90":
			return BounceClassificationHard
		case "1", "20", "21", "22", "23", "24", "25",
			"40", "50", "51", "52", "53", "54",
			"60", "70", "80", "100":
			return BounceClassificationSoftCount
		}

	case EmailProviderKindSendGrid:
		switch bounceType {
		case "bounce":
			return BounceClassificationHard
		case "blocked", "dropped":
			return BounceClassificationSoftCount
		}
		switch subtype {
		case "invalid address":
			return BounceClassificationHard
		case "technical", "content", "reputation",
			"frequency/volume", "mailbox unavailable", "unclassified":
			return BounceClassificationSoftCount
		}

	case EmailProviderKindSMTP:
		if bounceType == "hardbounce" {
			return BounceClassificationHard
		}
		if bounceType == "softbounce" {
			return BounceClassificationSoftCount
		}
		// Veridian fork (Lot 2 cold, 2026-06-15) — classification par code DSN.
		// Les NDR du relai Postfix cold outbound (parsés par pkg/veridian_ndr)
		// passent par processSMTPWebhook qui force BounceType="Bounce" : on ne
		// peut donc PAS s'appuyer sur le libellé hardbounce/softbounce. On lit
		// alors le code de statut enrichi RFC 3463 dans le subtype (BounceCategory)
		// puis dans le diagnostic : 5.x.x = permanent (Hard), 4.x.x = temporaire
		// (SoftCount). Indispensable pour qu'un hard bounce supprime le contact
		// IMMÉDIATEMENT (réputation cold #1), sans attendre le seuil soft.
		// Exchange Online (directory based edge blocking) refuse une adresse INEXISTANTE
		// par « 550 5.4.1 Recipient address rejected: Access denied » : malgre le 5.4.x
		// (routage, SoftCount), c'est une adresse morte (08 et 09/10/2026 : deux contacts
		// restes actifs et re-mailes). Hard, sans toucher aux autres 5.4.x (5.4.14 = boucle).
		if isRecipientRejected541(subtype, in.Diagnostic) {
			return BounceClassificationHard
		}
		// VER-220 : « Relay access denied » selon qui l'a émis (serveur du destinataire : adresse
		// morte ; notre relais : temporaire ; inconnu : le code DSN décide).
		if c := veridianClassifyRelayAccessDenied(subtype, in.Diagnostic); c != nil {
			return *c
		}
		// Refus de politique reconnu à son texte, sans code 5.7.x (fiche 124).
		if c := veridianClassifyPolicyText(subtype, in.Diagnostic); c != nil {
			return *c
		}
		// L'inverse : adresse inexistante écrite en toutes lettres sous un code 5.7.x (fiche 124).
		if c := veridianClassifyDeadAddressText(subtype, in.Diagnostic); c != nil {
			return *c
		}
		if c := classifyDSNCode(subtype); c != nil {
			return *c
		}
		if c := classifyDSNCode(in.Diagnostic); c != nil {
			return *c
		}
	}

	// Safe default — repeated occurrences can still escalate via the
	// threshold path, but a single ambiguous bounce never marks a list.
	return BounceClassificationSoftCount
}

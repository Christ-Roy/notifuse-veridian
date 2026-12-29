package domain

import (
	"regexp"
	"strings"
)

// Motif QUALIFIÉ d'un rebond (28/12/2026, fiche 124), lu dans la réponse du serveur. Il sert à deux choses :
//   - la liste commune des adresses mortes n'accepte que les deux premiers : une adresse y est fermée pour tous les espaces, elle ne
//     peut pas y entrer sur un doute ;
//   - le classement d'un rebond SMTP : un refus de politique écrit sans code 5.7.x (« 554 your IP address has a bad reputation »,
//     « 501 5.2.0 Mail rejected. SPF ») passait pour une adresse morte. 94 personnes écartées à tort, relevé du 28/12/2026.
//
// Tout ce qui n'est pas reconnu rend "" : « mailbox unavailable » seul, un code nu, une boîte pleine. L'appelant garde sa règle.

// VeridianBounceReason : motif reconnu.
type VeridianBounceReason string

const (
	VeridianBounceReasonUnknown   VeridianBounceReason = ""
	VeridianBounceReasonNoMailbox VeridianBounceReason = "boite_inexistante"
	VeridianBounceReasonNoDomain  VeridianBounceReason = "domaine_sans_boite"
	VeridianBounceReasonPolicy    VeridianBounceReason = "refus_politique"
)

var (
	// Le serveur dit que l'adresse n'existe pas. 5.1.1 et 5.1.10 ne disent rien d'autre (RFC 3463, Exchange Online).
	veridianNoMailboxCodeRe = regexp.MustCompile(`\b5\.1\.(?:1|10)\b`)
	veridianNoMailboxRe     = regexp.MustCompile(`(?i)user unknown|unknown user|no such (?:user|recipient|mailbox|address)|(?:user|recipient|address) (?:does not|doesn't) exist|no mailbox here by that name|mailbox (?:not found|does not exist|doesn't exist)|recipient(?: address)? not found|account (?:that you tried to reach )?does not exist`)
	// Le domaine n'a pas de boîtes là où son MX mène. « relay access denied » n'est pas ici : son origine décide.
	veridianNoDomainRe = regexp.MustCompile(`(?i)does not accept mail|\bnullmx\b|no such domain|domain (?:name )?not found|host or domain name not found|domain not in ovh system`)
	// Le serveur parle de NOUS (adresse d'envoi, réputation, authentification) ou du contenu, jamais de l'existence de l'adresse.
	veridianPolicyTextRe = regexp.MustCompile(`(?i)your ip address\b|\bbad reputation\b|sending ip\b|sender host blacklisted|black ?list|\bspamhaus\b|\bdnsbl\b|\bin an rbl\b|junkmail rejected|mail reject(?:ed|e)\.? .*\bspf\b|\bspf check failed|your access to (?:submit messages|this mail system)|message (?:rejected|refused) as spam|detected your message as spam|\bemetteur (?:invalide|block|bloqu)|\bsender (?:address )?(?:rejected|unknown|not found|does not exist|doesn't exist|verify failed|verification failed)`)
	// Peut changer : boîte fermée pour inactivité ou pleine, panne de DNS (SERVFAIL). Jamais une adresse morte.
	veridianMailboxClosedRe = regexp.MustCompile(`(?i)servfail|blocked due to inactivity|mailbox (?:is )?(?:disabled|inactive)|over ?quota|mailbox (?:is )?full`)
)

// VeridianBounceReasonOf lit le motif d'un rebond dans son code et son diagnostic. L'origine d'un « Relay access denied » est celle que
// l'appelant a annotée (VeridianAnnotateRelayOrigin) : sans origine externe connue, il ne qualifie rien.
func VeridianBounceReasonOf(code, diagnostic string) VeridianBounceReason {
	text := code + " " + diagnostic
	switch {
	case VeridianIsRelayAccessDenied(code, diagnostic):
		if VeridianRelayOriginOf(diagnostic) == VeridianRelayOriginExternal {
			return VeridianBounceReasonNoDomain
		}
		return VeridianBounceReasonUnknown
	case veridianMailboxClosedRe.MatchString(text):
		return VeridianBounceReasonUnknown
	case veridianPolicyTextRe.MatchString(text):
		// Avant « adresse inexistante » : un refus de réputation peut porter un code 5.1.1 par paresse du serveur.
		return VeridianBounceReasonPolicy
	case veridianNoDomainRe.MatchString(text):
		return VeridianBounceReasonNoDomain
	case veridianNoMailboxCodeRe.MatchString(text), veridianNoMailboxRe.MatchString(text), isRecipientRejected541(code, diagnostic):
		return VeridianBounceReasonNoMailbox
	}
	return VeridianBounceReasonUnknown
}

// veridianClassifyPolicyText : refus de politique reconnu à son texte, quand le code ne le dit pas. Un code 4.x.x reste temporaire.
func veridianClassifyPolicyText(subtype, diagnostic string) *BounceClassification {
	if strings.HasPrefix(strings.TrimSpace(subtype), "4.") || VeridianBounceReasonOf(subtype, diagnostic) != VeridianBounceReasonPolicy {
		return nil
	}
	c := BounceClassificationPolicyRefusal
	return &c
}

// veridianClassifyDeadAddressText : le serveur écrit que l'adresse n'existe pas, sous un code qui dit autre chose. Gmail pose « 5.7.0 » quand
// la réponse du serveur distant n'a pas de code à elle (29/12/2026 : « 550 no such address here » passait pour un refus de politique, et la
// personne restait envoyable). Les MOTS décident, pas un code cité au passage. Un code ou une réponse 4xx reste temporaire ; un refus qui parle de l'expéditeur est écarté
// avant (veridianPolicyTextRe), une boîte pleine ou fermée aussi.
func veridianClassifyDeadAddressText(subtype, diagnostic string) *BounceClassification {
	if strings.HasPrefix(strings.TrimSpace(subtype), "4.") || veridianTemporaryReplyRe.MatchString(diagnostic) ||
		!veridianNoMailboxRe.MatchString(diagnostic) || VeridianBounceReasonOf(subtype, diagnostic) != VeridianBounceReasonNoMailbox {
		return nil
	}
	c := BounceClassificationHard
	return &c
}

// Réponse SMTP temporaire en tête du diagnostic : « smtp; 450 4.1.1 … ».
var veridianTemporaryReplyRe = regexp.MustCompile(`^\s*(?:[\w-]+;\s*)?4\d\d\b`)

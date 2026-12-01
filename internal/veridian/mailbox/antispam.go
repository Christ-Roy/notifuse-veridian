package mailbox

import "strings"

// IsAntispamChallenge dit si un mail entrant est un challenge anti-spam automatique (01/12/2026) : Mailinblack demande
// à l'expéditeur de confirmer sa présence, Xefi (antispam) de même. Ce n'est pas une réponse humaine : le mail sort des
// priorités (kind reply_auto). Motifs, tous observés sur de vrais mails :
//   - expéditeur sous invitations.mailinblack.com (vrai challenge reçu le 01/12, objet « Re: Re: … ») ;
//   - Message-ID du moteur Mailinblack (mib-daemon-engine) ;
//   - objet « Vérification de l'expéditeur » ;
//   - Xefi : expéditeur xefi et mention antispam dans l'expéditeur ou l'objet (aucun exemplaire réel encore relevé).
// finalVerdict décide le kind après le rattachement : un challenge anti-spam est reply_auto, relié ou non (sans cela, un
// challenge sans In-Reply-To tombait en « other » et restait visible). Un rebond garde son verdict. Un mail non relié n'est
// jamais une réponse. Hors challenge, Classify décide.
func finalVerdict(verdict Verdict, p *Parsed, raw []byte, linked bool) Verdict {
	if verdict.DSN != nil {
		return verdict
	}
	if IsAntispamChallenge(p) {
		return Verdict{Kind: KindReplyAuto}
	}
	if !linked {
		return Verdict{Kind: KindOther}
	}
	return Classify(p, raw, true)
}

func IsAntispamChallenge(p *Parsed) bool {
	from := strings.ToLower(p.From)
	subj := strings.ToLower(p.Subject)
	switch {
	case from == "":
		return false
	case strings.HasSuffix(from, "@invitations.mailinblack.com"), strings.HasSuffix(from, ".mailinblack.com"):
		return true
	case strings.Contains(strings.ToLower(p.MessageID), "mib-daemon-engine"):
		return true
	case strings.Contains(subj, "vérification de l'expéditeur"), strings.Contains(subj, "verification de l'expediteur"):
		return true
	case strings.Contains(from, "xefi") && (strings.Contains(from, "antispam") || strings.Contains(subj, "antispam")):
		return true
	}
	return false
}

package domain

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"regexp"
	"strings"
)

// Classeur, seconde partie (02/01/2027, fiche 136). Une réponse humaine arrête les envois vers une personne : dans le doute, l'envoi
// continue, sauf si elle demande l'arrêt. Deux doutes se lèvent ici : l'absence écrite sans en-tête d'automate, et le courrier d'un
// contact connu qui ne répond pas à un de nos mails (lettre d'information, facture, notification).

var (
	// Demande d'arrêt : elle l'emporte sur tout signe d'automate. Formes adressées à nous seulement : notre pied de page cité (« se
	// désinscrire », « répondez stop ») ne compte pas.
	veridianArretRe = regexp.MustCompile(`(?im)^\s*["«]?\s*stop\s*(svp|merci|s'il vous pla[iî]t|aux? (mails?|e-?mails?|envois?))?[\s.!»"]*$|d[eé]sinscri(vez|re)[- ](moi|nous)|(me|nous) d[eé]sinscrire|retirez[- ](moi|nous|mon|notre)|(ne|n['’]) ?(me|nous|m['’])? ?([eé]crivez|contactez|envoyez|sollicitez|relancez)[- ]?(moi|nous)? plus|ne (souhaite|veux|d[eé]sire|souhaitons|voulons) plus (recevoir|[eê]tre)|unsubscribe me|remove me`)
	// Absence ou accusé automatique, dans les premières lignes écrites.
	veridianAbsenceRe = regexp.MustCompile(`(?i)(je suis|nous sommes|i am|i['’]m)\s+(actuellement\s+|currently\s+)?(absente?s?\b|en (cong[eé]s?|vacances|d[eé]placement)|hors du bureau|out of (the )?office|on (leave|vacation|holiday))|(ceci est|this is) (un|une|an) (message|r[eé]ponse|automated|automatic)[^.\n]{0,20}(automati|auto)|(message|r[eé]ponse|courriel|e-?mail) (automatique|g[eé]n[eé]r[eé]e? automatiquement)|nous avons bien re[cç]u votre (message|demande|mail|e-?mail|courriel)[^\n]{0,120}(r[eé]pondr|trait[eé]|d[eé]lai|reviend)|notre (cabinet|bureau|magasin|[eé]tablissement|soci[eé]t[eé]) (est|sera) ferm[eé]`)
	// Expéditeur de service : personne n'écrit depuis ces adresses.
	veridianServiceRe = regexp.MustCompile(`(?i)^(no-?reply|ne-?pas-?repondre|donotreply|notifications?|newsletters?|news|mailer|factur(e|es|ation)|billing|invoices?|compta(bilite)?-?auto|support-?auto)([+._-][^@]*)?@`)
	// Pièce comptable ou commande envoyée par un logiciel.
	veridianPieceRe    = regexp.MustCompile(`(?i)\b(factures?|invoices?|re[cç]u de paiement|receipt|bon de (commande|livraison)|confirmation de (commande|paiement|rendez-vous)|relev[eé] de compte|newsletter|lettre d['’]information)\b`)
	veridianReponseRe  = regexp.MustCompile(`(?i)^\s*(re|rép|rep|aw|sv|antw)\s*(\[\d+\])?\s*:`)
	veridianCitationRe = regexp.MustCompile(`(?im)^(\s*>|.{0,200}\b(a [eé]crit|wrote|schrieb)\s*:?\s*$|-{2,}\s*(message d['’ ]origine|original message|message transf)|_{10,}|\s*(de|from)\s*:\s.+@)`)
)

// veridianTexteEcrit rend ce que l'expéditeur a écrit, décodé, sans le mail qu'il cite. Best effort : un corps illisible rend "".
func veridianTexteEcrit(raw []byte) string {
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	t := veridianPartieTexte(m.Header.Get("Content-Type"), m.Header.Get("Content-Transfer-Encoding"), m.Body, 0)
	if i := veridianCitationRe.FindStringIndex(t); i != nil {
		t = t[:i[0]]
	}
	if len(t) > veridianReplyBodyScanBytes {
		t = t[:veridianReplyBodyScanBytes]
	}
	return t
}

func veridianPartieTexte(genre, codage string, r io.Reader, profondeur int) string {
	mt, params, err := mime.ParseMediaType(genre)
	if genre == "" || err != nil {
		mt = "text/plain"
	}
	if strings.HasPrefix(mt, "multipart/") && profondeur < 4 {
		mr := multipart.NewReader(r, params["boundary"])
		for {
			p, err := mr.NextRawPart()
			if err != nil {
				return ""
			}
			if t := veridianPartieTexte(p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), p, profondeur+1); t != "" {
				return t
			}
		}
	}
	if mt != "text/plain" {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(codage)) {
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, r)
	}
	b, _ := io.ReadAll(io.LimitReader(r, 64<<10)) // un corps tronqué garde son début
	if strings.Contains(strings.ToLower(params["charset"]), "8859") || strings.Contains(strings.ToLower(params["charset"]), "1252") {
		rs := make([]rune, len(b))
		for i, c := range b {
			rs[i] = rune(c)
		}
		return string(rs)
	}
	return string(b)
}

// VeridianClassifyReply classe un entrant rattaché. cite : il répond à un de nos mails (référence ou jeton), et n'est pas seulement écrit
// par quelqu'un que l'espace connaît. Une lettre d'information porte List-Unsubscribe, mais des réponses humaines aussi : cet en-tête ne
// compte que si le message ne cite pas le nôtre.
func VeridianClassifyReply(msg *VeridianIMAPMessage, cite bool) VeridianReplyType {
	t := VeridianClassifyReplyType(msg)
	if msg == nil || t == VeridianReplyTypeChallenge {
		return t
	}
	texte := veridianTexteEcrit(msg.RawBody)
	hdr := VeridianParseRawHeaders(msg.RawBody)
	auto := strings.ToLower(strings.TrimSpace(hdr.Get("Auto-Submitted")))
	arret := veridianArretRe.MatchString(texte)
	if arret && (auto == "" || auto == "no") && hdr.Get("List-Unsubscribe") == "" {
		return VeridianReplyTypeHuman
	}
	if t != VeridianReplyTypeHuman {
		return t
	}
	if !arret && veridianAbsenceRe.MatchString(texte) {
		return VeridianReplyTypeAuto
	}
	if cite {
		return t
	}
	if hdr.Get("List-Unsubscribe") != "" || hdr.Get("List-Id") != "" || hdr.Get("Feedback-ID") != "" ||
		veridianServiceRe.MatchString(VeridianNormalizeEmail(msg.From)) ||
		(veridianPieceRe.MatchString(msg.Subject) && !veridianReponseRe.MatchString(msg.Subject)) {
		return VeridianReplyTypeAuto
	}
	return t
}

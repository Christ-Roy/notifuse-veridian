package domain

// Veridian fork (cold outbound) — SUPPRESSION du lien/header unsubscribe en
// contexte tunnel cold.
//
// Décision Robert 2026-06-14 (ticket todo/2026-06-14-cold-no-unsubscribe.md) :
// le cold outreach Veridian assume AUCUN lien/header unsubscribe sur les envois
// cold (façon Lemlist/Instantly). Le cold B2B se présente comme du 1-to-1
// personnel ; un footer "se désabonner" + header RFC-8058 `List-Unsubscribe` =
// signal "mailing de masse" qui tue la délivrabilité et le côté personnel.
// Risque légal B2B assumé en connaissance de cause.
//
// Mécanique (sans patcher le compilateur upstream) : le broadcast ne remplit
// `EmailOptions.ListUnsubscribeURL` que si `data["oneclick_unsubscribe_url"]`
// est non-vide, et le header RFC-8058 n'est posé par les providers (SES/Mailgun/
// SparkPost) que si `ListUnsubscribeURL` est non-vide. Il suffit donc, EN
// CONTEXTE TUNNEL, de NE PAS propager cette URL → ni header, ni footer.
//
// NON-RÉGRESSION stricte : hors contexte tunnel, ce prédicat retourne false →
// les broadcasts marketing classiques GARDENT leur unsubscribe à l'identique.

// VeridianSuppressUnsubscribe indique s'il faut supprimer le lien/header
// unsubscribe pour cet envoi. Vrai UNIQUEMENT en contexte tunnel cold, détecté
// par le MÊME prédicat centralisé que la rotation des senders et le resolver
// pixel (VeridianIsColdContext) : un signal suffit — tag contact custom_string_5,
// OU config cold posée sur le broadcast (rates/caps/window/pixel dans metadata),
// OU config cold au niveau workspace (settings). Cohérence garantie avec le
// reste du tunnel : pixel, throttle et unsubscribe partagent la même définition
// de "contexte cold".
//
// workspace peut être nil (chemin sans fallback workspace) → la détection se
// fait alors sur le contact + le broadcast seuls, comme VeridianIsColdContext.
func VeridianSuppressUnsubscribe(contact *Contact, broadcast *Broadcast, workspace *Workspace) bool {
	return VeridianIsColdContext(contact, broadcast, workspace)
}

// VeridianAutomationListUnsubscribeURL décide de l'URL List-Unsubscribe posée sur
// un email de SÉQUENCE (automation). Même règle que les broadcasts (décision
// Robert 2026-06-14) : en contexte cold, ni header ni lien. Le chemin automation
// posait l'en-tête sans condition : Gmail rangeait les mails de prospection en
// Promotions (mesuré le 29/11/2026, workspace guilhemjacquet). Un envoi
// transactionnel garde le comportement upstream.
func VeridianAutomationListUnsubscribeURL(url string, transactional bool, contact *Contact, workspace *Workspace) string {
	if url == "" {
		return ""
	}
	if !transactional && VeridianSuppressUnsubscribe(contact, nil, workspace) {
		return ""
	}
	return url
}

// VeridianProviderIsCold : ce profil d'envoi est réglé pour la prospection (au moins
// un réglage cold posé : plafonds, débits, classes exclues, chauffe, fenêtre, pixel).
// Un tel profil émet des mails « boîte normale » : AUCUN en-tête de liste
// (List-Unsubscribe, List-Unsubscribe-Post), quel que soit le chemin d'appel
// (séquence, broadcast, envoi direct). Verrou de classe posé le 29/11/2026 après un
// envoi rangé en Promotions par Gmail (Robert : « on est une boîte mail normale »).
func VeridianProviderIsCold(p *EmailProvider) bool {
	if p == nil {
		return false
	}
	return len(p.VeridianProviderClassRates) > 0 ||
		len(p.VeridianProviderClassDailyCap) > 0 ||
		p.VeridianPerRecipientDailyCap > 0 ||
		p.VeridianPerSenderDailyCap > 0 ||
		p.VeridianProfileDailyCap > 0 ||
		len(p.VeridianOpenPixelByClass) > 0 ||
		len(p.VeridianExcludedProviderClasses) > 0 ||
		len(p.VeridianWarmupSchedule) > 0 ||
		(p.VeridianSendingWindow != nil && p.VeridianSendingWindow.IsValid())
}

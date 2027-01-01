// Package opposition reconnaît, dans une réponse humaine, la demande explicite de ne plus être contactée
// (« ne m'écrivez plus », « retirez-moi de vos listes », « désinscrivez-moi », « RGPD, supprimez mes données »,
// « stop ») et la pose comme opposition de tout l'espace. Fiche 131.
//
// Pourquoi des règles et pas le classifieur d'intérêt : le service veridian-classifieur a un contrat v1 à labels
// fixes (fiche 104), qu'on ne fait pas évoluer depuis Mail. Une opposition se détecte sur le texte, sans service
// externe ni coût.
//
// Précision d'abord : un cas douteux reste « pas_interesse » (le classifieur), jamais une opposition inventée.
// « Pas maintenant », « rappelez-moi », « pour le moment » ne comptent pas. « Désinscrivez-moi » compte ;
// « je me suis désinscrit de la newsletter de X » ne compte pas (ce n'est pas une demande adressée à nous).
//
// Le texte est coupé AVANT la citation du mail d'origine : notre pied de page cité (« se désinscrire ») ne
// compte jamais. Chaque phrase est testée seule, et la phrase exacte est rendue pour l'affichage.
package opposition

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Verdict : le résultat de la détection sur un corps de message.
type Verdict struct {
	Oppose bool   // vrai seulement si une règle de refus explicite s'applique
	Motif  string // identifiant de la règle qui a tranché ("" si aucune)
	Phrase string // la phrase exacte écrite par l'expéditeur (tronquée à 300 caractères)
}

// maxPhrase : longueur maximale de la phrase gardée (affichée à l'utilisateur, chiffrée en base).
const maxPhrase = 300

// Motifs : identifiants stables (ils sont stockés en base et affichés).
const (
	MotifNePlusEcrire   = "ne_plus_ecrire"
	MotifNePlusRecevoir = "ne_plus_recevoir"
	MotifRetrait        = "retrait"
	MotifDesinscription = "desinscription"
	MotifSuppression    = "suppression_donnees"
	MotifOpposition     = "opposition"
	MotifStopSeul       = "stop"
	MotifStopMails      = "stop_envois"
	MotifEnglish        = "english"
)

// accents : repliement des lettres françaises et des apostrophes, pour que les règles s'écrivent sans accent.
var accents = strings.NewReplacer(
	"é", "e", "è", "e", "ê", "e", "ë", "e", "à", "a", "â", "a", "ä", "a", "î", "i", "ï", "i",
	"ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u", "ç", "c", "œ", "oe", "æ", "ae",
	"’", " ", "'", " ",
)

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

// fold rend une phrase comparable : minuscules, sans accent, ponctuation réduite à des espaces.
func fold(s string) string {
	s = accents.Replace(strings.ToLower(s))
	s = nonAlnum.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// TexteEcrit : ce que la personne a écrit, sans le mail qu'elle cite. Un message fait seulement de citation rend le corps entier. Sert aussi à
// la date suggérée (fiche 132) : « Le 1 janv. 2027, X a écrit » y passait pour une seconde date et plus rien n'était proposé.
func TexteEcrit(body string) string {
	if t := senderText(body); strings.TrimSpace(t) != "" {
		return t
	}
	return body
}

// senderText rend ce que l'expéditeur a écrit : on s'arrête à la première citation (ligne « Le … a écrit : »,
// « On … wrote: », « Message d'origine », en-tête « De : / Envoyé : »), à la séparation de signature et aux lignes
// citées par « > ».
func senderText(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	var keep []string
	for i, raw := range lines {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, ">") {
			continue
		}
		if t == "--" || t == "-- " || (len(t) >= 5 && strings.Trim(t, "_") == "") {
			break
		}
		f := fold(t)
		if citationStart.MatchString(f) || citationSurDeuxLignes(f, lines, i+1) || (headerDe.MatchString(f) && suiteEntete(lines, i+1)) {
			break
		}
		keep = append(keep, raw)
	}
	return strings.Join(keep, "\n")
}

// citationSurDeuxLignes : « Le ven. 1 janv. 2027 à 10:00, X <x@y.fr> a » puis « écrit : ». Seulement si la première ligne porte un chiffre (la
// date) : une phrase de la personne qui commence par « Le » n'est pas coupée.
func citationSurDeuxLignes(f string, lines []string, next int) bool {
	if next >= len(lines) || !strings.ContainsAny(f, "0123456789") || !(strings.HasPrefix(f, "le ") || strings.HasPrefix(f, "on ")) {
		return false
	}
	return citationStart.MatchString(f + " " + fold(lines[next]))
}

var (
	citationStart = regexp.MustCompile(`^le .*\ba ecrit\b|^on .*\bwrote\b|original message|message d origine|message transfere|forwarded message`)
	headerDe      = regexp.MustCompile(`^(de|from) `)
	headerSuite   = regexp.MustCompile(`^(envoye|sent|date|objet|subject|to|a) `)
)

// suiteEntete : la ligne suivante non vide est un en-tête de transfert (Envoyé : / Objet : …).
func suiteEntete(lines []string, from int) bool {
	for _, l := range lines[from:] {
		t := fold(l)
		if t == "" {
			continue
		}
		return headerSuite.MatchString(t)
	}
	return false
}

// sentences découpe le texte de l'expéditeur en phrases (retours à la ligne, ponctuation forte).
var sentenceSplit = regexp.MustCompile(`[\n.!?;]+`)

func sentences(text string) []string {
	var out []string
	for _, s := range sentenceSplit.Split(text, -1) {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// rule : une forme de refus explicite. neg : la règle vaut refus seulement si elle n'est pas niée (« je ne
// souhaite pas me désinscrire »). Les règles sans neg s'écrivent avec leur négation déjà intégrée (« ne … pas »).
type rule struct {
	id  string
	re  *regexp.Regexp
	neg bool
	// needs : si non nil, la phrase doit aussi contenir ce second motif (RGPD + « mes données »).
	needs *regexp.Regexp
}

var rules = []rule{
	{id: MotifNePlusEcrire, re: regexp.MustCompile(`\bne (?:(?:plus|pas|jamais|me|m|nous) ){0,4}(?:ecrire|ecrivez|contacter|contactez|envoyer|envoyez|relancer|relancez|solliciter|sollicitez|recontacter|recontactez|adresser|adressez|importuner|importunez|harceler|harcelez)\b`)},
	{id: MotifNePlusRecevoir, re: regexp.MustCompile(`\bne (?:souhaite|souhaitons|veux|voulons|desire|desirons|voudrais) (?:plus |pas )?(?:recevoir|etre (?:contacte|relance|sollicite|ecrit|demarche|importune))\b|\bne plus (?:recevoir|etre (?:contacte|relance|sollicite|ecrit|demarche))\b`)},
	{id: MotifRetrait, neg: true, re: regexp.MustCompile(`\bretirez moi (?:de|des|du|dans|vos|votre|toutes?)\b|\bme retirer (?:de|des|du|vos|votre|toutes?)\b|\bretirez (?:mon|ma|mes|cette|cet|notre|votre) (?:adresse|email|mail|nom|coordonnees|fiche|contact|donnees)\b|\bretirer (?:mon|ma|mes) (?:adresse|email|mail|nom|coordonnees|fiche|contact|donnees)\b`)},
	{id: MotifDesinscription, neg: true, re: regexp.MustCompile(`\bdesinscri(?:vez|ver|re|rez|s|ption|ptions)? moi\b|\bme desinscri(?:re|rez|s|vez|ver)\b|\bma desinscription\b|\bdemande de desinscription\b|\bdesinscription (?:immediate|definitive|totale|de mes|de ma|de vos|de toutes)\b|\bdesinscrivez nous\b`)},
	{id: MotifSuppression, neg: true, re: regexp.MustCompile(`\bsupprimez moi\b|\beffacez moi\b|\b(?:supprimez|effacez|supprimer) (?:mes|toutes mes|mon|ma|cette|cet) (?:donnees|adresse|email|mail|fiche|coordonnees|compte|nom|contact|informations|dossier)\b`)},
	{id: MotifOpposition, re: regexp.MustCompile(`\bje m oppose\b|\bopposition a (?:la |toute |toutes |a toute |a toutes )?(?:prospection|sollicitation|communication|envois?|contacts?|messages?|mails?|emails?|relances?)\b|\bdroit d opposition\b`)},
	{id: MotifSuppression, re: regexp.MustCompile(`\b(?:rgpd|gdpr)\b`), needs: regexp.MustCompile(`\b(?:mes|mon|ma) (?:donnees|data|informations|coordonnees|fiche)\b|\bdroit a l (?:effacement|oubli)\b|\b(?:supprim|effac)\w*\b`)},
	{id: MotifNePlusEcrire, re: regexp.MustCompile(`\bpas de (?:relances?|sollicitations?)\b|\bplus de (?:relances?|sollicitations?|mails?|emails?|messages?|envois?)\b`)},
	{id: MotifStopMails, re: regexp.MustCompile(`\bstop (?:aux |les |vos |tes |ces )?(?:mails?|emails?|messages?|relances?|sollicitations?|envois?|contacts?|spams?|communications?)\b|\barretez (?:de |d )?(?:me |m |nous )?(?:ecrire|contacter|envoyer|relancer|solliciter)\b`)},
	{id: MotifEnglish, re: regexp.MustCompile(`^(?:please )?(?:unsubscribe|remove me|take me off)(?: me)?(?: (?:from|off) (?:your|the|this) (?:list|mailing list|mailing|emails?|newsletter))?(?: please| now| thanks)?$|\bunsubscribe me\b|\bremove me (?:from|off) (?:your|the|this) (?:list|mailing list|mailing|emails?)\b|\btake me off (?:your|the|this) (?:list|mailing list|mailing)\b|\bopt out\b|\b(?:stop|cease) (?:emailing|writing|contacting|sending|messaging|mailing|spamming|the emails|the messages|the mails|your emails)\b|\bdo not (?:contact|email|write|send|message|mail)\b|\bdon t (?:contact|email|write|send|message|mail)\b|\bplease (?:delete|erase|remove|forget) my\b|\b(?:delete|erase|remove) my (?:data|details|information|personal data|email address)\b`)},
}

// stopSeul : la phrase « stop » à elle seule (une réponse de ce seul mot est un refus).
var stopSeul = regexp.MustCompile(`^(stop|stop svp|stop merci|stoppez|arretez|arretez svp|merci de stopper|unsubscribe)$`)

// doute : une phrase qui remet à plus tard ou à un autre moment n'est pas une opposition. Elle reste pas_interesse.
var doute = regexp.MustCompile(`\b(?:pour le moment|pour l instant|pas maintenant|plus tard|la prochaine fois|l an prochain|cette annee|dans (?:un|quelques|\d+) (?:mois|semaines?|ans?|trimestres?)|rappelez|reprendre contact|revenez|revenir vers)\b`)

// niee : la règle est niée juste avant (« je ne souhaite pas », « sans »), ou juste après (« je ne me désinscris pas »).
var (
	niegAvant = regexp.MustCompile(`\b(?:pas|jamais|aucun|aucune|sans|non)\b(?: \S+){0,2} ?$`)
	niegApres = regexp.MustCompile(`^ ?(?:pas|jamais)\b`)
)

// matchPhrase rend l'identifiant de la règle qui s'applique à la phrase, "" sinon.
func matchPhrase(phrase string) string {
	n := fold(phrase)
	if n == "" {
		return ""
	}
	if stopSeul.MatchString(n) {
		return MotifStopSeul
	}
	if doute.MatchString(n) {
		return ""
	}
	for _, r := range rules {
		loc := r.re.FindStringIndex(n)
		if loc == nil {
			continue
		}
		if r.needs != nil && !r.needs.MatchString(n) {
			continue
		}
		if r.neg && (niegAvant.MatchString(n[:loc[0]]) || niegApres.MatchString(n[loc[1]:])) {
			continue
		}
		return r.id
	}
	return ""
}

// Detect dit si le corps d'une réponse humaine contient une opposition, et laquelle.
func Detect(body string) Verdict {
	for _, s := range sentences(senderText(body)) {
		if motif := matchPhrase(s); motif != "" {
			return Verdict{Oppose: true, Motif: motif, Phrase: clip(s, maxPhrase)}
		}
	}
	return Verdict{}
}

// clip tronque à n caractères (en runes), sans couper un caractère UTF-8.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

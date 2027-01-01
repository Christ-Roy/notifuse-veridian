// Package recontact porte « Recontacter à partir du… » (fiche 132, V112) : la date à laquelle une personne qui a
// répondu « plus tard » peut être recontactée. Jamais levé tout seul, aucun envoi automatique.
//
// Ce fichier : la date suggérée par la réponse. Règles simples, relatives à la date de la réponse. Une date douteuse
// (plusieurs dates, saison vague, « plus tard » sans repère) ne préremplit RIEN : la personne pose la date à la main.
package recontact

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var accents = strings.NewReplacer("é", "e", "è", "e", "ê", "e", "ë", "e", "à", "a", "â", "a", "ä", "a", "î", "i", "ï", "i",
	"ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u", "ç", "c", "œ", "oe", "’", " ", "'", " ", "-", " ")

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

func fold(s string) string {
	return strings.TrimSpace(nonAlnum.ReplaceAllString(accents.Replace(strings.ToLower(s)), " "))
}

// mois : noms français (sans accent), dans l'ordre : index 1 = janvier.
var mois = map[string]time.Month{
	"janvier": time.January, "fevrier": time.February, "mars": time.March, "avril": time.April, "mai": time.May,
	"juin": time.June, "juillet": time.July, "aout": time.August, "septembre": time.September,
	"octobre": time.October, "novembre": time.November, "decembre": time.December,
}

// nombres : quantités écrites en lettres ou en chiffres, pour « dans deux mois ».
var nombres = map[string]int{
	"un": 1, "une": 1, "deux": 2, "trois": 3, "quatre": 4, "cinq": 5, "six": 6, "sept": 7, "huit": 8, "neuf": 9,
	"dix": 10, "onze": 11, "douze": 12,
}

var (
	reMois       = regexp.MustCompile(`\ben (janvier|fevrier|mars|avril|mai|juin|juillet|aout|septembre|octobre|novembre|decembre)\b`)
	reDans       = regexp.MustCompile(`\bdans (\d+|un|une|deux|trois|quatre|cinq|six|sept|huit|neuf|dix|onze|douze) (jours?|semaines?|mois|ans?|annees?)\b`)
	reMoisProch  = regexp.MustCompile(`\ble mois prochain\b`)
	reAnProch    = regexp.MustCompile(`\b(l an prochain|l annee prochaine)\b`)
	reRentree    = regexp.MustCompile(`\ba la rentree\b`)
	reDateDouble = regexp.MustCompile(`\b(le \d{1,2}|\d{1,2}/\d{1,2}|\d{1,2} (janvier|fevrier|mars|avril|mai|juin|juillet|aout|septembre|octobre|novembre|decembre))\b`)
)

// SuggererDate rend la date de recontact suggérée par la réponse, reçue le jour `recu`. ok=false : rien à préremplir.
func SuggererDate(texte string, recu time.Time) (time.Time, bool) {
	f := fold(texte)
	var trouvees []time.Time
	// Chaque occurrence compte : deux mois ou deux durées dans la même réponse, c'est un doute.
	for _, m := range reMois.FindAllStringSubmatch(f, -1) {
		if d := moisProchain(mois[m[1]], recu); !d.IsZero() {
			trouvees = append(trouvees, d)
		} else {
			return time.Time{}, false
		}
	}
	for _, m := range reDans.FindAllStringSubmatch(f, -1) {
		n := nombreDe(m[1])
		if n <= 0 {
			return time.Time{}, false
		}
		trouvees = append(trouvees, ajouter(recu, m[2], n))
	}
	if reMoisProch.MatchString(f) {
		y, mo, _ := recu.Date()
		trouvees = append(trouvees, time.Date(y, mo+1, 1, 0, 0, 0, 0, time.UTC))
	}
	if reAnProch.MatchString(f) {
		trouvees = append(trouvees, time.Date(recu.Year()+1, time.January, 1, 0, 0, 0, 0, time.UTC))
	}
	if reRentree.MatchString(f) {
		// La rentrée : 1er septembre. Si la réponse est déjà en septembre, « à la rentrée » est ambigu : rien.
		if recu.Month() == time.September {
			return time.Time{}, false
		}
		annee := recu.Year()
		if recu.Month() > time.August {
			annee++
		}
		trouvees = append(trouvees, time.Date(annee, time.September, 1, 0, 0, 0, 0, time.UTC))
	}
	// Une seule date, et pas de date écrite en toutes lettres en plus : sinon le doute l'emporte.
	if len(trouvees) != 1 || reDateDouble.MatchString(f) {
		return time.Time{}, false
	}
	return trouvees[0], true
}

// moisProchain : le 1er du mois nommé, à venir. Le mois en cours est ambigu (cette année ou l'an prochain) : rien.
func moisProchain(m time.Month, recu time.Time) time.Time {
	if m == recu.Month() {
		return time.Time{}
	}
	annee := recu.Year()
	if m < recu.Month() {
		annee++
	}
	return time.Date(annee, m, 1, 0, 0, 0, 0, time.UTC)
}

func nombreDe(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return nombres[s]
}

// ajouter : recu + n unités. Le jour reste le même (pas de débordement ambigu : un mois de plus reste au jour de la réponse).
func ajouter(recu time.Time, unite string, n int) time.Time {
	base := time.Date(recu.Year(), recu.Month(), recu.Day(), 0, 0, 0, 0, time.UTC)
	switch {
	case strings.HasPrefix(unite, "jour"):
		return base.AddDate(0, 0, n)
	case strings.HasPrefix(unite, "semaine"):
		return base.AddDate(0, 0, 7*n)
	case strings.HasPrefix(unite, "mois"):
		return base.AddDate(0, n, 0)
	default: // an, annee
		return base.AddDate(n, 0, 0)
	}
}

package seqcap

import (
	"strings"

	"github.com/Notifuse/notifuse/internal/veridian/reservoir"
)

// Réponse intéressée, ramenée à la fiche CONTACTÉE : la personne peut répondre depuis une autre adresse.
type interessee struct {
	Adresse string
	// Reperes : ce qui peut porter le SIREN de la fiche, dans l'ordre (champs siren et siret, puis external_id).
	Reperes []string
}

// compterEntreprises : combien d'entreprises différentes (décision du 02/01/2027 : l'offre se propose après trois ENTREPRISES intéressées, pas
// trois collègues). Le SIREN de la fiche décide ; sans SIREN, le domaine de l'adresse, rattaché à l'entreprise qui le porte déjà ici ; sur une
// messagerie partagée (gmail.com…), chaque adresse compte pour elle-même.
func compterEntreprises(rs []interessee) int {
	siren, domaine := make([]string, len(rs)), make([]string, len(rs))
	duDomaine := map[string]string{}
	for i, r := range rs {
		for _, v := range r.Reperes {
			if siren[i] = reservoir.NormalizeSiren(v); siren[i] != "" {
				break
			}
		}
		_, hote, _ := strings.Cut(r.Adresse, "@")
		if d := reservoir.NormalizeDomain(hote); d != "" && !reservoir.SharedDomain(d) {
			domaine[i] = d
			if s := siren[i]; s != "" && (duDomaine[d] == "" || s < duDomaine[d]) {
				duDomaine[d] = s
			}
		}
	}
	vues := map[string]bool{}
	for i, r := range rs {
		switch {
		case siren[i] != "":
			vues["s:"+siren[i]] = true
		case duDomaine[domaine[i]] != "":
			vues["s:"+duDomaine[domaine[i]]] = true
		case domaine[i] != "":
			vues["d:"+domaine[i]] = true
		default:
			vues["a:"+strings.ToLower(strings.TrimSpace(r.Adresse))] = true
		}
	}
	return len(vues)
}

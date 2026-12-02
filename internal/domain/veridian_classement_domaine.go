package domain

import (
	"context"
	"strings"
)

// Veridian — classement du fournisseur destinataire, UNE fonction pour tous les chemins d'écriture (02/12/2026, fiche 106).
//
// Les deux sources de vérité restent celles du worker : la table de suffixes (veridianProviderDomainTable) et la
// résolution MX (VeridianMXClassifier). Ce fichier ne calcule rien de nouveau ; il expose ce que la base a besoin
// de connaître pour classer à l'écriture (table SQL générée par internal/veridian/classement, pas recopiée à la main).

// VeridianDomainesClassesCertains : les domaines dont la classe est certaine, sans la classe historique freemail_fr
// (résidu à affiner par MX) ni corporate (qui ne dit rien). Même périmètre que l'invariant « classes » du réconciliateur.
func VeridianDomainesClassesCertains() map[string]string {
	out := make(map[string]string, len(veridianProviderDomainTable))
	for d, c := range veridianProviderDomainTable {
		if c == ProviderClassCorporate || c == ProviderClassFreemailFR {
			continue
		}
		out[d] = c
	}
	return out
}

// ResolveDomainClass classe un domaine normalisé : suffixe connu (zéro I/O), sinon MX réel. definitive=false seulement
// sur un échec DNS transitoire : l'appelant ne doit alors rien écrire et réessayer plus tard.
func (c *VeridianMXClassifier) ResolveDomainClass(ctx context.Context, d string) (class string, definitive bool) {
	d = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d)), ".")
	if d == "" {
		return ProviderClassCorporateSelfhost, true
	}
	if class, ok := classifyBySuffix(d); ok {
		return class, true
	}
	class, transient := c.resolveMXDetailed(ctx, d)
	return class, !transient
}

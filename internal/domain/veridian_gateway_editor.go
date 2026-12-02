package domain

import (
	"context"
	"strings"
	"time"
)

// Veridian — ÉDITEUR d'une passerelle anti-spam (02/12/2026, Robert : « des séries MailInBlack ×4, Vade ×3 »).
//
// La classe security_gateway regroupe Mailinblack, Vade/Hornetsecurity, Proofpoint, Mimecast, Xefi, Trend Micro…
// Une seule classe = un seul rythme et aucune alternance possible. On NE scinde PAS la classe (rendre une classe
// par éditeur multiplierait le débit et le plafond de la famille : chaque éditeur aurait son seau et son compteur).
// L'éditeur est une étiquette SÉPARÉE, lue au MX, qui sert uniquement au tourniquet de sélection : la famille garde
// un débit et un plafond communs, et chaque éditeur voit moins d'envois parce que la file alterne.
//
// L'éditeur se DÉDUIT du suffixe de MX matché dans veridianMXPatternTable (donnée déjà versionnée, pas de liste
// dupliquée) : on retire le TLD (et le second niveau générique co/com/net/org) et on garde le libellé suivant.
//   .mailinblack.com → mailinblack · .hornetsecurity.com → hornetsecurity · .vadesecure.com → vadesecure
//   .antispam.xefi.fr → xefi · .mimecast.co.za → mimecast · .pphosted.com → pphosted

// veridianEditorFromSuffix : libellé de l'éditeur porté par un suffixe de MX. PUR.
func veridianEditorFromSuffix(suffix string) string {
	labels := strings.Split(strings.Trim(strings.ToLower(suffix), "."), ".")
	if len(labels) < 2 {
		return ""
	}
	labels = labels[:len(labels)-1] // retire le TLD
	for len(labels) > 1 && isGenericSecondLevel(labels[len(labels)-1]) {
		labels = labels[:len(labels)-1]
	}
	return labels[len(labels)-1]
}

func isGenericSecondLevel(l string) bool {
	switch l {
	case "co", "com", "net", "org", "gov", "ac", "edu":
		return true
	}
	return false
}

// veridianGatewayEditorOfHosts : éditeur du premier MX qui matche une ligne security_gateway de la table. PUR.
func veridianGatewayEditorOfHosts(hosts []string) string {
	for _, h := range hosts {
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
		if host == "" {
			continue
		}
		for _, entry := range veridianMXPatternTable {
			if entry.class != ProviderClassSecurityGateway {
				continue
			}
			if strings.HasSuffix(host, entry.suffix) || host == strings.TrimPrefix(entry.suffix, ".") {
				return veridianEditorFromSuffix(entry.suffix)
			}
		}
	}
	return ""
}

type veridianEditorEntry struct {
	editor    string
	expiresAt time.Time
}

// ClassifyEmailEditor rend la classe ET l'éditeur (vide hors passerelle) d'une adresse. La classe est celle de
// ClassifyEmail, inchangée : seul l'éditeur est ajouté.
func (c *VeridianMXClassifier) ClassifyEmailEditor(ctx context.Context, email string) (string, string) {
	domain := veridianDomainFromEmail(email)
	if domain == "" {
		return ProviderClassCorporateSelfhost, ""
	}
	class := c.ClassifyDomain(ctx, domain)
	if class != ProviderClassSecurityGateway {
		return class, ""
	}
	return class, c.gatewayEditor(ctx, domain)
}

// gatewayEditor : éditeur d'un domaine passerelle, mis en cache (même TTL que la classe). Une lecture MX de plus,
// une fois par domaine et par TTL ; un échec laisse l'éditeur vide (le tourniquet retombe sur la classe).
func (c *VeridianMXClassifier) gatewayEditor(ctx context.Context, domain string) string {
	c.mu.RLock()
	entry, ok := c.editors[domain]
	c.mu.RUnlock()
	if ok && c.now().Before(entry.expiresAt) {
		return entry.editor
	}
	editor := ""
	lookupCtx, cancel := context.WithTimeout(ctx, veridianMXLookupTimeout)
	hosts, err := c.resolver.LookupMXHosts(lookupCtx, domain)
	cancel()
	if err == nil {
		editor = veridianGatewayEditorOfHosts(hosts)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.editors == nil {
		c.editors = make(map[string]veridianEditorEntry)
	}
	c.editors[domain] = veridianEditorEntry{editor: editor, expiresAt: c.now().Add(c.ttl)}
	return editor
}

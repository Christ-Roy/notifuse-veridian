package refussociete_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/refussociete"
)

var verifiee = time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

func espaceAvec(adresses ...string) *domain.Workspace {
	w := &domain.Workspace{ID: "ws"}
	for _, a := range adresses {
		w.Integrations = append(w.Integrations, domain.Integration{ID: a, Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, VeridianTransportVerifiedAt: &verifiee,
				SMTP: &domain.SMTPSettings{Host: "smtp.office365.com", Username: a}, Senders: []domain.EmailSender{{Email: a}}}})
	}
	return w
}

func prouvees(adresses ...string) (out []refussociete.Personne) {
	for _, a := range adresses {
		out = append(out, refussociete.Personne{Email: a, Prouvee: true})
	}
	return out
}

// À quoi une société se reconnaît, et surtout à quoi elle ne se reconnaît pas : deux inconnus sur la même messagerie ne sont pas une société, et nos
// propres comptes, membres de tous les espaces, n'en relient aucun.
func TestCles(t *testing.T) {
	maison := []string{"Racine@maison.example", ""}
	commune := func(a, b []string) int {
		n := 0
		for _, x := range a {
			for _, y := range b {
				if x == y {
					n++
				}
			}
		}
		return n
	}
	avant := refussociete.Cles(espaceAvec("contact@societe.example"), prouvees("Paul@Societe.example", "racine@maison.example", "r@veridian.site"), maison)
	require.Len(t, avant, 3, "deux adresses et un domaine ; ni la maison, ni nous")
	require.Equal(t, 1, commune(avant, refussociete.Cles(nil, prouvees("anne@societe.example"), maison)), "une autre personne du même domaine")
	require.Equal(t, 1, commune(avant, refussociete.Cles(espaceAvec("ventes@societe.example"), prouvees("x@free.fr"), maison)), "revenue par sa boîte d'envoi")
	require.Zero(t, commune(avant, refussociete.Cles(nil, prouvees("paul@autre.example"), maison)))

	saisie := refussociete.Cles(nil, []refussociete.Personne{{Email: "paul@societe.example"}}, maison)
	require.Len(t, saisie, 1, "adresse non attestée : elle seule, jamais son domaine")
	require.Equal(t, 1, commune(avant, saisie), "la même personne est reconnue")
	require.Zero(t, commune(avant, refussociete.Cles(nil, []refussociete.Personne{{Email: "anne@societe.example"}}, maison)), "une collègue mal saisie ne désigne pas la société")

	gmail := refussociete.Cles(nil, prouvees("a@gmail.com"), maison)
	require.Len(t, gmail, 1, "messagerie grand public : l'adresse seule")
	require.Zero(t, commune(gmail, refussociete.Cles(nil, prouvees("b@gmail.com"), maison)))
	require.Empty(t, refussociete.Cles(espaceAvec("bot@agence-veridian.fr", "x@test.veridian.site"), prouvees("racine@maison.example", "sans-arobase", "@x", "y@"), maison))
}

// Un expéditeur seulement déclaré ne désigne personne : ni l'adresse, ni le domaine d'une autre société.
func TestCles_UneBoiteSeDeclareMaisNeSeCroitPas(t *testing.T) {
	require.Len(t, refussociete.Cles(espaceAvec("contact@societe.example"), nil, nil), 2, "témoin : authentifiée, elle compte")
	for nom, change := range map[string]func(*domain.EmailProvider){
		"jamais vérifiée":             func(p *domain.EmailProvider) { p.VeridianTransportVerifiedAt = nil },
		"son propre serveur":          func(p *domain.EmailProvider) { p.SMTP.Host = "smtp.attaquant.example" },
		"un nom qui ressemble":        func(p *domain.EmailProvider) { p.SMTP.Host = "smtp.office365.com.attaquant.example" },
		"un hébergeur ordinaire":      func(p *domain.EmailProvider) { p.SMTP.Host = "ssl0.ovh.net" },
		"un autre compte authentifié": func(p *domain.EmailProvider) { p.SMTP.Username = "moi@attaquant.example" },
		"sans serveur":                func(p *domain.EmailProvider) { p.SMTP = nil },
		"un envoi qui n'est pas SMTP": func(p *domain.EmailProvider) { p.Kind = domain.EmailProviderKindSES },
	} {
		w := espaceAvec("contact@societe.example")
		change(&w.Integrations[0].EmailProvider)
		require.Empty(t, refussociete.Cles(w, nil, nil), nom)
	}
}

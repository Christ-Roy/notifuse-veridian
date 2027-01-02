package refussociete_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/refussociete"
)

func espaceAvec(adresses ...string) *domain.Workspace {
	w := &domain.Workspace{ID: "ws"}
	for _, a := range adresses {
		w.Integrations = append(w.Integrations, domain.Integration{ID: a, Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{Senders: []domain.EmailSender{{Email: a}}}})
	}
	return w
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
	avant := refussociete.Cles(espaceAvec("contact@societe.example"), []string{"Paul@Societe.example", "racine@maison.example", "r@veridian.site"}, maison)
	require.Len(t, avant, 3, "deux adresses et un domaine ; ni la maison, ni nous")
	require.Equal(t, 1, commune(avant, refussociete.Cles(nil, []string{"anne@societe.example"}, maison)), "une autre personne du même domaine")
	require.Equal(t, 1, commune(avant, refussociete.Cles(espaceAvec("ventes@societe.example"), []string{"x@free.fr"}, maison)), "revenue par sa boîte d'envoi")
	require.Zero(t, commune(avant, refussociete.Cles(nil, []string{"paul@autre.example"}, maison)))

	gmail := refussociete.Cles(nil, []string{"a@gmail.com"}, maison)
	require.Len(t, gmail, 1, "messagerie grand public : l'adresse seule")
	require.Zero(t, commune(gmail, refussociete.Cles(nil, []string{"b@gmail.com"}, maison)))
	require.Empty(t, refussociete.Cles(espaceAvec("bot@agence-veridian.fr", "x@test.veridian.site"), []string{"racine@maison.example", "sans-arobase", "@x", "y@"}, maison))
}

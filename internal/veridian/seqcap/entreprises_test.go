package seqcap

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCompterEntreprises(t *testing.T) {
	r := func(adresse string, reperes ...string) interessee {
		return interessee{Adresse: adresse, Reperes: reperes}
	}
	for nom, c := range map[string]struct {
		rs   []interessee
		veut int
	}{
		"aucune":                                  {nil, 0},
		"trois messages de la même personne":      {[]interessee{r("a@x.fr"), r("A@x.fr"), r("a@x.fr")}, 1},
		"trois collègues":                         {[]interessee{r("a@x.fr"), r("b@x.fr"), r("c@mail.x.fr")}, 1},
		"trois entreprises par le domaine":        {[]interessee{r("a@x.fr"), r("a@y.fr"), r("a@z.fr")}, 3},
		"même domaine, trois SIREN":               {[]interessee{r("a@x.fr", "111111111"), r("b@x.fr", "222222222"), r("c@x.fr", "333333333")}, 3},
		"deux domaines, un SIREN":                 {[]interessee{r("a@x.fr", "111111111"), r("b@y.fr", "", "111 111 111")}, 1},
		"SIRET et SIREN de la même":               {[]interessee{r("a@x.fr", "11111111100012"), r("b@y.fr", "111111111")}, 1},
		"collègue sans SIREN":                     {[]interessee{r("a@x.fr", "111111111"), r("b@x.fr")}, 1},
		"messagerie partagée : chacun pour soi":   {[]interessee{r("a@gmail.com"), r("b@gmail.com"), r("b@gmail.com"), r("c@orange.fr")}, 3},
		"messagerie partagée, même SIREN":         {[]interessee{r("a@gmail.com", "111111111"), r("b@orange.fr", "111111111")}, 1},
		"repère qui n'est pas un SIREN":           {[]interessee{r("a@x.fr", "x.fr", "000000000", "42"), r("b@x.fr")}, 1},
		"adresse illisible : comptée, pas perdue": {[]interessee{r("sans-arobase"), r("a@x.fr")}, 2},
	} {
		assert.Equal(t, c.veut, compterEntreprises(c.rs), nom)
	}
}

package domain

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Fiche 106 : la table SQL du trigger de classement est générée depuis VeridianDomainesClassesCertains.
// Si ce périmètre dérive (une classe « corporate » ou « freemail_fr » qui s'y glisse, une classe inventée),
// le trigger poserait en base une classe fausse sur chaque contact écrit.
func TestVeridianDomainesClassesCertains_Perimetre(t *testing.T) {
	certains := VeridianDomainesClassesCertains()
	require.NotEmpty(t, certains)

	exclus := 0
	for d, c := range veridianProviderDomainTable {
		if c == ProviderClassCorporate || c == ProviderClassFreemailFR {
			exclus++
			_, present := certains[d]
			assert.False(t, present, "%s (%s) ne doit pas être classé à l'écriture", d, c)
		}
	}
	assert.Len(t, certains, len(veridianProviderDomainTable)-exclus, "aucun domaine certain ne doit manquer")

	for d, c := range certains {
		assert.Equal(t, veridianProviderDomainTable[d], c, "%s : la classe doit être celle de la table du worker", d)
		assert.NotEqual(t, ProviderClassCorporate, c, d)
		assert.NotEqual(t, ProviderClassFreemailFR, c, d)
	}

	// Les cas que Robert a vus sur la page Écarts (44 contacts gmail « sans classe »).
	assert.Equal(t, ProviderClassGoogle, certains["gmail.com"])
	assert.Equal(t, ProviderClassOrange, certains["orange.fr"])
	assert.Equal(t, ProviderClassFree, certains["free.fr"])

	// La carte rendue est une copie : la modifier ne touche pas la table du worker.
	certains["gmail.com"] = "pollue"
	assert.Equal(t, ProviderClassGoogle, VeridianDomainesClassesCertains()["gmail.com"])
}

func TestResolveDomainClass(t *testing.T) {
	ctx := context.Background()

	t.Run("domaine vide : auto-hébergé, définitif, aucun lookup", func(t *testing.T) {
		res := &fakeMXResolver{}
		class, definitive := NewVeridianMXClassifier(res).ResolveDomainClass(ctx, "  ")
		assert.Equal(t, ProviderClassCorporateSelfhost, class)
		assert.True(t, definitive)
		assert.Equal(t, int32(0), res.callCount())
	})

	t.Run("suffixe connu, casse et point final normalisés, aucun lookup", func(t *testing.T) {
		res := &fakeMXResolver{}
		class, definitive := NewVeridianMXClassifier(res).ResolveDomainClass(ctx, " Gmail.COM. ")
		assert.Equal(t, ProviderClassGoogle, class)
		assert.True(t, definitive)
		assert.Equal(t, int32(0), res.callCount(), "un domaine connu ne doit jamais partir en DNS")
	})

	t.Run("domaine d'entreprise classé par son MX réel", func(t *testing.T) {
		res := &fakeMXResolver{byDomain: map[string][]string{
			"cabinet-dupont.fr": {"cabinet-dupont-fr.mail.protection.outlook.com"},
		}}
		class, definitive := NewVeridianMXClassifier(res).ResolveDomainClass(ctx, "cabinet-dupont.fr")
		assert.Equal(t, ProviderClassMicrosoft, class)
		assert.True(t, definitive)
		assert.Equal(t, int32(1), res.callCount())
	})

	t.Run("NXDOMAIN : définitif, on peut écrire auto-hébergé", func(t *testing.T) {
		res := &fakeMXResolver{err: &net.DNSError{Err: "no such host", Name: "mort.tld", IsNotFound: true}}
		class, definitive := NewVeridianMXClassifier(res).ResolveDomainClass(ctx, "mort.tld")
		assert.Equal(t, ProviderClassCorporateSelfhost, class)
		assert.True(t, definitive)
	})

	t.Run("panne DNS transitoire : NON définitif, l'appelant ne doit rien écrire", func(t *testing.T) {
		res := &fakeMXResolver{err: errors.New("i/o timeout")}
		_, definitive := NewVeridianMXClassifier(res).ResolveDomainClass(ctx, "pme-inconnue.fr")
		assert.False(t, definitive, "une panne DNS ne doit pas figer une classe fausse en base")
	})
}

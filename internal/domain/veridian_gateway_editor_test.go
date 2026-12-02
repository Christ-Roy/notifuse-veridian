package domain

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestVeridianEditorFromSuffix(t *testing.T) {
	cases := map[string]string{
		".mailinblack.com":    "mailinblack",
		".hornetsecurity.com": "hornetsecurity",
		".vadesecure.com":     "vadesecure",
		".antispam.xefi.fr":   "xefi",
		".mimecast.co.za":     "mimecast",
		".pphosted.com":       "pphosted",
		".securemail.pro":     "securemail",
	}
	for suffix, want := range cases {
		assert.Equal(t, want, veridianEditorFromSuffix(suffix), suffix)
	}
	assert.Equal(t, "", veridianEditorFromSuffix("tld"))
}

func TestVeridianGatewayEditorOfHosts(t *testing.T) {
	assert.Equal(t, "mailinblack", veridianGatewayEditorOfHosts([]string{"mx-mibc-fr-06.mailinblack.com."}))
	assert.Equal(t, "hornetsecurity", veridianGatewayEditorOfHosts([]string{"vade-mx-fr01.hornetsecurity.com"}))
	assert.Equal(t, "", veridianGatewayEditorOfHosts([]string{"aspmx.l.google.com"}), "un MX hors passerelle n'a pas d'éditeur")
	assert.Equal(t, "", veridianGatewayEditorOfHosts(nil))
}

// Tout suffixe security_gateway de la table doit donner un éditeur non vide : sinon le tourniquet ne l'alterne pas.
func TestVeridianGatewayEditor_EveryGatewayRowHasOne(t *testing.T) {
	for _, row := range veridianMXPatternTable {
		if row.class != ProviderClassSecurityGateway {
			continue
		}
		assert.NotEmpty(t, veridianEditorFromSuffix(row.suffix), row.suffix)
	}
}

type fakeEditorResolver struct {
	hosts map[string][]string
	calls int
}

func (f *fakeEditorResolver) LookupMXHosts(_ context.Context, domain string) ([]string, error) {
	f.calls++
	h, ok := f.hosts[domain]
	if !ok {
		return nil, errors.New("no such host")
	}
	return h, nil
}

func TestClassifyEmailEditor_GatewayAndCache(t *testing.T) {
	res := &fakeEditorResolver{hosts: map[string][]string{
		"panem.fr":   {"mx03.mailinblack.com."},
		"ica.com":    {"vade-mx-fr01.hornetsecurity.com."},
		"plain.test": {"aspmx.l.google.com."},
	}}
	c := NewVeridianMXClassifier(res)
	now := time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }

	class, editor := c.ClassifyEmailEditor(context.Background(), "a@panem.fr")
	assert.Equal(t, ProviderClassSecurityGateway, class)
	assert.Equal(t, "mailinblack", editor)
	_, editor = c.ClassifyEmailEditor(context.Background(), "b@panem.fr")
	assert.Equal(t, "mailinblack", editor)
	assert.Equal(t, 2, res.calls, "une lecture MX pour la classe, une pour l'éditeur, puis plus rien pendant le TTL")

	_, editor = c.ClassifyEmailEditor(context.Background(), "x@ica.com")
	assert.Equal(t, "hornetsecurity", editor)

	class, editor = c.ClassifyEmailEditor(context.Background(), "x@plain.test")
	assert.NotEqual(t, ProviderClassSecurityGateway, class)
	assert.Equal(t, "", editor)
}

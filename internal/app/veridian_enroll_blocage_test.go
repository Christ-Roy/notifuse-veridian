package app

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVeridianBlocageInscription(t *testing.T) {
	panne := errors.New("base coupée")
	for nom, c := range map[string]struct {
		bloque  bool
		errB    error
		motif   string
		errM    error
		attendu string
		erreur  bool
	}{
		"libre":                           {attendu: ""},
		"a répondu":                       {bloque: true, attendu: "replied"},
		"opposée":                         {bloque: true, motif: "opposed", attendu: "opposed"},
		"bloquée, autre motif":            {bloque: true, motif: "bounced", attendu: "replied"},
		"motif illisible : reste bloquée": {bloque: true, errM: panne, attendu: "replied"},
		"prédicat en panne":               {bloque: true, errB: panne, erreur: true},
	} {
		t.Run(nom, func(t *testing.T) {
			f := veridianBlocageInscription(
				func(context.Context, string, string) (bool, error) { return c.bloque, c.errB },
				func(context.Context, string, string) (string, error) { return c.motif, c.errM })
			r, err := f(context.Background(), "ws", "a@exemple.test")
			require.Equal(t, c.erreur, err != nil)
			require.Equal(t, c.attendu, r)
		})
	}
}

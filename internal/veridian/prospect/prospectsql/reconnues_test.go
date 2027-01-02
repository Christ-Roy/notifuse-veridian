package prospectsql_test

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/veridian/adressesmortes"
	"github.com/Notifuse/notifuse/internal/veridian/prospect/prospectsql"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// Une liste d'empreintes reconnaît exactement les destinataires qu'une liste d'adresses reconnaissait : casse, ordre, doublons et liste vide compris.
func TestReconnues_CommeUneListeDAdresses(t *testing.T) {
	db, err := sql.Open("postgres", testpg.DSN(t))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	connues := []string{"paul@distribution.example", "anne@boutique.example"}
	var empreintes []string
	for _, a := range connues {
		empreintes = append(empreintes, adressesmortes.Empreinte(a))
	}
	for _, c := range []struct{ a, attendu []string }{
		{[]string{"Paul@Distribution.example", "x@y.example"}, []string{"paul@distribution.example"}},
		{[]string{"anne@boutique.example", "ANNE@boutique.example"}, []string{"anne@boutique.example", "anne@boutique.example"}},
		{[]string{"paul@distribution.example.autre"}, []string{}},
		{[]string{}, []string{}},
	} {
		var vus, temoin []string
		require.NoError(t, db.QueryRow(`SELECT `+prospectsql.Reconnues("$1::text[]", empreintes), pq.Array(c.a)).Scan(pq.Array(&vus)))
		require.NoError(t, db.QueryRow(`SELECT ARRAY(SELECT lower(b) FROM unnest($1::text[]) b WHERE lower(b) = ANY ($2::text[]))`, pq.Array(c.a), pq.Array(connues)).Scan(pq.Array(&temoin)))
		require.Equal(t, c.attendu, vus, c.a)
		require.Equal(t, temoin, vus, c.a)
	}
}

// Les deux amorces des migrations V94 et V96 sont des empreintes : une adresse en clair n'y reconnaîtrait plus personne, sans bruit.
func TestAmorces_Empreintes(t *testing.T) {
	require.Len(t, prospectsql.CampaignIdentities, 1)
	require.Len(t, prospectsql.IdentitesCommerciales, 16)
	for _, e := range append(append([]string{}, prospectsql.CampaignIdentities...), prospectsql.IdentitesCommerciales...) {
		require.Regexp(t, `^[0-9a-f]{64}$`, e)
	}
	require.Contains(t, strings.Join(prospectsql.Reclassement, "\n"), prospectsql.IdentitesCommerciales[0])
	require.Contains(t, strings.Join(prospectsql.Rattrapage, "\n"), prospectsql.CampaignIdentities[0])
}

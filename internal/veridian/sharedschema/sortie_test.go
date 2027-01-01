package sharedschema

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// Une identité d'envoi sera bientôt « client + domaine + sortie » (16 domaines par IP, un domaine peut avoir 2 IP). Toute clé unique
// qui porte un domaine ou une adresse d'ENVOI suppose donc peut-être une seule IP par domaine. Chaque clé du catalogue est jugée ici,
// avec sa raison ; une clé neuve fait rougir le test tant que personne n'a répondu à la question (demande de l'infra, 01/01/2027).
var clesDeDomaineJugees = map[string]string{
	"veridian_daily_quota_counters_pkey": "sender_domain y porte la PORTÉE du compteur (domaine, profil, séquence selon quota_kind) : " +
		"un plafond par sortie est une portée de plus, le total du domaine garde sa ligne",
	"veridian_domaine_classe_pkey": "domaine du DESTINATAIRE et sa classe de fournisseur, rien à voir avec nos sorties",
}

const clesDeDomaineSQL = `SELECT ic.relname::text FROM pg_index i
	JOIN pg_class ic ON ic.oid = i.indexrelid JOIN pg_class cl ON cl.oid = i.indrelid JOIN pg_namespace n ON n.oid = cl.relnamespace
	WHERE n.nspname = 'public' AND i.indisunique AND NOT cl.relispartition
	AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey::int2[])
		AND a.attname ~ '(domain|sender|from_|smtp|relay|_ip$|^ip$|^ip_)')
	AND NOT EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey::int2[]) AND a.attname = 'sortie')
	ORDER BY 1`

func TestSortie_ChaqueCleQuiPorteUnDomaineDEnvoiEstJugee(t *testing.T) {
	e := newSharedBase(t)
	lues, err := textList(context.Background(), e.owner, clesDeDomaineSQL)
	require.NoError(t, err)
	vues := map[string]bool{}
	for _, k := range lues {
		vues[k] = true
		if clesDeDomaineJugees[k] == "" {
			t.Errorf("clé unique %s : porte un domaine d'envoi sans la sortie. Deux IP pour un domaine y tiennent-elles ? Répondre dans clesDeDomaineJugees", k)
		}
	}
	for k := range clesDeDomaineJugees {
		require.True(t, vues[k], "%s n'est plus au catalogue : retirer sa raison", k)
	}

	// La garde se voit rougir sur une table neuve, et se taire quand la sortie est dans la clé.
	execOwner(t, e, `CREATE TABLE essai_sortie (workspace_id text, sending_domain text, sortie text, CONSTRAINT essai_sans_sortie UNIQUE (workspace_id, sending_domain))`)
	execOwner(t, e, `ALTER TABLE essai_sortie ADD CONSTRAINT essai_avec_sortie UNIQUE (workspace_id, sending_domain, sortie)`)
	apres, err := textList(context.Background(), e.owner, clesDeDomaineSQL)
	require.NoError(t, err)
	require.Contains(t, apres, "essai_sans_sortie")
	require.NotContains(t, apres, "essai_avec_sortie")
}

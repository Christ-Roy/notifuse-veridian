package boot_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
)

// Règle qui dure (fiche 119, point 1) : sur la base partagée, UNE connexion par espace suffit à tout chemin. Toute seconde
// demande pendant qu'un espace en tient une est refusée tout de suite, la pile du premier emprunt dans l'erreur. Une
// attente de connexion est bornée à 2 s. Le détecteur relève aussi les doubles avalés par un appelant.
func unEmpruntParEspace(t *testing.T) {
	t.Helper()
	ancien := tenantdb.BorrowTimeoutPourEssai(2 * time.Second)
	t.Cleanup(func() { tenantdb.BorrowTimeoutPourEssai(ancien) })
	tenantdb.ActiverDetecteurDoubles()
	t.Cleanup(tenantdb.DesactiverDetecteurDoubles)
}

func TestDoubles_LesChemins_NeDoublentPasLEmprunt(t *testing.T) {
	m := deuxJumeaux(t)
	unEmpruntParEspace(t)
	fuites := parcourir(t, m)
	require.Empty(t, tenantdb.DoublesEmprunts(), "double emprunt sur un chemin hors web")
	require.Empty(t, fuites)
}

// Écritures des services (import, suppression de liste, suppression de contact) sous la même règle.
func TestDoubles_LesEcritures_NeDoublentPasLEmprunt(t *testing.T) {
	m := deuxJumeaux(t)
	unEmpruntParEspace(t)
	ctx := context.Background()
	contacts := repository.NewContactRepository(m.espace)
	listes := repository.NewListRepository(m.espace)

	var lot []*domain.Contact
	for i := 0; i < 50; i++ {
		lot = append(lot, &domain.Contact{Email: "import" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "@exemple.fr"})
	}
	_, err := contacts.BulkUpsertContacts(ctx, "alpha", lot)
	require.NoError(t, err)
	require.NoError(t, listes.DeleteList(ctx, "alpha", "prospects"))
	require.NoError(t, contacts.DeleteContact(ctx, "alpha", "commun@exemple.fr"))
	require.Empty(t, tenantdb.DoublesEmprunts(), "double emprunt sur une écriture de service")
}

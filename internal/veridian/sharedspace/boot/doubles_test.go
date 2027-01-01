package boot_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/module"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
	"github.com/Notifuse/notifuse/pkg/logger"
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

// verifieSansDouble : à la fin du test, aucun double emprunt relevé. Un appelant qui avale l'erreur ne le cache pas.
func verifieSansDouble(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		require.Empty(t, tenantdb.DoublesEmprunts(), "double emprunt relevé pendant le test")
	})
}

// Segments (construction par la file, processeur réel), boîte (brouillon avec le même Message-ID chez deux espaces).
func TestDoubles_SegmentsEtBoite_NeDoublentPasLEmprunt(t *testing.T) {
	m := deuxJumeaux(t)
	unEmpruntParEspace(t)
	verifieSansDouble(t)
	ctx := context.Background()
	segs := repository.NewSegmentRepository(m.espace)
	queue := repository.NewContactSegmentQueueRepository(m.espace)
	contacts := repository.NewContactRepository(m.espace)
	requete := "SELECT email FROM contacts WHERE true"
	for _, ws := range []string{"alpha", "beta"} {
		seg := &domain.Segment{ID: "actif", Name: "Actif", Status: string(domain.SegmentStatusActive), Version: 1,
			GeneratedSQL: &requete, GeneratedArgs: domain.JSONArray{}}
		require.NoError(t, segs.CreateSegment(ctx, ws, seg))
		db, err := m.espace.GetConnection(ctx, ws)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO contact_segment_queue (email, queued_at) VALUES ($1, now() - interval '1 hour')
			ON CONFLICT ON CONSTRAINT contact_segment_queue_pkey DO NOTHING`, communMail)
		require.NoError(t, err)
	}
	proc := service.NewContactSegmentQueueProcessor(queue, segs, contacts, m.espace, logger.NewLoggerWithLevel("error"))
	for _, ws := range []string{"alpha", "beta"} {
		_, err := proc.ProcessQueue(ctx, ws)
		require.NoError(t, err)
	}

	boite := module.NewStore(m.espace)
	for _, ws := range []string{"alpha", "beta"} {
		_, err := boite.DraftAppendMeta(ctx, ws, "profil-1", []byte("From: a@exemple.fr\r\nSubject: s\r\n\r\ncorps"), nil, time.Now(),
			mailbox.DraftMeta{Origin: mailbox.DraftOriginHuman, SourceMessageID: "<meme-message@exemple.fr>"})
		require.NoError(t, err)
	}
}

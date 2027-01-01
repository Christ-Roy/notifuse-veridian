package boot_test

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Lots de segments (fiche 119, relecture). Sur 200 contacts tirés au hasard, le processeur par lots donne exactement ce que donne
// l'évaluation directe (le chiffre dans l'adresse). Avec un contact fautif en plus, les 200 autres sont traités et le fautif
// reste seul en file.
func TestLotsDeSegments_OracleSurJeuAuHasard(t *testing.T) {
	lancerLotsDeSegments(t, false)
}

func TestLotsDeSegments_ContactFautifIsole(t *testing.T) {
	lancerLotsDeSegments(t, true)
}

func lancerLotsDeSegments(t *testing.T, avecFautif bool) {
	m := deuxJumeaux(t)
	ctx := context.Background()
	rnd := rand.New(rand.NewSource(20270102))
	const lettres = "abcdefghijklmnopqrstuvwxyz0123456789"

	var emails []string
	seen := map[string]bool{}
	for len(emails) < 200 {
		var b strings.Builder
		for i := 0; i < 8; i++ {
			b.WriteByte(lettres[rnd.Intn(len(lettres))])
		}
		e := b.String() + "@lot.exemple"
		if !seen[e] {
			seen[e] = true
			emails = append(emails, e)
		}
	}
	const fautif = "poison5@lot.exemple"
	tous := append([]string{}, emails...)
	cinq := "SELECT email FROM contacts WHERE email LIKE '%5%'"
	if avecFautif {
		tous = append(tous, fautif)
		cinq = "SELECT email FROM contacts WHERE email LIKE '%5%' AND 1 / (CASE WHEN email = 'poison5@lot.exemple' THEN 0 ELSE 1 END) = 1"
	}

	contacts := repository.NewContactRepository(m.espace)
	var lot []*domain.Contact
	for _, e := range tous {
		lot = append(lot, &domain.Contact{Email: e})
	}
	_, err := contacts.BulkUpsertContacts(ctx, "alpha", lot)
	require.NoError(t, err)

	definitions := []struct{ id, chiffre, sql string }{
		{"un", "1", "SELECT email FROM contacts WHERE email LIKE '%1%'"},
		{"sept", "7", "SELECT email FROM contacts WHERE email LIKE '%7%'"},
		{"cinq", "5", cinq},
	}
	segs := repository.NewSegmentRepository(m.espace)
	for _, d := range definitions {
		requete := d.sql
		seg := &domain.Segment{ID: d.id, Name: d.id, Status: string(domain.SegmentStatusActive), Version: 1,
			GeneratedSQL: &requete, GeneratedArgs: domain.JSONArray{}}
		require.NoError(t, segs.CreateSegment(ctx, "alpha", seg))
	}

	// La file : le déclencheur de BulkUpsertContacts y a déjà mis chaque contact ; on les rend dus (queued_at passé).
	db, err := m.espace.GetConnection(ctx, "alpha")
	require.NoError(t, err)
	for _, e := range tous {
		_, err := db.ExecContext(ctx, `INSERT INTO contact_segment_queue (email, queued_at) VALUES ($1, now() - interval '1 hour')
			ON CONFLICT ON CONSTRAINT contact_segment_queue_pkey DO UPDATE SET queued_at = EXCLUDED.queued_at`, e)
		require.NoError(t, err)
	}

	proc := service.NewContactSegmentQueueProcessor(repository.NewContactSegmentQueueRepository(m.espace), segs, contacts, m.espace,
		logger.NewLoggerWithLevel("error"))
	for i := 0; i < 20; i++ {
		n, err := proc.ProcessQueue(ctx, "alpha")
		require.NoError(t, err)
		if n == 0 {
			break
		}
	}

	// Oracle : chaque contact (hors fautif) appartient aux segments dont le chiffre figure dans son adresse.
	attendu := map[string]bool{}
	for _, e := range emails {
		for _, d := range definitions {
			if strings.Contains(e, d.chiffre) {
				attendu[e+"|"+d.id] = true
			}
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT email, segment_id FROM contact_segments`)
	require.NoError(t, err)
	obtenu := map[string]bool{}
	for rows.Next() {
		var e, id string
		require.NoError(t, rows.Scan(&e, &id))
		obtenu[e+"|"+id] = true
	}
	require.NoError(t, rows.Close())

	var manquantes, enTrop []string
	for k := range attendu {
		if !obtenu[k] {
			manquantes = append(manquantes, k)
		}
	}
	for k := range obtenu {
		if !attendu[k] {
			enTrop = append(enTrop, k)
		}
	}
	require.Empty(t, manquantes, "attendues %d, obtenues %d ; manquantes %d : %v", len(attendu), len(obtenu), len(manquantes), head(manquantes))
	require.Empty(t, enTrop, "en trop %d : %v", len(enTrop), head(enTrop))

	// La file : vide, sauf le contact fautif, qui y reste.
	var reste []string
	rows, err = db.QueryContext(ctx, `SELECT email FROM contact_segment_queue`)
	require.NoError(t, err)
	for rows.Next() {
		var e string
		require.NoError(t, rows.Scan(&e))
		reste = append(reste, e)
	}
	require.NoError(t, rows.Close())
	attenduReste := []string{}
	if avecFautif {
		attenduReste = []string{fautif}
	}
	require.ElementsMatch(t, attenduReste, reste, fmt.Sprintf("file restante : %v", head(reste)))
}

func head(s []string) []string {
	if len(s) > 5 {
		return s[:5]
	}
	return s
}

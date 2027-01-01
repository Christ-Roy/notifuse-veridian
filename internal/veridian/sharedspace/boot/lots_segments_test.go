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

// Lots de segments (fiche 119, relecture) : le résultat du processeur par lots égale un OracleEnGo sur un jeu tiré au hasard,
// et UN contact fautif (son segment échoue pour lui seul) ne fait perdre ni les 99 autres du paquet, ni ses écritures.
func TestLotsDeSegments_OracleEtContactFautif(t *testing.T) {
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
	const poison = "poison@lot.exemple"

	contacts := repository.NewContactRepository(m.espace)
	var lot []*domain.Contact
	for _, e := range append(append([]string{}, emails...), poison) {
		lot = append(lot, &domain.Contact{Email: e})
	}
	_, err := contacts.BulkUpsertContacts(ctx, "alpha", lot)
	require.NoError(t, err)

	// Trois segments : les chiffres 1 et 7, et un troisième (chiffre 5) qui échoue pour le seul contact poison.
	definitions := []struct{ id, chiffre, sql string }{
		{"un", "1", "SELECT email FROM contacts WHERE email LIKE '%1%'"},
		{"sept", "7", "SELECT email FROM contacts WHERE email LIKE '%7%'"},
		{"cinq", "5", "SELECT email FROM contacts WHERE email LIKE '%5%' AND CASE WHEN email = 'poison@lot.exemple' THEN 1/0 ELSE 1 END = 1"},
	}
	segs := repository.NewSegmentRepository(m.espace)
	for _, d := range definitions {
		requete := d.sql
		seg := &domain.Segment{ID: d.id, Name: d.id, Status: string(domain.SegmentStatusActive), Version: 1,
			GeneratedSQL: &requete, GeneratedArgs: domain.JSONArray{}}
		require.NoError(t, segs.CreateSegment(ctx, "alpha", seg))
	}

	db, err := m.espace.GetConnection(ctx, "alpha")
	require.NoError(t, err)
	for _, e := range append(append([]string{}, emails...), poison) {
		_, err := db.ExecContext(ctx, `INSERT INTO contact_segment_queue (email, queued_at) VALUES ($1, now() - interval '1 hour')
			ON CONFLICT ON CONSTRAINT contact_segment_queue_pkey DO NOTHING`, e)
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

	// Oracle : chaque contact hors poison appartient aux segments dont le chiffre figure dans son adresse.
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
	var manquantes, en_trop []string
	for k := range attendu {
		if !obtenu[k] {
			manquantes = append(manquantes, k)
		}
	}
	for k := range obtenu {
		if !attendu[k] {
			en_trop = append(en_trop, k)
		}
	}
	require.Empty(t, manquantes, "attendues %d, obtenues %d ; manquantes (%d) : %v", len(attendu), len(obtenu), len(manquantes), head(manquantes))
	require.Empty(t, en_trop, "en trop (%d) : %v", len(en_trop), head(en_trop))

	// Le contact fautif reste en file, seul ; les autres en sont sortis.
	var reste []string
	rows, err = db.QueryContext(ctx, `SELECT email FROM contact_segment_queue`)
	require.NoError(t, err)
	for rows.Next() {
		var e string
		require.NoError(t, rows.Scan(&e))
		reste = append(reste, e)
	}
	require.NoError(t, rows.Close())
	require.Equal(t, []string{poison}, reste, fmt.Sprintf("file restante : %v", reste))
}

func head(s []string) []string {
	if len(s) > 5 {
		return s[:5]
	}
	return s
}

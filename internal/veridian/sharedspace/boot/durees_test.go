package boot_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Durées des requêtes longues sur la base partagée (fiche 119, point 3). Données SYNTHÉTIQUES (generate_series), 100 000
// contacts et 1 000 000 de messages dans l'espace alpha. N'exécute que si VERIDIAN_MESURE_DUREES=1 : jamais en CI courante.
func TestDurees_RequetesLonguesSurLaBasePartagee(t *testing.T) {
	if os.Getenv("VERIDIAN_MESURE_DUREES") != "1" {
		t.Skip("mesure des durées : VERIDIAN_MESURE_DUREES=1")
	}
	m := deuxJumeaux(t)
	ctx := context.Background()

	// Une seule connexion, posée sur l'espace alpha comme l'application le fait : les déclencheurs des tables d'espace
	// écrivent le workspace_id de la session (sans lui, ils écrivent NULL).
	semeur, err := m.admin.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = semeur.Close() }()
	_, err = semeur.ExecContext(ctx, `SET app.workspace_id = 'alpha'`)
	require.NoError(t, err)
	gen := func(nom, q string) {
		debut := time.Now()
		_, err := semeur.ExecContext(ctx, q)
		require.NoError(t, err, nom)
		t.Logf("DUREE génération %-28s %8.2f s", nom, time.Since(debut).Seconds())
	}
	gen("contacts 100k", `INSERT INTO contacts (workspace_id, email, created_at, updated_at)
		SELECT 'alpha', 'u' || g || '@mesure.exemple', now(), now() FROM generate_series(1, 100000) g`)
	gen("messages 1M", `INSERT INTO message_history (workspace_id, id, contact_email, template_id, template_version, channel, message_data, created_at, updated_at, sent_at)
		SELECT 'alpha', 'm' || g, 'u' || (g % 100000 + 1) || '@mesure.exemple', 'modele', 1, 'email', '{}'::jsonb,
		now() - (g || ' min')::interval, now(), now() FROM generate_series(1, 1000000) g`)
	_, err = semeur.ExecContext(ctx, `ANALYZE contacts; ANALYZE message_history`)
	require.NoError(t, err)

	db, err := m.espace.GetConnection(ctx, "alpha")
	require.NoError(t, err)

	mesure := func(nom string, f func() error) {
		debut := time.Now()
		err := f()
		d := time.Since(debut)
		marque := ""
		if d > 10*time.Second {
			marque = "  > 10 s"
		}
		t.Logf("DUREE %-30s %8.2f s  err=%v%s", nom, d.Seconds(), err, marque)
	}
	lignes := func(q string) func() error {
		return func() error {
			rows, err := db.QueryContext(ctx, q)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
			}
			return rows.Err()
		}
	}
	mesure("construction segment 100k", lignes(`SELECT email FROM contacts WHERE email LIKE '%7%'`))
	// Délai de 15 min par transaction (AvecDelai). JIT désactivé : la bibliothèque LLVM manque au PostgreSQL d'essai.
	mesure("statistiques messages 1M", func() error {
		return tenantdb.AvecDelai(ctx, db, 15*time.Minute, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `SET LOCAL jit = off`); err != nil {
				return err
			}
			rows, err := tx.QueryContext(ctx, `SELECT date_trunc('day', created_at) d, COUNT(*) FROM message_history GROUP BY 1`)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
			}
			return rows.Err()
		})
	})
	mesure("export contacts 100k", lignes(`SELECT email, created_at, updated_at FROM contacts`))
	mesure("rattrapage messages 1M", func() error {
		return tenantdb.AvecDelai(ctx, db, 15*time.Minute, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE message_history SET status_info = status_info`)
			return err
		})
	})
	// Processeur de segments : 100 contacts dus, 10 segments, UN paquet. Mesure du coût d'un paquet.
	proc := service.NewContactSegmentQueueProcessor(repository.NewContactSegmentQueueRepository(m.espace),
		repository.NewSegmentRepository(m.espace), repository.NewContactRepository(m.espace), m.espace, logger.NewLoggerWithLevel("error"))
	segs := repository.NewSegmentRepository(m.espace)
	for i := 0; i < 10; i++ {
		requete := fmt.Sprintf("SELECT email FROM contacts WHERE email LIKE '%%%d%%'", i)
		seg := &domain.Segment{ID: fmt.Sprintf("p%d", i), Name: "p", Status: string(domain.SegmentStatusActive), Version: 1,
			GeneratedSQL: &requete, GeneratedArgs: domain.JSONArray{}}
		require.NoError(t, segs.CreateSegment(ctx, "alpha", seg))
	}
	_, err = db.ExecContext(ctx, `INSERT INTO contact_segment_queue (email, queued_at)
		SELECT 'u' || g || '@mesure.exemple', now() - interval '1 hour' FROM generate_series(1, 100) g
		ON CONFLICT ON CONSTRAINT contact_segment_queue_pkey DO UPDATE SET queued_at = EXCLUDED.queued_at`)
	require.NoError(t, err)
	mesure("processeur, 100 contacts x 10 seg.", func() error {
		_, err := proc.ProcessQueue(ctx, "alpha")
		return err
	})
	mesure("effacement espace complet", func() error {
		_, err := sharedschema.Delete(ctx, db, "alpha")
		return err
	})
}

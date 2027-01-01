package sharedmove

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/stretchr/testify/require"
)

// Double envoi : vingt files en parallèle avec le VRAI EmailQueueRepository (MarkAsProcessing, MarkAsSent) et un faux
// envoi qui compte ; des gels répétés tombent pendant les envois. Un message doit partir EXACTEMENT une fois.

// faux envoi : compte chaque envoi par identifiant de ligne.
type faux struct {
	mu    sync.Mutex
	envoi map[string]int
}

func (f *faux) partir(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.envoi[id]++
}

// fileDe : la table de file d'un espace dédié, de `n` lignes « pending ».
func fileDe(t *testing.T, src *sql.DB, n int) []string {
	t.Helper()
	ctx := context.Background()
	remplir(t, src, "", 2, "email_queue")
	for i := 2; i < n; i++ {
		require.NoError(t, copieLigne(src, "", "email_queue"))
	}
	_, err := src.ExecContext(ctx, `UPDATE email_queue SET status = 'pending'`)
	require.NoError(t, err)
	rows, err := src.QueryContext(ctx, `SELECT id FROM email_queue ORDER BY id`)
	require.NoError(t, err)
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	require.Len(t, ids, n)
	return ids
}

// travailler : le cycle d'un worker pour une ligne, comme processEntry : prise en charge, envoi, marquage « envoyé ».
// Une prise en charge refusée est réessayée ; un marquage raté s'arrête là (le worker ne relance pas).
func travailler(ctx context.Context, repo domain.EmailQueueRepository, src *sql.DB, id string, f *faux) {
	for tour := 0; tour < 600; tour++ {
		if envoyee(ctx, src, id) {
			return
		}
		if err := repo.MarkAsProcessing(ctx, "espace", id); err != nil {
			time.Sleep(2 * time.Millisecond)
			continue
		}
		f.partir(id)
		time.Sleep(2 * time.Millisecond) // la réponse SMTP : la fenêtre où un gel peut tomber
		_ = repo.MarkAsSent(ctx, "espace", id)
		return
	}
}

func envoyee(ctx context.Context, src *sql.DB, id string) bool {
	var s string
	if err := src.QueryRowContext(ctx, `SELECT status FROM email_queue WHERE id = $1`, id).Scan(&s); err != nil {
		return false
	}
	return s == "sent"
}

// gelage : N cycles gel / dégel pendant les envois.
type gelage func(ctx context.Context, admin *sql.DB, nom string) error

func jouer(t *testing.T, gel gelage) (map[string]int, int) {
	t.Helper()
	ctx := context.Background()
	src := dedie(t)
	ids := fileDe(t, src, 20)
	nom, err := nomBase(ctx, src)
	require.NoError(t, err)
	repo := repository.NewEmailQueueRepositoryWithDB(src)
	f := &faux{envoi: map[string]int{}}

	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			travailler(ctx, repo, src, id, f)
		}(id)
	}
	for c := 0; c < 4; c++ {
		time.Sleep(15 * time.Millisecond)
		require.NoError(t, gel(ctx, src, nom))
		time.Sleep(20 * time.Millisecond)
		require.NoError(t, degeler(ctx, src, nom))
	}
	wg.Wait()

	// Deux minutes plus tard : une ligne restée « processing » serait reprise par MarkAsProcessing. On le simule.
	_, err = src.ExecContext(ctx, `UPDATE email_queue SET updated_at = now() - interval '3 minutes' WHERE status = 'processing'`)
	require.NoError(t, err)
	var reste int
	for _, id := range ids {
		travailler(ctx, repo, src, id, f)
	}
	require.NoError(t, src.QueryRowContext(ctx, `SELECT COUNT(*) FROM email_queue WHERE status <> 'sent'`).Scan(&reste))
	return f.envoi, reste
}

// Avec le vrai ordre (verrou, zéro « processing », puis lecture seule) : chaque message part une fois, et tous sont envoyés.
func TestDoubleEnvoi(t *testing.T) {
	envois, reste := jouer(t, func(ctx context.Context, admin *sql.DB, nom string) error {
		liberer, err := geler(ctx, admin, nom)
		if err != nil {
			return err
		}
		return liberer()
	})
	require.Zero(t, reste, "tous les messages sont envoyés")
	require.Len(t, envois, 20)
	for id, n := range envois {
		require.Equal(t, 1, n, "message %s compté %d fois", id, n)
	}
}

// Ancien ordre (gel sans verrou, sessions coupées en plein envoi) : le défaut doit se reproduire. Ce test PROUVE que
// le test du double envoi voit le défaut : il affirme des doublons.
func TestDoubleEnvoiAncienOrdreReproduitLeDefaut(t *testing.T) {
	envois, _ := jouer(t, gelerAncien)
	doublons := 0
	for _, n := range envois {
		if n > 1 {
			doublons++
		}
	}
	require.Greater(t, doublons, 0, "l'ancien ordre doit laisser repartir un message (sensibilité du test)")
	fmt.Printf("ancien ordre : %d message(s) repartis sur 20\n", doublons)
}

// gelerAncien : l'ordre d'avant (ALTER puis coupure puis attente), sans verrou sur la file. Gardé ici seulement pour
// reproduire le défaut ; le déplacement n'utilise plus que geler.
func gelerAncien(ctx context.Context, admin *sql.DB, nom string) error {
	if _, err := admin.ExecContext(ctx, `ALTER DATABASE `+quoteIdent(nom)+` SET default_transaction_read_only = on`); err != nil {
		return err
	}
	if _, err := admin.ExecContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`); err != nil {
		return err
	}
	time.Sleep(200 * time.Millisecond)
	return nil
}

func quoteIdent(s string) string { return `"` + s + `"` }

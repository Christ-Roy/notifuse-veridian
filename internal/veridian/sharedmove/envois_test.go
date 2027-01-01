package sharedmove

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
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
	ids := fileManuelle(t, src, 20)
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
		var gerr error
		for essai := 0; essai < 5; essai++ { // une connexion du pool coupée par le cycle précédent : on réessaie
			if gerr = gel(ctx, src, nom); gerr == nil || !errors.Is(gerr, driver.ErrBadConn) {
				break
			}
		}
		require.NoError(t, gerr)
		time.Sleep(20 * time.Millisecond)
		require.NoError(t, degeler(ctx, src, nom))
	}
	wg.Wait()

	// Deux minutes plus tard : une ligne restée « processing » serait reprise par MarkAsProcessing. On le simule.
	for essai := 0; ; essai++ {
		_, err = src.ExecContext(ctx, `UPDATE email_queue SET updated_at = now() - interval '3 minutes' WHERE status = 'processing'`)
		if err == nil || !errors.Is(err, driver.ErrBadConn) || essai >= 4 {
			break
		}
	}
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
	c, err := admin.Conn(ctx)
	if err != nil {
		return err
	}
	defer jeter(c)
	if _, err := c.ExecContext(ctx, `SET default_transaction_read_only = off`); err != nil {
		return err
	}
	if _, err := c.ExecContext(ctx, `ALTER DATABASE `+quoteIdent(nom)+` SET default_transaction_read_only = on`); err != nil {
		return err
	}
	if _, err := c.ExecContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`); err != nil {
		return err
	}
	time.Sleep(200 * time.Millisecond)
	return nil
}

func quoteIdent(s string) string { return `"` + s + `"` }

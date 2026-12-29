package boxpassword

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

func pace(t *testing.T) (Pace, *sql.DB, *domain.Integration) {
	t.Helper()
	db := migrated(t, 106)
	b := &domain.Integration{ID: "boite", UpdatedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		IMAPSettings: &domain.IMAPSettings{Host: "imap.gmail.com", Port: 993, Username: "a@exemple.fr", Password: "ancien"}}
	return Pace{DB: func(context.Context, string) (*sql.DB, error) { return db, nil }, Secret: "k", Log: logger.NewLoggerWithLevel("disabled")}, db, b
}

// attempts joue la relève toutes les deux minutes pendant la durée donnée et rend les minutes où le mot de passe a été présenté et refusé.
// Le temps passe en reculant ce qui est écrit en base ; la Pace est reconstruite à chaque passage, comme après un redémarrage.
func attempts(t *testing.T, p Pace, db *sql.DB, b *domain.Integration, d time.Duration) (at []int) {
	t.Helper()
	for m := 0; m < int(d.Minutes()); m += 2 {
		fresh := Pace{DB: p.DB, Secret: p.Secret, Log: p.Log}
		if due, _ := fresh.Due(context.Background(), "ws", b); due {
			fresh.Refused(context.Background(), "ws", b)
			at = append(at, m)
		}
		_, err := db.Exec(`UPDATE veridian_box_refusal SET refused_at = refused_at - interval '2 minutes', next_try_at = next_try_at - interval '2 minutes'`)
		require.NoError(t, err)
	}
	return at
}

// Le rythme demandé : 2 min, 10 min, 30 min, puis une heure. En un jour, 27 présentations au lieu de 1 440.
func TestPace_RythmeDUneBoiteRefusee(t *testing.T) {
	p, db, b := pace(t)
	at := attempts(t, p, db, b, 24*time.Hour)
	require.Equal(t, []int{0, 2, 12, 42, 102, 162, 222}, at[:7])
	require.Len(t, at, 27)
}

func TestPace_NouveauReglageRemetAZero(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(b *domain.Integration){
		"mot de passe":          func(b *domain.Integration) { b.IMAPSettings.Password = "neuf" },
		"serveur":               func(b *domain.Integration) { b.IMAPSettings.Host = "imap.autre.fr" },
		"identifiant":           func(b *domain.Integration) { b.IMAPSettings.Username = "b@exemple.fr" },
		"enregistré de nouveau": func(b *domain.Integration) { b.UpdatedAt = b.UpdatedAt.Add(time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			p, db, b := pace(t)
			attempts(t, p, db, b, 4*time.Hour)
			due, _ := p.Due(ctx, "ws", b)
			require.False(t, due)
			change(b)
			due, refused := p.Due(ctx, "ws", b)
			require.True(t, due, "tout de suite")
			require.True(t, refused, "la suite de refus sera effacée si le serveur accepte")
			require.Equal(t, []int{0, 2, 12}, attempts(t, p, db, b, 40*time.Minute), "refusé encore : le rythme repart du début")
		})
	}
}

func TestPace_Accepted_RemetAZero(t *testing.T) {
	ctx := context.Background()
	p, db, b := pace(t)
	other := &domain.Integration{ID: "autre", IMAPSettings: b.IMAPSettings}
	attempts(t, p, db, b, 4*time.Hour)
	p.Refused(ctx, "ws", other)
	p.Accepted(ctx, "ws", b)
	due, refused := p.Due(ctx, "ws", b)
	require.True(t, due)
	require.False(t, refused)
	require.Equal(t, []int{0, 2, 12}, attempts(t, p, db, b, 40*time.Minute))
	_, refused = p.Due(ctx, "ws", other)
	require.True(t, refused, "l'autre boîte garde sa suite")
}

// Rien en clair, et une base muette ne coupe jamais une lecture.
func TestPace_Due_BaseMuetteEtSecret(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p, db, b := pace(t)
	cancel() // la relève a épuisé son temps : le refus est compté quand même
	p.Refused(ctx, "ws", b)
	var row string
	require.NoError(t, db.QueryRow(`SELECT r::text FROM veridian_box_refusal r`).Scan(&row))
	require.NotContains(t, row, "ancien")

	p.DB = func(context.Context, string) (*sql.DB, error) { return nil, errors.New("base injoignable") }
	due, refused := p.Due(context.Background(), "ws", b)
	require.True(t, due)
	require.False(t, refused)
	p.Refused(context.Background(), "ws", b)
	p.Accepted(context.Background(), "ws", b)
}

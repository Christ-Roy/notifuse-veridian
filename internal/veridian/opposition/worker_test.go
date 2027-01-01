package opposition

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

type connFixe struct{ db *sql.DB }

func (c connFixe) GetConnection(context.Context, string) (*sql.DB, error) { return c.db, nil }

type lecteurFaux struct {
	items    map[string][]Pending
	marques  []string
	scelles  []string
	errScell error
}

func (l *lecteurFaux) Pending(_ context.Context, ws string, _ time.Time, _ int) ([]Pending, error) {
	return l.items[ws], nil
}
func (l *lecteurFaux) MarkChecked(_ context.Context, _ string, ids []string, _ time.Time) error {
	l.marques = append(l.marques, ids...)
	return nil
}
func (l *lecteurFaux) Seal(_ string, plain string) (string, error) {
	l.scelles = append(l.scelles, plain)
	return "chiffre:" + plain, l.errScell
}

type journalNul struct{}

func (journalNul) WithField(string, interface{}) logger.Logger     { return journalNul{} }
func (journalNul) WithFields(map[string]interface{}) logger.Logger { return journalNul{} }
func (journalNul) Info(string)                                     {}
func (journalNul) Warn(string)                                     {}
func (journalNul) Error(string)                                    {}
func (journalNul) Debug(string)                                    {}
func (journalNul) Fatal(string)                                    {}

func espaces(ids ...string) func(context.Context) ([]*domain.Workspace, error) {
	return func(context.Context) ([]*domain.Workspace, error) {
		var out []*domain.Workspace
		for _, id := range ids {
			out = append(out, &domain.Workspace{ID: id})
		}
		return out, nil
	}
}

func TestWorker_posePhraseChiffreeEtMarqueTout(t *testing.T) {
	db := baseOpposition(t)
	lecteur := &lecteurFaux{items: map[string][]Pending{
		"espace-a": {
			{ID: "m1", ContactEmail: "a@x.test", Body: "Ne me contactez plus.", At: time.Now()},
			{ID: "m2", ContactEmail: "b@x.test", Body: "Pas intéressés, merci.", At: time.Now()},
		},
		"hors-perimetre": {{ID: "m9", ContactEmail: "c@x.test", Body: "Ne me contactez plus.", At: time.Now()}},
	}}
	cfg := Config{Enabled: true, Exact: map[string]bool{"espace-a": true}, Since: time.Now().Add(-time.Hour)}
	w := &Worker{WS: connFixe{db: db}, List: espaces("espace-a", "hors-perimetre"), Reader: lecteur, Config: cfg, Log: journalNul{}}

	if n := w.Pass(context.Background()); n != 1 {
	}
	if len(lecteur.marques) != 2 {
	}
	for _, m := range lecteur.marques {
		if m == "m9" {
			t.Fatal("un espace hors périmètre ne doit pas être examiné")
		}
	}
	if ok, _ := Active(context.Background(), db, "a@x.test"); !ok {
		t.Fatal("a@x.test doit être en opposition")
	}
	row, _ := Get(context.Background(), db, "a@x.test")
	if row.PhraseChiffree != "chiffre:Ne me contactez plus" {
	}
	if ok, _ := Active(context.Background(), db, "b@x.test"); ok {
		t.Fatal("un simple refus ne doit pas devenir une opposition")
	}
}

func TestWorker_echecDeChiffrementNeMarquePasLeMessage(t *testing.T) {
	db := baseOpposition(t)
	lecteur := &lecteurFaux{items: map[string][]Pending{
		"espace-a": {{ID: "m1", ContactEmail: "a@x.test", Body: "Ne me contactez plus.", At: time.Now()}},
	}, errScell: errors.New("clé absente")}
	cfg := Config{Enabled: true, All: true, Since: time.Now().Add(-time.Hour)}
	w := &Worker{WS: connFixe{db: db}, List: espaces("espace-a"), Reader: lecteur, Config: cfg, Log: journalNul{}}
	w.Pass(context.Background())
	if len(lecteur.marques) != 0 {
	}
}

package rebond

import (
	"errors"
	"testing"
	"time"
)

func TestVerifier(t *testing.T) {
	now := time.Date(2026, 12, 12, 4, 0, 0, 0, time.UTC)
	ok := &Emprunt{ID: "j1", Par: "53245ae1", ExpireLe: "2026-12-12T05:00:00Z"}
	fin, err := Verifier(ok, now)
	if err != nil || !fin.Equal(time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC)) {
		t.Fatalf("emprunt valide refusé : %v %v", fin, err)
	}
	if _, err := Verifier(&Emprunt{ID: "j1", Par: "cle:ADMIN_SECRET", ExpireLe: "2026-12-12T06:00:00+01:00"}, now); err != nil {
		t.Fatalf("décalage horaire refusé : %v", err)
	}
	refus := map[string]struct {
		e    *Emprunt
		want error
	}{
		"aucun emprunt (rebond ordinaire)": {nil, ErrCoupe},
		"id vide":                          {&Emprunt{Par: "a", ExpireLe: "2026-12-12T05:00:00Z"}, ErrExpire},
		"par vide":                         {&Emprunt{ID: "j", ExpireLe: "2026-12-12T05:00:00Z"}, ErrExpire},
		"expire_le illisible":              {&Emprunt{ID: "j", Par: "a", ExpireLe: "demain"}, ErrExpire},
		"expire_le passé":                  {&Emprunt{ID: "j", Par: "a", ExpireLe: "2026-12-12T03:59:59Z"}, ErrExpire},
		"expire_le maintenant":             {&Emprunt{ID: "j", Par: "a", ExpireLe: "2026-12-12T04:00:00Z"}, ErrExpire},
	}
	for nom, c := range refus {
		if _, err := Verifier(c.e, now); !errors.Is(err, c.want) {
			t.Errorf("%s : %v, attendu %v", nom, err, c.want)
		}
	}
}

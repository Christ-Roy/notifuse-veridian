package boxaccess

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// Régénérer : l'ancien mot de passe cesse à l'instant, le neuf ouvre, la base ne garde que l'empreinte du neuf,
// un accès révoqué ne se rouvre pas (fiche 92).
func TestAccess_ResetSecret(t *testing.T) {
	db := testDB(t)
	s, ctx := NewStore(db), context.Background()
	a, old, err := s.Create(ctx, Access{WorkspaceID: "ws", ProfileID: "p", Address: "jc@boite.fr", CanSend: true, CreatedBy: "humain:u1"})
	if err != nil {
		t.Fatal(err)
	}
	got, neuf, err := s.Reset(ctx, "ws", a.ID)
	if err != nil || got.ID != a.ID || neuf == "" || neuf == old {
		t.Fatalf("%+v %q %v", got, neuf, err)
	}
	if got.Holder != a.Holder || got.Address != a.Address {
		t.Fatalf("la régénération ne change ni le titulaire ni l'adresse : %+v", got)
	}
	if v, _ := s.Verify(ctx, "jc@boite.fr", old); v != nil {
		t.Fatal("l'ancien mot de passe ne doit plus ouvrir la boîte")
	}
	if v, err := s.Verify(ctx, "jc@boite.fr", neuf); err != nil || v == nil || v.ID != a.ID {
		t.Fatalf("le nouveau mot de passe doit ouvrir la boîte : %v %v", v, err)
	}
	var h string
	if err := db.QueryRow(`SELECT secret_hash FROM veridian_box_access WHERE id = $1`, a.ID).Scan(&h); err != nil || strings.Contains(h, neuf) || len(h) != 64 {
		t.Fatal("le nouveau mot de passe ne doit jamais être en base")
	}
	if _, err := s.Revoke(ctx, "ws", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Reset(ctx, "ws", a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("un accès révoqué ne se régénère pas : %v", err)
	}
	if _, _, err := s.Reset(ctx, "autre", a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("un accès d'un autre espace est introuvable : %v", err)
	}
}

// Qui régénère : le titulaire seul pour son accès ; propriétaire ou admin pour un accès d'espace ; jamais un accès révoqué.
func TestResetAllowed(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]struct {
		a     Access
		who   string
		admin bool
		want  bool
	}{
		"titulaire":                {Access{Holder: "u1"}, "u1", false, true},
		"autre membre":             {Access{Holder: "u1"}, "u2", false, false},
		"admin, boîte d'un membre": {Access{Holder: "u1"}, "u9", true, false},
		"admin, accès d'espace":    {Access{}, "u9", true, true},
		"membre, accès d'espace":   {Access{}, "u2", false, false},
		"sans identité":            {Access{Holder: "u1"}, "", false, false},
		"accès révoqué":            {Access{Holder: "u1", RevokedAt: &now}, "u1", false, false},
		"accès fermé":              {Access{Holder: "u1", Closed: true}, "u1", false, false},
	} {
		if got := ResetAllowed(c.a, c.who, c.admin); got != c.want {
			t.Errorf("%s : %v", name, got)
		}
	}
}

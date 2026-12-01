package mailbox

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// Archive / Junk de la boîte IMAP sur PostgreSQL réel (fiche 84). Même vérité que la console : traité = handled_at.

func boxIDs(t *testing.T, st *Store, p string, f BoxFolder) []string {
	t.Helper()
	l, err := st.BoxIndex(context.Background(), "ws", p, f)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range l {
		out = append(out, e.ID)
	}
	return out
}

func TestBoxArchiveJunk_MovesAndConsoleTruth(t *testing.T) {
	st, add := boxStore(t)
	ctx := context.Background()
	a := add(1, "pA", "a@boite.fr", "un")
	b := add(2, "pA", "a@boite.fr", "deux")
	add(3, "pB", "b@boite.fr", "trois")
	inbox := func() []string { return boxIDs(t, st, "pA", BoxInbox) }

	if got := inbox(); !reflect.DeepEqual(got, []string{a, b}) {
		t.Fatalf("réception de départ: %v", got)
	}
	// Archiver depuis le client : traité dans la boîte unifiée, sorti de la réception, présent dans Archive.
	if err := st.BoxMove(ctx, "ws", "pA", a, nil, BoxArchive, "imap:a@boite.fr"); err != nil {
		t.Fatal(err)
	}
	if got := inbox(); !reflect.DeepEqual(got, []string{b}) {
		t.Fatalf("après archivage, réception: %v", got)
	}
	if got := boxIDs(t, st, "pA", BoxArchive); !reflect.DeepEqual(got, []string{a}) {
		t.Fatalf("Archive: %v", got)
	}
	yes := true
	if sum, _, err := st.List(ctx, "ws", Filter{Handled: &yes, Direction: DirectionIn}); err != nil || !summaryHas(sum, a) {
		t.Fatalf("console : le message archivé doit apparaître traité (%v)", err)
	}
	// Le remettre dans la réception : à traiter de nouveau.
	if err := st.BoxMove(ctx, "ws", "pA", a, nil, BoxInbox, "imap:a@boite.fr"); err != nil {
		t.Fatal(err)
	}
	if got := inbox(); !reflect.DeepEqual(got, []string{a, b}) {
		t.Fatalf("après retour, réception: %v", got)
	}
	// Traité depuis la console : sorti de la réception, présent dans Archive (l'inverse).
	if err := st.Update(ctx, "ws", b, &yes, "console", nil); err != nil {
		t.Fatal(err)
	}
	if got := inbox(); !reflect.DeepEqual(got, []string{a}) {
		t.Fatalf("traité en console doit sortir de la réception: %v", got)
	}
	if got := boxIDs(t, st, "pA", BoxArchive); !reflect.DeepEqual(got, []string{b}) {
		t.Fatalf("Archive après traitement console: %v", got)
	}
	// Indésirable : drapeau du profil, l'état partagé ne bouge pas.
	if err := st.BoxMove(ctx, "ws", "pA", a, nil, BoxJunk, "imap:a@boite.fr"); err != nil {
		t.Fatal(err)
	}
	if got := boxIDs(t, st, "pA", BoxJunk); !reflect.DeepEqual(got, []string{a}) {
		t.Fatalf("Junk: %v", got)
	}
	if got := inbox(); len(got) != 0 {
		t.Fatalf("indésirable encore en réception: %v", got)
	}
	if sum, _, _ := st.List(ctx, "ws", Filter{Handled: &yes, Direction: DirectionIn}); summaryHas(sum, a) {
		t.Fatalf("marquer indésirable ne doit pas traiter le message côté console")
	}
	// Restaurer depuis Junk : réception.
	if err := st.BoxMove(ctx, "ws", "pA", a, nil, BoxInbox, "imap:a@boite.fr"); err != nil {
		t.Fatal(err)
	}
	if got := boxIDs(t, st, "pA", BoxJunk); len(got) != 0 {
		t.Fatalf("Junk après restauration: %v", got)
	}
	// Corbeille : masqué de tout, puis restauré par MOVE vers Archive (traité) : pas dans la réception.
	if err := st.BoxMove(ctx, "ws", "pA", b, nil, BoxTrash, "imap:a@boite.fr"); err != nil {
		t.Fatal(err)
	}
	if got := boxIDs(t, st, "pA", BoxArchive); len(got) != 0 {
		t.Fatalf("masqué encore dans Archive: %v", got)
	}
	if err := st.BoxMove(ctx, "ws", "pA", b, nil, BoxArchive, "imap:a@boite.fr"); err != nil {
		t.Fatal(err)
	}
	if got := boxIDs(t, st, "pA", BoxArchive); !reflect.DeepEqual(got, []string{b}) {
		t.Fatalf("restauré vers Archive: %v", got)
	}
}

func TestBoxArchiveJunk_IsolationAndOwnership(t *testing.T) {
	st, add := boxStore(t)
	ctx := context.Background()
	add(1, "pA", "a@boite.fr", "un")
	c := add(3, "pB", "b@boite.fr", "trois")
	// Un id d'une autre boîte ne se déplace pas : ErrNotFound, rien ne change.
	if err := st.BoxMove(ctx, "ws", "pA", c, nil, BoxArchive, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("id d'une autre boîte déplacé : %v", err)
	}
	if got := boxIDs(t, st, "pB", BoxInbox); len(got) != 1 {
		t.Fatalf("boîte B touchée: %v", got)
	}
	if got := boxIDs(t, st, "pB", BoxArchive); len(got) != 0 {
		t.Fatalf("archive de B touchée: %v", got)
	}
	if err := st.BoxMove(ctx, "ws", "pA", c, nil, BoxFolder("Inconnu"), "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dossier inconnu accepté : %v", err)
	}
}

func summaryHas(sum []Summary, id string) bool {
	for _, s := range sum {
		if s.ID == id {
			return true
		}
	}
	return false
}

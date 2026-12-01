package mailbox

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// Épreuve du stockage des brouillons sur PostgreSQL réel (fiche 84, dossier Drafts).

func draftRaw(tag string) []byte {
	return []byte("From: jc@boite.fr\r\nTo: client@exemple.fr\r\nSubject: " + tag + "\r\n\r\nCorps « " + tag + " » à l'accent.\r\n")
}

func TestDrafts_AppendIndexRawRoundtrip(t *testing.T) {
	s, db := testStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	raw := draftRaw("TEST-1")
	uid, err := s.DraftAppend(ctx, "ws", "pJC", raw, []string{`\Draft`, `\Seen`}, at)
	if err != nil || uid != 1 {
		t.Fatalf("append: uid=%d err=%v", uid, err)
	}
	rows, next, err := s.DraftIndex(ctx, "ws", "pJC")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Seq != 1 || rows[0].ID != "1" || rows[0].Size != int64(len(raw)) || !rows[0].At.Equal(at) {
		t.Fatalf("index: %+v", rows)
	}
	if strings.Join(rows[0].Flags, " ") != `\Draft \Seen` {
		t.Fatalf("drapeaux: %v", rows[0].Flags)
	}
	if next != 2 {
		t.Fatalf("UIDNEXT: %d, attendu 2", next)
	}
	got, err := s.DraftRaw(ctx, "ws", "pJC", []string{"1"})
	if err != nil {
		t.Fatal(err)
	}
	if string(got["1"]) != string(raw) {
		t.Fatalf("octets relus différents:\n%q\n%q", got["1"], raw)
	}
	// Chiffré au repos, comme raw_eml : le texte clair n'apparaît pas en base.
	var enc string
	if err := db.QueryRow(`SELECT raw_eml FROM veridian_mail_draft WHERE uid = 1`).Scan(&enc); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(enc, "accent") || strings.Contains(enc, "TEST-1") {
		t.Fatalf("brut en clair en base")
	}
}

func TestDrafts_UIDNeverReusedAndNextKept(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	for i := 1; i <= 2; i++ {
		if _, err := s.DraftAppend(ctx, "ws", "pJC", draftRaw("x"), nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DraftDelete(ctx, "ws", "pJC", "2"); err != nil {
		t.Fatal(err)
	}
	rows, next, err := s.DraftIndex(ctx, "ws", "pJC")
	if err != nil || len(rows) != 1 {
		t.Fatalf("après retrait du dernier : %d lignes, %v", len(rows), err)
	}
	if next != 3 {
		t.Fatalf("UIDNEXT redescendu : %d, attendu 3", next)
	}
	uid, err := s.DraftAppend(ctx, "ws", "pJC", draftRaw("y"), nil, time.Now())
	if err != nil || uid != 3 {
		t.Fatalf("un numéro déjà donné a été réattribué : uid=%d err=%v", uid, err)
	}
}

func TestDrafts_SetFlagsAndDelete(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	if _, err := s.DraftAppend(ctx, "ws", "pJC", draftRaw("a"), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.DraftSetFlags(ctx, "ws", "pJC", "1", []string{`\Seen`, `\Deleted`}); err != nil {
		t.Fatal(err)
	}
	rows, _, _ := s.DraftIndex(ctx, "ws", "pJC")
	if len(rows) != 1 || strings.Join(rows[0].Flags, " ") != `\Seen \Deleted` {
		t.Fatalf("drapeaux après STORE: %+v", rows)
	}
	if err := s.DraftDelete(ctx, "ws", "pJC", "1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.DraftRaw(ctx, "ws", "pJC", []string{"1"}); len(got) != 0 {
		t.Fatalf("brouillon effacé encore lisible")
	}
	// Un identifiant absent est sans effet, jamais une erreur.
	if err := s.DraftDelete(ctx, "ws", "pJC", "1"); err != nil {
		t.Fatalf("second effacement: %v", err)
	}
}

// TestDrafts_IsolationBoxAndSpace : un brouillon d'une boîte n'est vu ni par une autre boîte du même espace, ni par la même
// adresse dans un autre espace (base distincte).
func TestDrafts_IsolationBoxAndSpace(t *testing.T) {
	a, _ := testStore(t)
	b, _ := testStore(t) // un autre espace : sa propre base
	ctx := context.Background()
	if _, err := a.DraftAppend(ctx, "ws", "pJC", draftRaw("secret"), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if rows, next, _ := a.DraftIndex(ctx, "ws", "pAutre"); len(rows) != 0 || next != 1 {
		t.Fatalf("autre boîte, même espace : vu %d (next %d)", len(rows), next)
	}
	if got, _ := a.DraftRaw(ctx, "ws", "pAutre", []string{"1"}); len(got) != 0 {
		t.Fatalf("autre boîte : octets lus")
	}
	if err := a.DraftDelete(ctx, "ws", "pAutre", "1"); err != nil {
		t.Fatal(err)
	}
	if rows, _, _ := a.DraftIndex(ctx, "ws", "pJC"); len(rows) != 1 {
		t.Fatalf("effacement d'une autre boîte a touché ce brouillon")
	}
	if rows, _, _ := b.DraftIndex(ctx, "ws", "pJC"); len(rows) != 0 {
		t.Fatalf("autre espace : brouillon vu")
	}
}

func TestDrafts_CountBound(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	old := draftCountMax
	draftCountMax = 2
	t.Cleanup(func() { draftCountMax = old })
	for i := 0; i < 2; i++ {
		if _, err := s.DraftAppend(ctx, "ws", "pJC", draftRaw("n"), nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DraftAppend(ctx, "ws", "pJC", draftRaw("trop"), nil, time.Now()); !errors.Is(err, ErrDraftsFull) {
		t.Fatalf("au-delà de la borne : %v, attendu ErrDraftsFull", err)
	}
	if _, next, _ := s.DraftIndex(ctx, "ws", "pJC"); next != 3 {
		t.Fatalf("un refus a consommé un numéro : UIDNEXT %d", next)
	}
	// Une autre boîte garde sa place.
	if _, err := s.DraftAppend(ctx, "ws", "pAutre", draftRaw("ok"), nil, time.Now()); err != nil {
		t.Fatalf("autre boîte refusée : %v", err)
	}
	// Effacer libère une place.
	if err := s.DraftDelete(ctx, "ws", "pJC", "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DraftAppend(ctx, "ws", "pJC", draftRaw("apres"), nil, time.Now()); err != nil {
		t.Fatalf("après effacement : %v", err)
	}
}

func TestDrafts_BytesBound(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	old := draftBytesMax
	draftBytesMax = 1000
	t.Cleanup(func() { draftBytesMax = old })
	big := make([]byte, 600)
	for i := range big {
		big[i] = 'a'
	}
	if _, err := s.DraftAppend(ctx, "ws", "pJC", big, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DraftAppend(ctx, "ws", "pJC", big, nil, time.Now()); !errors.Is(err, ErrDraftsBytes) {
		t.Fatalf("taille cumulée dépassée : %v, attendu ErrDraftsBytes", err)
	}
	if _, next, _ := s.DraftIndex(ctx, "ws", "pJC"); next != 2 {
		t.Fatalf("un refus a consommé un numéro : UIDNEXT %d", next)
	}
}

func TestDrafts_TooBigAndEmptyRefused(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	if _, err := s.DraftAppend(ctx, "ws", "pJC", make([]byte, MaxRawBytes+1), nil, time.Now()); !errors.Is(err, ErrDraftTooBig) {
		t.Fatalf("plus grand que MaxRawBytes : %v", err)
	}
	if _, err := s.DraftAppend(ctx, "ws", "pJC", nil, nil, time.Now()); !errors.Is(err, ErrDraftEmpty) {
		t.Fatalf("vide : %v", err)
	}
	if rows, _, _ := s.DraftIndex(ctx, "ws", "pJC"); len(rows) != 0 {
		t.Fatalf("un refus a rangé quelque chose")
	}
}

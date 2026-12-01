package mailbox

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Épreuves de la métadonnée des brouillons et des consignes, sur PostgreSQL réel (fiche 84, Brique 1 et 2).

func TestDraftMeta_OrigineEtUnSeulBrouillonParMessage(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	raw, err := BuildDraftRaw(DraftInput{FromAddress: "jc@boite.fr", To: []string{"client@exemple.fr"}, Subject: "Re: X", Text: "Bonjour", Origin: DraftOriginIA, Date: at})
	if err != nil {
		t.Fatal(err)
	}
	uid, err := s.DraftAppendMeta(ctx, "ws", "pJC", raw, []string{`\Draft`}, at, DraftMeta{Origin: DraftOriginIA, SourceMessageID: "msg-1"})
	if err != nil || uid != 1 {
		t.Fatalf("append: %d %v", uid, err)
	}
	_, err = s.DraftAppendMeta(ctx, "ws", "pJC", raw, nil, at, DraftMeta{Origin: DraftOriginIA, SourceMessageID: "msg-1"})
	var exists *ErrDraftExists
	if !errors.As(err, &exists) || exists.ID != "pJC:1" {
		t.Fatalf("second brouillon pour le même message refusé avec l'identifiant du premier : %v", err)
	}
	recs, err := s.DraftList(ctx, "ws", "")
	if err != nil || len(recs) != 1 {
		t.Fatalf("liste: %v %d (un refus n'écrit rien, pas même le compteur)", err, len(recs))
	}
	if recs[0].Origin != DraftOriginIA || recs[0].SourceMessageID != "msg-1" {
		t.Fatalf("origine relue : %+v", recs[0])
	}
	// Un brouillon déposé par IMAP n'a pas de métadonnée : il vaut humain.
	if _, err := s.DraftAppend(ctx, "ws", "pJC", draftRaw("IMAP"), nil, at); err != nil {
		t.Fatal(err)
	}
	recs, _ = s.DraftList(ctx, "ws", "pJC")
	if len(recs) != 2 || recs[1].Origin != DraftOriginHuman {
		t.Fatalf("déposé par IMAP : humain (%d)", len(recs))
	}
	ids, _ := s.DraftSourceIDs(ctx, "ws")
	if !ids["msg-1"] || len(ids) != 1 {
		t.Fatalf("messages déjà préparés : %v", ids)
	}
	if err := s.DraftDelete(ctx, "ws", "pJC", "1"); err != nil {
		t.Fatal(err)
	}
	ids, _ = s.DraftSourceIDs(ctx, "ws")
	if len(ids) != 0 {
		t.Fatalf("effacer le brouillon libère le message : %v", ids)
	}
	if _, err := s.DraftAppendMeta(ctx, "ws", "pJC", raw, nil, at, DraftMeta{Origin: DraftOriginIA, SourceMessageID: "msg-1"}); err != nil {
		t.Fatalf("après effacement, un nouveau brouillon : %v", err)
	}
}

func TestDraftMeta_OrigineInconnueRefusee(t *testing.T) {
	s, _ := testStore(t)
	_, err := s.DraftAppendMeta(context.Background(), "ws", "pJC", draftRaw("x"), nil, time.Now(), DraftMeta{Origin: "robot"})
	if err == nil {
		t.Fatal("une origine hors liste est refusée")
	}
}

func TestDraftRules_EspaceBoiteEtReset(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	if r, err := s.DraftRulesRow(ctx, "ws", ""); err != nil || r != nil {
		t.Fatalf("aucune consigne au départ : %v %v", r, err)
	}
	espace := DraftRules{Ton: "tu", Longueur: "court", Offre: "Audit", TiretCadratinInterdit: true, PhrasesInterdites: []string{"à bientôt"}, Cas: []string{"devis"}, Consignes: "sobre"}
	if err := s.DraftRulesSet(ctx, "ws", "", espace, "agent:x"); err != nil {
		t.Fatal(err)
	}
	boite := DraftRules{Ton: "vous", Longueur: "long", TiretCadratinInterdit: false, PhrasesInterdites: []string{}, Cas: []string{"toutes"}}
	if err := s.DraftRulesSet(ctx, "ws", "pJC", boite, "humain:r"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.DraftRulesRow(ctx, "ws", "pJC")
	if got == nil || got.Ton != "vous" || got.Offre != "" || got.TiretCadratinInterdit || got.UpdatedBy != "humain:r" {
		t.Fatalf("la boîte garde sa version en entier : %+v", got)
	}
	es, _ := s.DraftRulesRow(ctx, "ws", "")
	if es == nil || es.Ton != "tu" || es.Offre != "Audit" || len(es.PhrasesInterdites) != 1 {
		t.Fatalf("l'espace n'est pas touché par la boîte : %+v", es)
	}
	if err := s.DraftRulesReset(ctx, "ws", "pJC"); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.DraftRulesRow(ctx, "ws", "pJC"); r != nil {
		t.Fatal("reset : la boîte n'a plus de ligne")
	}
	if err := s.DraftRulesReset(ctx, "ws", ""); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.DraftRulesRow(ctx, "ws", ""); r == nil {
		t.Fatal("le reset d'une boîte ne touche pas l'espace (profile vide)")
	}
}

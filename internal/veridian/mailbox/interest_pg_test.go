package mailbox

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

// Tests PostgreSQL de l'intérêt (fiche 104) : file du worker, écriture, tri, filtres, pagination, réponses à traiter.

type rowSpec struct {
	id, dir, kind, profile, subject, body string
	at                                    time.Time
	handled                               bool
	dup                                   string
	label                                 string   // "" : non classé
	score                                 *float64 // nil : auto ou non classé
	classified                            bool
}

func fp(v float64) *float64 { return &v }

func insertRow(t *testing.T, s *Store, db *sql.DB, r rowSpec) {
	t.Helper()
	body, err := s.seal("ws1", r.body)
	if err != nil {
		t.Fatal(err)
	}
	var handled, dup, label, interestAt any
	if r.handled {
		handled = r.at
	}
	if r.dup != "" {
		dup = r.dup
	}
	if r.label != "" {
		label = r.label
	}
	if r.classified {
		interestAt = r.at
	}
	var score any
	if r.score != nil {
		score = *r.score
	}
	if _, err := db.Exec(`INSERT INTO veridian_mail_message (id, direction, kind, profile_id, thread_id, contact_email, from_addr,
		subject, body_text, occurred_at, received_at, handled_at, duplicate_of, interest_label, interest_score, interest_at, interest_model)
		VALUES ($1,$2,$3,$4,'fil-'||$1,'prospect@exemple.fr','prospect@exemple.fr',$5,$6,$7,$7,$8,$9,$10,$11,$12,'m-test')`,
		r.id, r.dir, r.kind, r.profile, r.subject, body, r.at, handled, dup, label, score, interestAt); err != nil {
		t.Fatalf("insertion %s: %v", r.id, err)
	}
}

func ids(list []InterestItem) []string {
	out := make([]string, len(list))
	for i, x := range list {
		out[i] = x.ID
	}
	return out
}

func summaryIDs(list []Summary) []string {
	out := make([]string, len(list))
	for i, x := range list {
		out[i] = x.ID
	}
	return out
}

func priorityIDs(list []Priority) []string {
	out := make([]string, len(list))
	for i, x := range list {
		out[i] = x.ID
	}
	return out
}

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// La file : réponses reçues non classées, de la plus récente à la plus ancienne ; une copie, une émise, une
// classée, un rebond restent hors de la file. Mutant visé : ORDER ASC, ou une copie classée deux fois.
func TestPending_OrdreEtExclusions(t *testing.T) {
	s, db := testStore(t)
	ctx := context.Background()
	insertRow(t, s, db, rowSpec{id: "r-ancien", dir: "in", kind: "reply_human", profile: "p1", subject: "ancien", body: "vieux\n> citation", at: t0})
	insertRow(t, s, db, rowSpec{id: "r-recent", dir: "in", kind: "reply_human", profile: "p1", subject: "recent", body: "achat\n> cité", at: t0.Add(time.Hour)})
	insertRow(t, s, db, rowSpec{id: "o-milieu", dir: "in", kind: "other", profile: "p1", subject: "milieu", body: "autre", at: t0.Add(30 * time.Minute)})
	insertRow(t, s, db, rowSpec{id: "a-auto", dir: "in", kind: "reply_auto", profile: "p1", subject: "absence", body: "absent", at: t0.Add(40 * time.Minute)})
	insertRow(t, s, db, rowSpec{id: "copie", dir: "in", kind: "reply_human", profile: "p1", subject: "copie", body: "copie", at: t0.Add(2 * time.Hour), dup: "r-recent"})
	insertRow(t, s, db, rowSpec{id: "sortant", dir: "out", kind: "sent", profile: "p1", subject: "envoi", body: "envoi", at: t0.Add(3 * time.Hour)})
	insertRow(t, s, db, rowSpec{id: "rebond", dir: "in", kind: "bounce_hard", profile: "p1", subject: "rebond", body: "rebond", at: t0.Add(4 * time.Hour)})
	insertRow(t, s, db, rowSpec{id: "deja", dir: "in", kind: "reply_human", profile: "p1", subject: "deja", body: "deja", at: t0.Add(5 * time.Hour), label: "devis", score: fp(85), classified: true})

	got, err := s.PendingInterest(ctx, "ws1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if want := "[r-recent a-auto o-milieu r-ancien]"; fmt.Sprint(ids(got)) != want {
		t.Fatalf("file attendue %s, reçu %v", want, ids(got))
	}
	if got[0].Text != "achat" {
		t.Fatalf("texte déchiffré sans citations attendu « achat », reçu %q", got[0].Text)
	}
	if old, err := s.OldestPendingInterest(ctx, "ws1"); err != nil || old == nil || !old.Equal(t0) {
		t.Fatalf("plus ancien non classé attendu à %v, reçu %v (%v)", t0, old, err)
	}
}

// Écriture : un lot classé sort de la file ; un élément refusé seul sort avec son motif et sans label ni score.
func TestSaveEtMarkRefused_SortentDeLaFile(t *testing.T) {
	s, db := testStore(t)
	ctx := context.Background()
	insertRow(t, s, db, rowSpec{id: "x1", dir: "in", kind: "reply_human", profile: "p1", subject: "a", body: "devis svp", at: t0})
	insertRow(t, s, db, rowSpec{id: "x2", dir: "in", kind: "reply_human", profile: "p1", subject: "b", body: "bonjour", at: t0.Add(time.Minute)})
	n, err := s.SaveInterest(ctx, "ws1", []InterestResult{{ID: "x1", Label: "devis", Score: fp(85), Probs: map[string]float64{"devis": 1}, Model: "m-test"}})
	if err != nil || n != 1 {
		t.Fatalf("une ligne écrite attendue, reçu %d (%v)", n, err)
	}
	// Une seconde écriture du même id ne compte pas (course entre instances).
	if n, _ := s.SaveInterest(ctx, "ws1", []InterestResult{{ID: "x1", Label: "achat", Score: fp(100)}}); n != 0 {
		t.Fatalf("un message déjà classé ne doit pas être réécrit, reçu %d", n)
	}
	if err := s.MarkRefused(ctx, "ws1", "x2", 400); err != nil {
		t.Fatal(err)
	}
	var label sql.NullString
	var score sql.NullFloat64
	var model string
	db.QueryRow(`SELECT interest_label, interest_score, interest_model FROM veridian_mail_message WHERE id='x2'`).Scan(&label, &score, &model)
	if label.Valid || score.Valid || model != "refus:400" {
		t.Fatalf("refus attendu sans label ni score, motif refus:400 : label %v score %v motif %q", label, score, model)
	}
	if got, _ := s.PendingInterest(ctx, "ws1", 10); len(got) != 0 {
		t.Fatalf("file vide attendue, reste %v", ids(got))
	}
}

// Tri et filtres de mail.messages.list : sort=interest, interest_min, label, pagination par curseur.
// Mutant visé : ordre inversé (ASC) ou score NULL compté en tête.
func TestList_TriParIntéretEtFiltres(t *testing.T) {
	s, db := testStore(t)
	ctx := context.Background()
	insertRow(t, s, db, rowSpec{id: "achat", dir: "in", kind: "reply_human", profile: "p1", subject: "achat", body: "je prends", at: t0, label: "achat", score: fp(100), classified: true})
	insertRow(t, s, db, rowSpec{id: "rdv", dir: "in", kind: "reply_human", profile: "p1", subject: "rdv", body: "appelez-moi", at: t0.Add(time.Minute), label: "rdv", score: fp(95), classified: true})
	insertRow(t, s, db, rowSpec{id: "devis", dir: "in", kind: "reply_human", profile: "p1", subject: "devis", body: "combien", at: t0.Add(2 * time.Minute), label: "devis", score: fp(85), classified: true})
	insertRow(t, s, db, rowSpec{id: "refus", dir: "in", kind: "reply_human", profile: "p1", subject: "refus", body: "stop", at: t0.Add(3 * time.Minute), label: "pas_interesse", score: fp(0), classified: true})
	insertRow(t, s, db, rowSpec{id: "auto", dir: "in", kind: "reply_auto", profile: "p1", subject: "absence", body: "absent", at: t0.Add(4 * time.Minute), label: "auto_reponse", classified: true})
	insertRow(t, s, db, rowSpec{id: "attente", dir: "in", kind: "reply_human", profile: "p1", subject: "attente", body: "?", at: t0.Add(-time.Minute)})

	all, next, err := s.List(ctx, "ws1", Filter{Sort: "interest", Limit: 50})
	if err != nil || next != "" {
		t.Fatalf("liste : %v (suite %q)", err, next)
	}
	if want := "[achat rdv devis refus auto attente]"; fmt.Sprint(summaryIDs(all)) != want {
		t.Fatalf("tri par intérêt attendu %s, reçu %v", want, summaryIDs(all))
	}
	for _, m := range all {
		if m.ID == "auto" && (!m.InterestAuto || m.InterestScore != nil || m.InterestLabel != "auto_reponse") {
			t.Fatalf("auto-réponse : label auto_reponse, auto vrai, score nul attendus : %+v", m)
		}
		if m.ID == "achat" && (m.InterestScore == nil || *m.InterestScore != 100 || m.InterestModel != "m-test" || m.InterestAuto) {
			t.Fatalf("achat : score 100, modèle m-test attendus : %+v", m)
		}
	}

	min := 80.0
	hot, _, _ := s.List(ctx, "ws1", Filter{Sort: "interest", InterestMin: &min, Limit: 50})
	if want := "[achat rdv devis]"; fmt.Sprint(summaryIDs(hot)) != want {
		t.Fatalf("interest_min 80 attendu %s, reçu %v", want, summaryIDs(hot))
	}
	rdvDevis, _, _ := s.List(ctx, "ws1", Filter{Labels: []string{"rdv", "devis"}, Limit: 50})
	if len(rdvDevis) != 2 {
		t.Fatalf("label rdv,devis : 2 attendus, reçu %v", summaryIDs(rdvDevis))
	}

	// Pagination : deux par page, le curseur porte le score ; le troisième tour ne reprend rien.
	var pages []string
	cursor := ""
	for i := 0; i < 5; i++ {
		page, nxt, err := s.List(ctx, "ws1", Filter{Sort: "interest", Limit: 2, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, fmt.Sprint(summaryIDs(page)))
		if nxt == "" {
			break
		}
		cursor = nxt
	}
	if fmt.Sprint(pages) != "[[achat rdv] [devis refus] [auto attente]]" {
		t.Fatalf("pages attendues [[achat rdv] [devis refus] [auto attente]], reçu %v", pages)
	}
}

// mail.priorities : réponses humaines non traitées, hors auto-réponses, triées par score puis date ; filtres boîte et période.
// Mutants visés : auto-réponse classée chaude (filtre retiré), traitée remontée, copie remontée.
func TestPriorities_TriFiltresEtAutoReponses(t *testing.T) {
	s, db := testStore(t)
	ctx := context.Background()
	insertRow(t, s, db, rowSpec{id: "achat", dir: "in", kind: "reply_human", profile: "p1", subject: "commande", body: "je prends 10", at: t0, label: "achat", score: fp(100), classified: true})
	// Nature « other » : un auto-répondeur que le filtre de nature ne retient pas. Seul le label auto_reponse l'exclut.
	insertRow(t, s, db, rowSpec{id: "auto-chaud", dir: "in", kind: "other", profile: "p1", subject: "absence", body: "absent", at: t0.Add(time.Minute), label: "auto_reponse", classified: true})
	insertRow(t, s, db, rowSpec{id: "devis", dir: "in", kind: "reply_human", profile: "p1", subject: "tarif", body: "prix ?", at: t0.Add(2 * time.Minute), label: "devis", score: fp(85), classified: true})
	// Newsletter (nature other) : classée pas_interesse, jamais en priorité.
	insertRow(t, s, db, rowSpec{id: "newsletter", dir: "in", kind: "other", profile: "p1", subject: "offres", body: "promo", at: t0.Add(150 * time.Second), label: "pas_interesse", score: fp(0), classified: true})
	// Une newsletter n'est pas un entrant de prospect (fiche 105) : la règle la pose à FALSE, elle sort des priorités.
	if _, err := db.Exec(`UPDATE veridian_mail_message SET prospect = FALSE WHERE id = 'newsletter'`); err != nil {
		t.Fatal(err)
	}
	insertRow(t, s, db, rowSpec{id: "traite", dir: "in", kind: "reply_human", profile: "p1", subject: "deja", body: "ok", at: t0.Add(3 * time.Minute), handled: true, label: "rdv", score: fp(95), classified: true})
	insertRow(t, s, db, rowSpec{id: "copie", dir: "in", kind: "reply_human", profile: "p1", subject: "copie", body: "copie", at: t0.Add(4 * time.Minute), dup: "achat", label: "achat", score: fp(100), classified: true})
	insertRow(t, s, db, rowSpec{id: "refus", dir: "in", kind: "reply_human", profile: "p2", subject: "stop", body: "retirez-moi", at: t0.Add(5 * time.Minute), label: "pas_interesse", score: fp(0), classified: true})
	insertRow(t, s, db, rowSpec{id: "attente", dir: "in", kind: "reply_human", profile: "p2", subject: "?", body: "bonjour", at: t0.Add(6 * time.Minute)})

	got, next, err := s.Priorities(ctx, "ws1", PriorityFilter{Limit: 50})
	if err != nil || next != "" {
		t.Fatalf("priorités : %v (suite %q)", err, next)
	}
	if want := "[achat devis refus attente]"; fmt.Sprint(priorityIDs(got)) != want {
		t.Fatalf("priorités attendues %s, reçu %v", want, priorityIDs(got))
	}
	if got[0].Preview != "je prends 10" || got[0].Label != "achat" || got[0].Score == nil || *got[0].Score != 100 {
		t.Fatalf("ligne achat incomplète : %+v", got[0])
	}
	if got[3].Label != "" || got[3].Score != nil {
		t.Fatalf("en attente : sans label ni score attendus : %+v", got[3])
	}

	boite, _, _ := s.Priorities(ctx, "ws1", PriorityFilter{MailboxID: "p2", Limit: 50})
	if want := "[refus attente]"; fmt.Sprint(priorityIDs(boite)) != want {
		t.Fatalf("boîte p2 attendue %s, reçu %v", want, priorityIDs(boite))
	}
	depuis := t0.Add(90 * time.Second)
	periode, _, _ := s.Priorities(ctx, "ws1", PriorityFilter{Since: &depuis, Limit: 50})
	if want := "[devis refus attente]"; fmt.Sprint(priorityIDs(periode)) != want {
		t.Fatalf("depuis attendu %s, reçu %v", want, priorityIDs(periode))
	}

	p1, nx, _ := s.Priorities(ctx, "ws1", PriorityFilter{Limit: 1})
	if fmt.Sprint(priorityIDs(p1)) != "[achat]" || nx == "" {
		t.Fatalf("première page : achat et suite attendus, reçu %v (%q)", priorityIDs(p1), nx)
	}
	p2, _, _ := s.Priorities(ctx, "ws1", PriorityFilter{Limit: 50, Cursor: nx})
	if fmt.Sprint(priorityIDs(p2)) != "[devis refus attente]" {
		t.Fatalf("suite attendue [devis refus attente], reçu %v", priorityIDs(p2))
	}
}

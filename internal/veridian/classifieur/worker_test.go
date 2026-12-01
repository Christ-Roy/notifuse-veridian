package classifieur

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
)

// Faux service : chaque appel passe par fn ; calls garde la taille de chaque lot envoyé.
type fakeClassifier struct {
	mu    sync.Mutex
	fn    func(items []Item) ([]Result, error)
	calls []int
	ids   [][]string
}

func (f *fakeClassifier) Classify(_ context.Context, items []Item) ([]Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, len(items))
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	f.ids = append(f.ids, ids)
	f.mu.Unlock()
	return f.fn(items)
}

func (f *fakeClassifier) nCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// okFn classe tout en « achat ».
func okFn(items []Item) ([]Result, error) {
	out := make([]Result, len(items))
	for i, it := range items {
		s := 100.0
		out[i] = Result{ID: it.ID, Label: "achat", Score: &s, Probs: map[string]float64{"achat": 1}, Model: "m"}
	}
	return out, nil
}

// fakeStore : file en mémoire, dans l'ordre donné ; un élément sort dès qu'il est classé ou marqué.
type fakeStore struct {
	mu      sync.Mutex
	order   []string
	done    map[string]bool
	saved   []string
	refused map[string]int
}

func newFakeStore(ids ...string) *fakeStore {
	return &fakeStore{order: ids, done: map[string]bool{}, refused: map[string]int{}}
}

func (s *fakeStore) Workspaces(context.Context) ([]string, error) { return []string{"ws"}, nil }

func (s *fakeStore) PendingInterest(_ context.Context, _ string, limit int) ([]mailbox.InterestItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mailbox.InterestItem
	for _, id := range s.order {
		if !s.done[id] {
			out = append(out, mailbox.InterestItem{ID: id, Subject: "s", Text: "t"})
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

func (s *fakeStore) SaveInterest(_ context.Context, _ string, res []mailbox.InterestResult) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range res {
		s.done[r.ID] = true
		s.saved = append(s.saved, r.ID)
	}
	return int64(len(res)), nil
}

func (s *fakeStore) MarkRefused(_ context.Context, _ string, id string, code int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.done[id] = true
	s.refused[id] = code
	return nil
}

func (s *fakeStore) OldestPendingInterest(context.Context, string) (*time.Time, error) {
	return nil, nil
}

func (s *fakeStore) pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, id := range s.order {
		if !s.done[id] {
			n++
		}
	}
	return n
}

func newWorker(fc *fakeClassifier, st *fakeStore) *Worker {
	return &Worker{
		Client: fc, Store: st, Breaker: &Breaker{Seuil: 3, Base: time.Hour, Max: time.Hour},
		Metrics: NewMetrics(), Batch: MaxBatch, BatchesPerPass: 4, Pause: time.Nanosecond, Idle: time.Millisecond,
	}
}

func ids(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("m%03d", i)
	}
	return out
}

func TestWorker_ClasseLesLotsDansLOrdre(t *testing.T) {
	st := newFakeStore(ids(5)...)
	fc := &fakeClassifier{fn: okFn}
	w := newWorker(fc, st)
	w.Batch = 2
	w.BatchesPerPass = 10
	if n := w.Pass(context.Background()); n != 5 {
		t.Fatalf("5 classés attendus, reçu %d", n)
	}
	if fmt.Sprint(fc.calls) != "[2 2 1]" {
		t.Fatalf("lots attendus [2 2 1], reçu %v", fc.calls)
	}
	if st.pending() != 0 {
		t.Fatalf("file vide attendue, reste %d", st.pending())
	}
}

// Mutant visé : un worker non borné (ignore BatchesPerPass) classerait les 100 d'un coup.
func TestWorker_DebitBorneParPasse(t *testing.T) {
	st := newFakeStore(ids(100)...)
	fc := &fakeClassifier{fn: okFn}
	w := newWorker(fc, st)
	w.BatchesPerPass = 2
	if n := w.Pass(context.Background()); n != 64 {
		t.Fatalf("2 lots de 32 attendus (64), reçu %d", n)
	}
	if st.pending() != 36 {
		t.Fatalf("36 restants attendus, reste %d", st.pending())
	}
}

// Panne : rien n'est marqué, la passe s'arrête ; au retour du service, la file reprend sans perte.
func TestWorker_PanneNeMarquePasEtReprise(t *testing.T) {
	st := newFakeStore(ids(5)...)
	down := true
	fc := &fakeClassifier{fn: func(items []Item) ([]Result, error) {
		if down {
			return nil, fmt.Errorf("%w: HTTP 503", ErrMuet)
		}
		return okFn(items)
	}}
	w := newWorker(fc, st)
	if n := w.Pass(context.Background()); n != 0 {
		t.Fatalf("panne : 0 classé attendu, reçu %d", n)
	}
	if len(st.refused) != 0 || st.pending() != 5 {
		t.Fatalf("panne : rien ne doit être marqué (refus %d, reste %d)", len(st.refused), st.pending())
	}
	down = false
	if n := w.Pass(context.Background()); n != 5 || st.pending() != 0 {
		t.Fatalf("reprise : 5 classés et file vide attendus, reçu %d, reste %d", n, st.pending())
	}
}

// Configuration (401) : comme une panne, rien n'est marqué. Mutant visé : traiter 401 comme refus marquerait tout.
func TestWorker_401NeMarquePas(t *testing.T) {
	st := newFakeStore(ids(4)...)
	fc := &fakeClassifier{fn: func([]Item) ([]Result, error) {
		return nil, &HTTPStatusError{Status: 401, Kind: ErrConfig}
	}}
	w := newWorker(fc, st)
	if n := w.Pass(context.Background()); n != 0 {
		t.Fatalf("401 : 0 attendu, reçu %d", n)
	}
	if len(st.refused) != 0 || st.pending() != 4 {
		t.Fatalf("401 : aucun marquage attendu (refus %d, reste %d)", len(st.refused), st.pending())
	}
	if fc.nCalls() != 1 {
		t.Fatalf("401 : la passe doit s'arrêter après un appel, %d appels", fc.nCalls())
	}
}

// Élément toxique (400) : le lot est coupé jusqu'à l'élément seul, qui est marqué ; les autres sont classés.
// Mutant visé : sans découpage, le lot entier serait marqué ou bloquerait la file.
func TestWorker_400ElementToxiqueIsoleEtMarque(t *testing.T) {
	st := newFakeStore("a", "b", "c", "d")
	fc := &fakeClassifier{fn: func(items []Item) ([]Result, error) {
		for _, it := range items {
			if it.ID == "b" {
				return nil, &HTTPStatusError{Status: 400, Kind: ErrRefus}
			}
		}
		return okFn(items)
	}}
	w := newWorker(fc, st)
	w.Batch = 4
	w.BatchesPerPass = 1
	w.Pass(context.Background())
	if st.refused["b"] != 400 || len(st.refused) != 1 {
		t.Fatalf("b seul doit être marqué refus:400, reçu %v", st.refused)
	}
	if fmt.Sprint(st.saved) != "[a c d]" {
		t.Fatalf("a, c, d classés attendus, reçu %v", st.saved)
	}
	if st.pending() != 0 {
		t.Fatalf("la file doit avancer, reste %d", st.pending())
	}
	if w.Breaker.Pauses() != 0 {
		t.Fatal("un refus de contenu n'ouvre pas le disjoncteur")
	}
}

// 413 se traite comme 400 (contenu trop gros pour le lot).
func TestWorker_413ToxiqueMarqueAvecSonCode(t *testing.T) {
	st := newFakeStore("a", "b")
	fc := &fakeClassifier{fn: func(items []Item) ([]Result, error) {
		for _, it := range items {
			if it.ID == "a" {
				return nil, &HTTPStatusError{Status: 413, Kind: ErrRefus}
			}
		}
		return okFn(items)
	}}
	w := newWorker(fc, st)
	w.BatchesPerPass = 1
	w.Pass(context.Background())
	if st.refused["a"] != 413 || st.pending() != 0 {
		t.Fatalf("a marqué refus:413 attendu, reçu %v, reste %d", st.refused, st.pending())
	}
}

// Garde : un service qui refuse tout (erreur de forme, pas un message isolé) ne marque pas l'historique entier.
func TestWorker_RefusEnSerieMetLEspaceEnPause(t *testing.T) {
	const n = 30
	st := newFakeStore(ids(n)...)
	fc := &fakeClassifier{fn: func([]Item) ([]Result, error) {
		return nil, &HTTPStatusError{Status: 400, Kind: ErrRefus}
	}}
	w := newWorker(fc, st)
	w.Batch = MaxBatch
	w.BatchesPerPass = 4
	w.Pass(context.Background())
	if len(st.refused) != MaxRefusConsecutifs {
		t.Fatalf("marquage plafonné à %d, reçu %d", MaxRefusConsecutifs, len(st.refused))
	}
	if open, _ := w.Breaker.Ouvert(); !open {
		t.Fatal("trop de refus d'affilée : l'espace doit être en pause")
	}
	if st.pending() != n-MaxRefusConsecutifs {
		t.Fatalf("le reste doit attendre, reste %d", st.pending())
	}
}

// Leader seulement : un exemplaire suiveur n'appelle jamais le service.
func TestWorker_LeaderSeulement(t *testing.T) {
	st := newFakeStore(ids(3)...)
	fc := &fakeClassifier{fn: okFn}
	w := newWorker(fc, st)
	w.Leads = func() bool { return false }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	w.Run(ctx)
	if fc.nCalls() != 0 || st.pending() != 3 {
		t.Fatalf("suiveur : aucun appel attendu (appels %d, reste %d)", fc.nCalls(), st.pending())
	}
}

// Ordre : le worker transmet les éléments dans l'ordre que lui rend la file (plus récent d'abord côté SQL).
func TestWorker_OrdreDeLaFile(t *testing.T) {
	st := newFakeStore("recent", "milieu", "ancien")
	fc := &fakeClassifier{fn: okFn}
	w := newWorker(fc, st)
	w.Batch = 3
	w.Pass(context.Background())
	if len(fc.ids) != 1 || fmt.Sprint(fc.ids[0]) != "[recent milieu ancien]" {
		t.Fatalf("ordre transmis altéré : %v", fc.ids)
	}
}

var _ = errors.New

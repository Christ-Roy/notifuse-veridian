package classifieur

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// MaxRefusConsecutifs : au-delà de ce nombre d'éléments refusés seuls d'affilée, on suppose une erreur de forme (pas un
// message isolé) : l'espace est mis en pause au lieu de marquer tout l'historique.
const MaxRefusConsecutifs = 20

// Classifier : ce que le worker demande au service (le *Client en production, un faux en test).
type Classifier interface {
	Classify(ctx context.Context, items []Item) ([]Result, error)
}

// Store : ce que le worker lit et écrit dans chaque espace (adaptateur sur la boîte, module.go).
type Store interface {
	Workspaces(ctx context.Context) ([]string, error)
	PendingInterest(ctx context.Context, ws string, limit int) ([]mailbox.InterestItem, error)
	SaveInterest(ctx context.Context, ws string, res []mailbox.InterestResult) (int64, error)
	MarkRefused(ctx context.Context, ws, id string, code int) error
	OldestPendingInterest(ctx context.Context, ws string) (*time.Time, error)
}

// Worker : boucle de l'exemplaire leader (fiche 104). Il prend les réponses non classées de chaque espace, de la plus
// récente à la plus ancienne, par lots de Batch, au plus BatchesPerPass lots par espace et par passe, avec une pause
// Pause entre deux lots : le débit est borné, l'historique se rattrape au fil de l'eau.
//
// Trois sortes d'échec, trois traitements :
//   - 400 ou 413 (refus du contenu) : le lot est coupé en deux jusqu'à l'élément seul ; un élément refusé seul est
//     marqué refus:<code> et sort de la file. Un refus n'arrête rien d'autre.
//   - 401, 403, autre 4xx (configuration) : rien n'est marqué, l'espace attend (disjoncteur, backoff).
//   - 5xx, 429, réseau, réponse illisible (panne) : rien n'est marqué, l'espace attend (disjoncteur, backoff).
//
// Rien ici n'est sur le chemin de réception : un mail arrive sans attendre le service.
type Worker struct {
	Client  Classifier
	Store   Store
	Breaker *Breaker
	Metrics *Metrics
	Log     logger.Logger
	// Leads : vrai seulement sur l'exemplaire qui mène (leader.Gate). Nil = toujours.
	Leads func() bool

	Batch          int           // 32
	BatchesPerPass int           // 4
	Pause          time.Duration // entre deux lots : 1 s
	Idle           time.Duration // quand rien n'attend : 5 s
	RetardEvery    time.Duration // mesure du plus ancien non classé : 60 s
	Now            func() time.Time

	mu         sync.Mutex
	nextRetard time.Time
	refusCons  int // éléments refusés seuls d'affilée (remis à zéro à chaque succès)
}

func (w *Worker) defaults() {
	if w.Batch <= 0 || w.Batch > MaxBatch {
		w.Batch = MaxBatch
	}
	if w.BatchesPerPass <= 0 {
		w.BatchesPerPass = 4
	}
	if w.Pause <= 0 {
		w.Pause = time.Second
	}
	if w.Idle <= 0 {
		w.Idle = 5 * time.Second
	}
	if w.RetardEvery <= 0 {
		w.RetardEvery = time.Minute
	}
	if w.Breaker == nil {
		w.Breaker = &Breaker{}
	}
	if w.Metrics == nil {
		w.Metrics = NewMetrics()
	}
}

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// Run tourne jusqu'à l'annulation de ctx.
func (w *Worker) Run(ctx context.Context) {
	w.defaults()
	for {
		if ctx.Err() != nil {
			return
		}
		wait := w.Idle
		if w.Leads != nil && !w.Leads() {
			w.Metrics.SetLeader(false)
		} else {
			w.Metrics.SetLeader(true)
			if open, until := w.Breaker.Ouvert(); open {
				wait = until.Sub(w.now())
			} else if n := w.Pass(ctx); n > 0 {
				wait = w.Pause
			}
		}
		if wait <= 0 {
			wait = w.Pause
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Pass fait une passe sur tous les espaces et rend le nombre de réponses classées ou marquées. Une panne ou une erreur de
// configuration arrête la passe ; un refus isolé n'arrête rien.
func (w *Worker) Pass(ctx context.Context) int {
	w.defaults()
	w.Metrics.Pass()
	wss, err := w.Store.Workspaces(ctx)
	if err != nil {
		w.logErr("lecture des espaces", err)
		return 0
	}
	total := 0
	for _, ws := range wss {
		if ctx.Err() != nil {
			return total
		}
		n, stop := w.passWorkspace(ctx, ws)
		total += n
		w.retard(ctx, ws)
		if stop {
			return total
		}
	}
	return total
}

// passWorkspace traite jusqu'à BatchesPerPass lots d'un espace. stop = panne ou configuration : inutile de continuer.
func (w *Worker) passWorkspace(ctx context.Context, ws string) (int, bool) {
	done := 0
	for b := 0; b < w.BatchesPerPass; b++ {
		items, err := w.Store.PendingInterest(ctx, ws, w.Batch)
		if err != nil {
			w.logErr("lecture des réponses à classer", err, "workspace_id", ws)
			return done, false
		}
		if len(items) == 0 {
			return done, false
		}
		n, stop := w.classify(ctx, ws, items)
		done += n
		if stop || ctx.Err() != nil {
			return done, stop
		}
		if b+1 < w.BatchesPerPass {
			select {
			case <-ctx.Done():
				return done, false
			case <-time.After(w.Pause):
			}
		}
	}
	return done, false
}

// classify envoie un lot. Rend le nombre d'éléments traités (classés ou marqués refusés) et stop = panne ou configuration.
func (w *Worker) classify(ctx context.Context, ws string, items []mailbox.InterestItem) (int, bool) {
	in := make([]Item, len(items))
	for i, it := range items {
		in[i] = Item{ID: it.ID, Subject: it.Subject, Text: it.Text}
	}
	t0 := w.now()
	res, err := w.Client.Classify(ctx, in)
	w.Metrics.Latency(w.now().Sub(t0))
	if err == nil {
		w.Breaker.Succes()
		w.refusCons = 0
		out := make([]mailbox.InterestResult, len(res))
		for i, r := range res {
			out[i] = mailbox.InterestResult{ID: r.ID, Label: r.Label, Score: r.Score, Probs: r.Probs, Model: r.Model}
		}
		n, serr := w.Store.SaveInterest(ctx, ws, out)
		if serr != nil {
			w.logErr("écriture de l'intérêt", serr, "workspace_id", ws)
			return 0, true
		}
		w.Metrics.Classes(int(n))
		return int(n), false
	}

	if errors.Is(err, ErrRefus) {
		// Toxique : on coupe jusqu'à trouver l'élément seul, puis on le marque.
		if len(items) > 1 {
			mid := len(items) / 2
			a, sa := w.classify(ctx, ws, items[:mid])
			if sa {
				return a, true
			}
			b, sb := w.classify(ctx, ws, items[mid:])
			return a + b, sb
		}
		w.refusCons++
		if w.refusCons > MaxRefusConsecutifs {
			w.Metrics.Pause(w.Breaker.Ouvre())
			w.logErr("trop de refus d'affilée, espace en pause sans marquage", err, "workspace_id", ws)
			return 0, true
		}
		code := StatusOf(err)
		if merr := w.Store.MarkRefused(ctx, ws, items[0].ID, code); merr != nil {
			w.logErr("marquage d'un refus", merr, "workspace_id", ws)
			return 0, true
		}
		w.Metrics.Refus(1)
		w.logErr("élément refusé par le service, marqué et sorti de la file", err, "workspace_id", ws, "message_id", items[0].ID)
		return 1, false
	}

	// Configuration ou panne : rien n'est marqué, l'espace attend.
	if errors.Is(err, ErrConfig) {
		w.Metrics.Echec()
		w.logErr("service classifieur mal configuré, reprise plus tard", err, "workspace_id", ws)
	} else {
		w.Metrics.Echec()
		w.logErr("service classifieur muet, reprise plus tard", err, "workspace_id", ws)
	}
	w.Metrics.Pause(w.Breaker.Echec())
	return 0, true
}

// retard mesure l'âge du plus ancien non classé, au plus une fois par RetardEvery et par espace.
func (w *Worker) retard(ctx context.Context, ws string) {
	w.mu.Lock()
	if w.now().Before(w.nextRetard) {
		w.mu.Unlock()
		return
	}
	w.nextRetard = w.now().Add(w.RetardEvery)
	w.mu.Unlock()
	t, err := w.Store.OldestPendingInterest(ctx, ws)
	if err != nil {
		return
	}
	var age time.Duration
	if t != nil {
		age = w.now().Sub(*t)
	}
	w.Metrics.Retard(age)
}

func (w *Worker) logErr(msg string, err error, kv ...any) {
	if w.Log == nil {
		return
	}
	l := w.Log.WithField("error", fmt.Sprint(err))
	for i := 0; i+1 < len(kv); i += 2 {
		l = l.WithField(fmt.Sprint(kv[i]), kv[i+1])
	}
	l.Error("Intérêt des réponses : " + msg)
}

package queue

import (
	"os"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Équité entre clients dans la file d'envoi (fiche 119, demande de la parente du 01/01/2027).
//
// La boucle de l'amont avance par tours : cinq espaces à la fois, et le tour suivant attend que TOUS aient fini. Un lot peut durer 45 secondes
// (il respecte le débit de sa boîte) : pendant ce temps, les mails d'un petit client ne partent pas, et cinq gros clients arrêtent tout le monde.
// Ici, chaque espace avance à son pas :
//   - un espace déjà en cours n'est jamais repris en double : ses mails et ses plafonds restent traités par un seul fil, comme avant ;
//   - un espace qui dure plus de veridianQuickSlot rend sa place, et continue. Les suivants n'attendent plus son lot.
// Rien ne change pour un espace donné : même lot, même ordre, mêmes portes, même débit.

const (
	// veridianQuickSlot : le temps d'un dépilage ordinaire. Au-delà, l'espace envoie : il ne doit plus retenir les autres.
	veridianQuickSlot = 250 * time.Millisecond
	// veridianSlowMax borne les espaces qui envoient en même temps (mémoire, connexions). Atteint : on revient à l'attente de l'amont.
	veridianSlowMax = 64
	// veridianRoundsEnv = "lot" : retour à la boucle de l'amont.
	veridianRoundsEnv = "VERIDIAN_QUEUE_ROUNDS"
)

type veridianRounds struct {
	mu    sync.Mutex
	busy  map[string]bool
	wg    sync.WaitGroup
	quick chan struct{}
	slow  chan struct{}
}

func (r *veridianRounds) take(ws string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.busy[ws] {
		return false
	}
	r.busy[ws] = true
	return true
}

func (r *veridianRounds) release(ws string) {
	r.mu.Lock()
	delete(r.busy, ws)
	r.mu.Unlock()
}

// veridianLoop remplace processLoop. L'arrêt attend les envois en cours, comme avant.
func (w *EmailQueueWorker) veridianLoop() {
	if os.Getenv(veridianRoundsEnv) == "lot" {
		w.processLoop()
		return
	}
	defer w.wg.Done()
	r := &veridianRounds{busy: map[string]bool{}, quick: make(chan struct{}, max(1, w.config.WorkerCount)), slow: make(chan struct{}, veridianSlowMax)}
	defer r.wg.Wait()
	ticker := time.NewTicker(w.config.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-ticker.C:
			w.veridianRound(r)
		}
	}
}

func (w *EmailQueueWorker) veridianRound(r *veridianRounds) {
	workspaces, err := w.workspaceRepo.List(w.ctx)
	if err != nil {
		w.logger.WithField("error", err.Error()).Error("Failed to list workspaces")
		return
	}
	for _, ws := range workspaces {
		if !r.take(ws.ID) {
			continue // son lot précédent n'est pas fini
		}
		select {
		case <-w.ctx.Done():
			r.release(ws.ID)
			return
		case r.quick <- struct{}{}:
		}
		r.wg.Add(1)
		go w.veridianServe(r, ws)
	}
}

func (w *EmailQueueWorker) veridianServe(r *veridianRounds, ws *domain.Workspace) {
	defer r.wg.Done()
	defer r.release(ws.ID)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.processWorkspace(ws)
	}()
	t := time.NewTimer(veridianQuickSlot)
	defer t.Stop()
	select {
	case <-done:
		<-r.quick
		return
	case <-t.C:
	}
	select {
	case r.slow <- struct{}{}:
		<-r.quick
		<-done
		<-r.slow
	case <-done: // trop d'espaces envoient déjà : celui-ci a gardé sa place jusqu'au bout
		<-r.quick
	}
}

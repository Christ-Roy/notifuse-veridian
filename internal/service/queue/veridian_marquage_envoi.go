package queue

import (
	"context"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Après un envoi réussi, la ligne doit être marquée envoyée. Sinon, la reprise d'une ligne restée « processing » (deux
// minutes) renverrait le mail : un second mail. Ce fichier tient trois garanties, toutes bornées.
//
//  1. Envoi en vol : le SMTP reçoit un contexte qui garde ses valeurs et ne s'annule que veridianGraceEnvoi APRÈS l'arrêt
//     demandé. Un envoi commencé avant l'arrêt peut donc finir ; un envoi pas encore commencé s'abandonne à l'arrêt comme avant.
//  2. Écritures après envoi (marquage, historique, boîte unifiée, automation) : contexte détaché de l'arrêt, chacune bornée
//     par veridianDelaiEcriture (arrêt) ou veridianDelaiEcritureOrd (en service). Le marquage essaie plusieurs fois (veridianMarqueEssais), attente doublée.
//  3. Base coupée au-delà du budget : l'identifiant de la ligne reste en mémoire du processus (souvenir, borné en nombre et
//     en durée). Sa reprise ne renvoie pas le mail : elle fait le marquage, l'historique et l'automation, une seule fois.
//     LIMITE : un processus tué pendant la coupure perd ce souvenir ; la ligne peut alors repartir. Aucune clé n'existe
//     chez le fournisseur pour l'éviter.
//
// Budget au pire après un arrêt : grace (20 s) + marquage (3 × 3 s + 1 s + 2 s) + deux écritures (2 × 3 s) = 38 s, sous les
// 60 s du conteneur (arretMax) et laissant de la marge au serveur HTTP et à la fermeture de la base. Les variables ne
// changent qu'en test.
var (
	veridianMarqueEssais     = 3
	veridianMarqueDelaiEssai = 3 * time.Second
	veridianMarqueAttente    = time.Second      // doublée à chaque essai
	veridianDelaiEcriture    = 3 * time.Second  // pendant un arrêt
	veridianDelaiEcritureOrd = 30 * time.Second // en service : une base lente ne fait pas perdre l'historique d'un mail parti
	veridianGraceEnvoi       = 20 * time.Second
	veridianSouvenirMax      = 10000
	veridianSouvenirDuree    = 24 * time.Hour // une ligne reprise peut attendre des heures (plafond du jour, fenêtre d'envoi)
)

// marqueurEnvoi : ce que le marquage demande à la file (EmailQueueRepository.MarkAsSent).
type marqueurEnvoi interface {
	MarkAsSent(ctx context.Context, workspaceID string, id string) error
}

// veridianMarquerEnvoye marque la ligne envoyée. Rend nil au premier succès. Si tout échoue : le souvenir est posé, le
// journal reçoit marquage_apres_envoi=echec, et l'erreur est rendue.
func veridianMarquerEnvoye(ctx context.Context, file marqueurEnvoi, workspaceID, entryID string, journal logger.Logger) error {
	detache := context.WithoutCancel(ctx)
	attente := veridianMarqueAttente
	var err error
	for essai := 1; essai <= veridianMarqueEssais; essai++ {
		c, annule := context.WithTimeout(detache, veridianMarqueDelaiEssai)
		err = file.MarkAsSent(c, workspaceID, entryID)
		annule()
		if err == nil {
			return nil
		}
		if essai < veridianMarqueEssais {
			time.Sleep(attente)
			attente *= 2
		}
	}
	veridianSouvenirEnvoi(entryID)
	journal.WithFields(map[string]interface{}{
		"entry_id":             entryID,
		"workspace_id":         workspaceID,
		"marquage_apres_envoi": "echec",
		"essais":               veridianMarqueEssais,
		"error":                err.Error(),
	}).Error("mail envoyé mais ligne non marquée envoyée : le souvenir en mémoire la couvre jusqu'à la reprise")
	return err
}

// veridianContexteEnvoi : contexte du SMTP. Garde les valeurs de arret, ne s'annule qu'après veridianGraceEnvoi suivant
// l'arrêt. Le cancel rendu libère la minuterie et la surveillance de l'arrêt, sans fuite.
func veridianContexteEnvoi(arret context.Context) (context.Context, context.CancelFunc) {
	c, annule := context.WithCancel(context.WithoutCancel(arret))
	var mu sync.Mutex
	var minuterie *time.Timer
	surveillance := context.AfterFunc(arret, func() {
		mu.Lock()
		defer mu.Unlock()
		minuterie = time.AfterFunc(veridianGraceEnvoi, annule)
	})
	return c, func() {
		surveillance()
		mu.Lock()
		if minuterie != nil {
			minuterie.Stop()
		}
		mu.Unlock()
		annule()
	}
}

// veridianContexteEcriture : contexte d'une écriture après envoi : détaché de l'arrêt, et borné court si l'arrêt est demandé.
func veridianContexteEcriture(arret context.Context) (context.Context, context.CancelFunc) {
	delai := veridianDelaiEcritureOrd
	if arret.Err() != nil {
		delai = veridianDelaiEcriture
	}
	return context.WithTimeout(context.WithoutCancel(arret), delai)
}

// veridianEnvoyer exécute l'envoi sous la garde d'arrêt. Si la ligne est dans le souvenir (le mail est déjà parti), il
// n'y a PAS de second envoi : seules les écritures d'après envoi sont refaites.
func (w *EmailQueueWorker) veridianEnvoyer(workspace *domain.Workspace, entry *domain.EmailQueueEntry, envoi func(ctx context.Context) error) error {
	if veridianEnvoiDejaFait(entry.ID) {
		w.veridianFinEnvoi(workspace, entry)
		return nil
	}
	c, annule := veridianContexteEnvoi(w.ctx)
	defer annule()
	if err := envoi(c); err != nil {
		return err
	}
	w.veridianFinEnvoi(workspace, entry)
	return nil
}

// veridianFinEnvoi : marquage, puis historique, boîte unifiée et automation. Si le marquage échoue, rien d'autre n'est
// écrit : la reprise (souvenir) fera l'ensemble une seule fois, pour que l'automation ne soit pas prévenue deux fois.
func (w *EmailQueueWorker) veridianFinEnvoi(workspace *domain.Workspace, entry *domain.EmailQueueEntry) {
	if err := veridianMarquerEnvoye(w.ctx, w.queueRepo, workspace.ID, entry.ID, w.logger); err != nil {
		return
	}
	veridianSouvenirOublier(entry.ID)
	c, annule := veridianContexteEcriture(w.ctx)
	defer annule()
	w.upsertMessageHistory(c, workspace.ID, workspace.Settings.SecretKey, entry, nil)
	veridianObserveSent(workspace, entry) // boîte unifiée (L1) : rendu exact du mail parti
	if w.onEmailSent != nil {
		w.onEmailSent(workspace.ID, entry.SourceType, entry.SourceID, entry.ContactEmail, entry.MessageID)
	}
}

// Souvenir des envois dont le marquage a échoué au-delà du budget (processus seulement, voir la limite en tête de fichier).
type veridianSouvenirs struct {
	mu   sync.Mutex
	pars map[string]time.Time
}

var veridianSouvenirEnvois = &veridianSouvenirs{pars: map[string]time.Time{}}

func veridianSouvenirEnvoi(id string) {
	s := veridianSouvenirEnvois
	s.mu.Lock()
	defer s.mu.Unlock()
	maintenant := time.Now()
	for k, t := range s.pars {
		if maintenant.Sub(t) > veridianSouvenirDuree {
			delete(s.pars, k)
		}
	}
	for len(s.pars) >= veridianSouvenirMax {
		var plusVieux string
		var plusVieuxT time.Time
		for k, t := range s.pars {
			if plusVieux == "" || t.Before(plusVieuxT) {
				plusVieux, plusVieuxT = k, t
			}
		}
		delete(s.pars, plusVieux)
	}
	s.pars[id] = maintenant
}

func veridianEnvoiDejaFait(id string) bool {
	s := veridianSouvenirEnvois
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.pars[id]
	if !ok {
		return false
	}
	if time.Since(t) > veridianSouvenirDuree {
		delete(s.pars, id)
		return false
	}
	return true
}

func veridianSouvenirOublier(id string) {
	s := veridianSouvenirEnvois
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pars, id)
}

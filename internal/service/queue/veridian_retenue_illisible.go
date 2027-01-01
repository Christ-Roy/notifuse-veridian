package queue

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Retenue des relances quand la boîte des réponses est illisible (01/01/2027, fiche 134). Éteinte par défaut : VERIDIAN_RETENUE_ILLISIBLE=on
// l'allume, et le propriétaire du produit n'a pas encore tranché.
//
// Règle, en une phrase : une boîte qui attend son rattrapage retient les relances, sauf pendant la première heure d'un refus encore en cours.
//
// L'attente est une ligne durable par boîte (veridian_box_catch_up, V114) : posée au premier refus, effacée seulement par un cycle « rattrapé »
// (veridian_imap_poller.go). Ni un redémarrage, ni un changement de chef, ni un nouveau mot de passe ne la remettent à zéro.
//
// Quand une personne répond, Mail ne lui écrit plus, parce que Mail lit la boîte. Si le serveur refuse la lecture, la réponse reste
// inconnue et la relance part : 14 personnes relancées du 14/11 au 28/12, 51 relances retenues à la main le 01/01/2027.
//
// Une RELANCE (ni premier contact, ni service, ni écrit à la main) est retenue si la boîte où arrivent les réponses au PREMIER mail de
// cette personne attend son rattrapage et répond à la règle ci-dessus. Retenir = reporter : aucun essai usé, personne ne change d'étape,
// et la garde passe AVANT le choix de l'expéditeur de repli : pas de changement d'adresse pendant la retenue.
//
// « Rattrapé » = un cycle de relève de la boîte a examiné toute sa fenêtre (ou la fenêtre tronquée, sans rien de neuf dans ce que Mail lit),
// rien de neuf ne reste, tout le lot est acquitté (veridian_imap_poller.go, pollBox). Une coupure brève, une mesure absente ou une lecture
// de base en échec ne retiennent rien.

const (
	veridianRetenueIllisibleEnv = "VERIDIAN_RETENUE_ILLISIBLE"
	// veridianRetenueRefusedAfter : un refus plus court, encore en cours, ne retient rien.
	veridianRetenueRefusedAfter = time.Hour
	// veridianRetenueRetry : délai de réexamen d'une relance retenue.
	veridianRetenueRetry = time.Minute
	// veridianRetenueCacheTTL : une lecture de l'espace sert une minute au plus (coût : une lecture par espace, pas par mail).
	veridianRetenueCacheTTL = time.Minute
)

type veridianRetenueReaders struct {
	catchUp domain.VeridianBoxCatchUpStore
	syncs   domain.VeridianInboxSyncReader
}

type veridianRetenueHolder struct{ r *veridianRetenueReaders }

var retenueReaders atomic.Pointer[veridianRetenueHolder]

// SetVeridianRetenueIllisible branche (ou retire, avec nil) les lectures de la retenue. Sans elles, la garde ne retient rien.
func SetVeridianRetenueIllisible(catchUp domain.VeridianBoxCatchUpStore, syncs domain.VeridianInboxSyncReader) {
	if catchUp == nil || syncs == nil {
		retenueReaders.Store(nil)
		return
	}
	retenueReaders.Store(&veridianRetenueHolder{r: &veridianRetenueReaders{catchUp: catchUp, syncs: syncs}})
}

// veridianRetenueIllisibleOn : le réglage d'activation. Éteint sauf « on ».
func veridianRetenueIllisibleOn() bool {
	return strings.ToLower(strings.TrimSpace(os.Getenv(veridianRetenueIllisibleEnv))) == "on"
}

// veridianRetenueInput : ce que la garde sait de la relance et de sa boîte de réponses.
type veridianRetenueInput struct {
	Follow   bool      // relance d'une automation (ni premier contact, ni service, ni écrit à la main)
	Anchored bool      // premier mail retrouvé, avec une boîte de réponses lue
	Pending  bool      // la boîte attend son rattrapage (ligne durable)
	Since    time.Time // depuis quand elle attend (premier refus, fixe jusqu'au rattrapage)
	Reading  string    // état de lecture de la boîte (domain.VeridianInboxReading*)
	Now      time.Time
}

// veridianRetenueHolds décide la retenue : attente de rattrapage, sauf un refus encore en cours depuis moins d'une heure.
// Fonction pure.
func veridianRetenueHolds(in veridianRetenueInput) (string, bool) {
	if !in.Follow || !in.Anchored || !in.Pending {
		return "", false
	}
	if in.Reading == domain.VeridianInboxReadingRefused {
		if in.Now.Sub(in.Since) > veridianRetenueRefusedAfter {
			return "refus du mot de passe depuis plus d'une heure", true
		}
		return "", false
	}
	// Lisible, mot de passe tout juste changé (« checking »), injoignable après un refus : dans tous ces cas, des réponses arrivées pendant
	// le refus n'ont pas encore été lues. Sans cela, la saisie d'un nouveau mot de passe libérait les relances avant le rattrapage.
	return "réponses arrivées pendant le refus pas encore rattrapées", true
}

// veridianReplyBoxOf rend la boîte de réponses liée au profil du J0, lisible par Mail. nil si aucune boîte n'est configurée.
func veridianReplyBoxOf(workspace *domain.Workspace, profileID string) *domain.Integration {
	profile := workspace.GetIntegrationByID(profileID)
	if profile == nil || profile.EmailProvider.VeridianReturnIMAPIntegrationID == "" {
		return nil
	}
	box := workspace.GetIntegrationByID(profile.EmailProvider.VeridianReturnIMAPIntegrationID)
	if box == nil || box.Type != domain.IntegrationTypeIMAP || box.IMAPSettings == nil {
		return nil
	}
	return box
}

// veridianRetenueSnapshot : les lectures d'un espace, gardées une minute au plus.
type veridianRetenueSnapshot struct {
	at       time.Time
	syncs    map[string]domain.VeridianInboxSync
	awaiting map[string]time.Time
}

var retenueCache = struct {
	sync.Mutex
	byWorkspace map[string]veridianRetenueSnapshot
}{byWorkspace: map[string]veridianRetenueSnapshot{}}

// veridianRetenueReadSpace rend les lectures de l'espace, reprises du cache si elles ont moins d'une minute. La lecture en base se fait
// HORS du verrou : une base lente d'un espace ne bloque pas les autres. Deux lectures simultanées d'un même espace restent possibles (coût
// d'une lecture de plus, sans effet sur le résultat).
func veridianRetenueReadSpace(ctx context.Context, r *veridianRetenueReaders, workspaceID string, now time.Time) (veridianRetenueSnapshot, error) {
	retenueCache.Lock()
	snap, ok := retenueCache.byWorkspace[workspaceID]
	retenueCache.Unlock()
	if ok && now.Sub(snap.at) < veridianRetenueCacheTTL {
		return snap, nil
	}
	syncs, err := r.syncs.InboxSyncs(ctx, workspaceID)
	if err != nil {
		return veridianRetenueSnapshot{}, err
	}
	awaiting, err := r.catchUp.BoxesAwaitingCatchUp(ctx, workspaceID)
	if err != nil {
		return veridianRetenueSnapshot{}, err
	}
	snap = veridianRetenueSnapshot{at: now, syncs: syncs, awaiting: awaiting}
	retenueCache.Lock()
	retenueCache.byWorkspace[workspaceID] = snap
	retenueCache.Unlock()
	return snap, nil
}

// veridianRetenueIllisibleGate rend false (et reporte la relance) quand elle doit attendre. Placée dans Pre, avant la sélection de
// l'expéditeur : aucun essai n'est usé et aucun expéditeur de repli n'est choisi pendant la retenue. Toute lecture en échec laisse partir.
// Ordre : réglage et état de l'espace d'abord (une minute de cache) ; si aucune boîte n'attend, sortie immédiate, sans lire ni l'automation
// ni l'historique.
func (w *EmailQueueWorker) veridianRetenueIllisibleGate(workspace *domain.Workspace, entry *domain.EmailQueueEntry) bool {
	h := retenueReaders.Load()
	if h == nil || !veridianRetenueIllisibleOn() || workspace == nil || entry == nil ||
		entry.SourceType != domain.EmailQueueSourceAutomation || entry.SourceID == "" || entry.ContactEmail == "" {
		return true
	}
	now := time.Now().UTC()
	snap, err := veridianRetenueReadSpace(w.ctx, h.r, workspace.ID, now)
	if err != nil {
		w.logger.WithFields(map[string]interface{}{"workspace_id": workspace.ID, "entry_id": entry.ID, "error": err.Error()}).
			Warn("Retenue boîte illisible : lecture de l'espace en échec, la relance part comme avant")
		return true
	}
	if len(snap.awaiting) == 0 {
		return true // aucune boîte n'attend : rien à lire de plus
	}
	if w.automationRepo == nil {
		return true
	}
	automation, err := w.automationRepo.GetByID(w.ctx, workspace.ID, entry.SourceID)
	if err != nil || automation == nil {
		return true // la garde finale traite l'automation absente ou illisible
	}
	profileID, _, found := w.veridianSequenceAnchor(workspace, entry)
	if !found {
		return true // premier mail, broadcast, ou aucun historique : rien à retenir
	}
	box := veridianReplyBoxOf(workspace, profileID)
	if box == nil {
		return true // sans lecture configurée, rien ne change
	}
	since, pending := snap.awaiting[box.ID]
	var syncState *domain.VeridianInboxSync
	if st, ok := snap.syncs[box.ID]; ok {
		syncState = &st
	}
	reading := workspace.VeridianInboxReadingOf(box, syncState, now)
	reason, hold := veridianRetenueHolds(veridianRetenueInput{
		Follow: veridianEntryIsFollowUp(automation, entry), Anchored: true, Pending: pending, Since: since,
		Reading: reading.State, Now: now,
	})
	if !hold {
		return true
	}
	w.logger.WithFields(map[string]interface{}{
		"workspace_id": workspace.ID, "entry_id": entry.ID, "automation_id": entry.SourceID, "reply_box_id": box.ID, "reason": reason,
	}).Info("Relance retenue : boîte des réponses illisible ou en rattrapage")
	w.veridianDeferEntry(workspace, entry, veridianDeferral{
		Reason:  domain.VeridianReasonReplyBoxUnreadable,
		Detail:  reason,
		Profile: profileID,
		Delay:   veridianRetenueRetry,
	}, nil, func() error {
		return w.queueRepo.SetNextRetry(w.ctx, workspace.ID, entry.ID, now.Add(veridianRetenueRetry))
	})
	return false
}

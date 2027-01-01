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
// Quand une personne répond, Mail ne lui écrit plus, parce que Mail lit la boîte. Si le serveur refuse la lecture, la réponse reste
// inconnue et la relance part : 14 personnes relancées du 14/11 au 28/12, 51 relances retenues à la main le 01/01/2027.
//
// Règle : une RELANCE (ni premier contact, ni service, ni écrit à la main) est retenue si la boîte où arrivent les réponses au PREMIER
// mail de cette personne dans cette séquence est illisible depuis plus d'une heure, OU si elle attend encore son rattrapage (des
// réponses reçues pendant la panne n'ont pas encore été lues). Retenir = reporter : aucun essai usé, personne ne change d'étape, et la
// garde passe AVANT le choix de l'expéditeur de repli : pas de changement d'adresse pendant la retenue.
//
// « Illisible » = refus d'authentification constaté (état refused de domain.VeridianInboxReadingOf) depuis plus d'une heure, d'après la
// date du premier refus (veridian_box_refusal.first_refused_at). Une coupure brève, une mesure absente ou une lecture de base en échec ne
// retiennent rien. « Rattrapé » = un cycle de relève de la boîte a examiné toute sa fenêtre, rien de neuf n'y reste, tout le lot est
// acquitté (veridian_imap_poller.go, pollBox).

const (
	veridianRetenueIllisibleEnv = "VERIDIAN_RETENUE_ILLISIBLE"
	// veridianRetenueRefusedAfter : un refus plus court ne retient rien.
	veridianRetenueRefusedAfter = time.Hour
	// veridianRetenueRetry : délai de réexamen d'une relance retenue.
	veridianRetenueRetry = time.Minute
	// veridianRetenueCacheTTL : une lecture de l'espace sert une minute au plus (coût : une lecture par espace, pas par mail).
	veridianRetenueCacheTTL = time.Minute
)

// VeridianReplyBoxCatchUp dit si une boîte attend encore son rattrapage (implémenté par le poller IMAP).
type VeridianReplyBoxCatchUp interface {
	ReplyBoxCatchUpPending(workspaceID, integrationID string) bool
}

type veridianRetenueReaders struct {
	refusals domain.VeridianBoxRefusalReader
	syncs    domain.VeridianInboxSyncReader
	catchUp  VeridianReplyBoxCatchUp
}

type veridianRetenueHolder struct{ r *veridianRetenueReaders }

var retenueReaders atomic.Pointer[veridianRetenueHolder]

// SetVeridianRetenueIllisible branche (ou retire, avec nil) les lectures de la retenue. Sans elles, la garde ne retient rien.
func SetVeridianRetenueIllisible(refusals domain.VeridianBoxRefusalReader, syncs domain.VeridianInboxSyncReader, catchUp VeridianReplyBoxCatchUp) {
	if refusals == nil || syncs == nil {
		retenueReaders.Store(nil)
		return
	}
	retenueReaders.Store(&veridianRetenueHolder{r: &veridianRetenueReaders{refusals: refusals, syncs: syncs, catchUp: catchUp}})
}

// veridianRetenueIllisibleOn : le réglage d'activation. Éteint sauf « on ».
func veridianRetenueIllisibleOn() bool {
	return strings.ToLower(strings.TrimSpace(os.Getenv(veridianRetenueIllisibleEnv))) == "on"
}

// veridianRetenueInput : ce que la garde sait de la relance et de sa boîte de réponses.
type veridianRetenueInput struct {
	Follow         bool       // relance d'une automation (ni premier contact, ni service, ni écrit à la main)
	Anchored       bool       // premier mail retrouvé, avec une boîte de réponses lue
	Reading        string     // état de lecture de la boîte (domain.VeridianInboxReading*)
	RefusedSince   *time.Time // date du premier refus en cours, nil = inconnue
	CatchUpPending bool       // la boîte attend son rattrapage
	Now            time.Time
}

// veridianRetenueHolds décide la retenue. Rend la raison lisible et true si la relance doit attendre. Fonction pure.
func veridianRetenueHolds(in veridianRetenueInput) (string, bool) {
	if !in.Follow || !in.Anchored {
		return "", false
	}
	if in.Reading == domain.VeridianInboxReadingRefused && in.RefusedSince != nil && in.Now.Sub(*in.RefusedSince) > veridianRetenueRefusedAfter {
		return "refus du mot de passe depuis plus d'une heure", true
	}
	if in.CatchUpPending {
		return "rattrapage des réponses en attente", true
	}
	return "", false
}

// veridianReplyBoxOf rend la boîte de réponses liée au profil d'envoi du J0, lisible par Mail. nil si aucune boîte n'est configurée.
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
	refusals map[string]time.Time
}

var retenueCache = struct {
	sync.Mutex
	byWorkspace map[string]veridianRetenueSnapshot
}{byWorkspace: map[string]veridianRetenueSnapshot{}}

// veridianRetenueReadSpace lit (ou reprend du cache) les relèves et les refus de l'espace.
func veridianRetenueReadSpace(ctx context.Context, r *veridianRetenueReaders, workspaceID string, now time.Time) (veridianRetenueSnapshot, error) {
	retenueCache.Lock()
	defer retenueCache.Unlock()
	if snap, ok := retenueCache.byWorkspace[workspaceID]; ok && now.Sub(snap.at) < veridianRetenueCacheTTL {
		return snap, nil
	}
	syncs, err := r.syncs.InboxSyncs(ctx, workspaceID)
	if err != nil {
		return veridianRetenueSnapshot{}, err
	}
	refusals, err := r.refusals.BoxRefusedSince(ctx, workspaceID)
	if err != nil {
		return veridianRetenueSnapshot{}, err
	}
	snap := veridianRetenueSnapshot{at: now, syncs: syncs, refusals: refusals}
	retenueCache.byWorkspace[workspaceID] = snap
	return snap, nil
}

// veridianRetenueIllisibleGate rend false (et reporte la relance) quand elle doit attendre. Placée dans Pre, avant la sélection de
// l'expéditeur : aucun essai n'est usé et aucun expéditeur de repli n'est choisi pendant la retenue. Toute lecture en échec laisse partir.
func (w *EmailQueueWorker) veridianRetenueIllisibleGate(workspace *domain.Workspace, entry *domain.EmailQueueEntry) bool {
	h := retenueReaders.Load()
	if h == nil || !veridianRetenueIllisibleOn() || workspace == nil || entry == nil ||
		entry.SourceType != domain.EmailQueueSourceAutomation || entry.SourceID == "" || entry.ContactEmail == "" || w.automationRepo == nil {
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
	now := time.Now().UTC()
	snap, err := veridianRetenueReadSpace(w.ctx, h.r, workspace.ID, now)
	if err != nil {
		w.logger.WithFields(map[string]interface{}{"workspace_id": workspace.ID, "entry_id": entry.ID, "error": err.Error()}).
			Warn("Retenue boîte illisible : lecture de l'espace en échec, la relance part comme avant")
		return true
	}
	var syncState *domain.VeridianInboxSync
	if st, ok := snap.syncs[box.ID]; ok {
		syncState = &st
	}
	var since *time.Time
	if t, ok := snap.refusals[box.ID]; ok {
		since = &t
	}
	catchUp := h.r.catchUp != nil && h.r.catchUp.ReplyBoxCatchUpPending(workspace.ID, box.ID)
	reading := workspace.VeridianInboxReadingOf(box, syncState, now)
	reason, hold := veridianRetenueHolds(veridianRetenueInput{
		Follow: veridianEntryIsFollowUp(automation, entry), Anchored: true, Reading: reading.State,
		RefusedSince: since, CatchUpPending: catchUp, Now: now,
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

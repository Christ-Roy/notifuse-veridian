package domain

import (
	"strings"
	"sync"
	"time"
)

// Les réponses aux mails d'un profil arrivent-elles jusqu'à Mail ? (02/01/2027, contrat avec le Hub : il ne laisse lancer que sur « read ».)
// On répond à l'EXPÉDITEUR : c'est son adresse qui compte. Aucune réponse lue = des relances à des gens qui ont déjà répondu. Fiche 134.
const (
	VeridianRepliesRead     = "read"     // boîte lue récemment, ou adresse que Mail reçoit lui-même
	VeridianRepliesChecking = "checking" // boîte reliée, pas encore (ou plus récemment) relue : on attend la prochaine relève
	VeridianRepliesFailing  = "failing"  // mot de passe refusé, ou boîte injoignable depuis veridianInboxFailingAfter
	VeridianRepliesNone     = "none"     // aucune lecture reliée
)

var (
	veridianReceivedMu      sync.RWMutex
	veridianReceivedDomains = map[string]bool{}
)

// SetVeridianReceivedDomains pose les domaines dont Mail reçoit lui-même le courrier (VERIDIAN_MX_DOMAINS, « domaine » ou « domaine=espace »),
// au câblage du récepteur. Vide : aucun.
func SetVeridianReceivedDomains(domains []string) {
	set := map[string]bool{}
	for _, d := range domains {
		d, _, _ = strings.Cut(d, "=")
		if d = strings.ToLower(strings.TrimSpace(d)); d != "" {
			set[d] = true
		}
	}
	veridianReceivedMu.Lock()
	defer veridianReceivedMu.Unlock()
	veridianReceivedDomains = set
}

func veridianReceivesItself(address string) bool {
	_, d, ok := strings.Cut(strings.ToLower(strings.TrimSpace(address)), "@")
	veridianReceivedMu.RLock()
	defer veridianReceivedMu.RUnlock()
	return ok && veridianReceivedDomains[d]
}

// VeridianProfileSender : l'adresse d'où part le profil, celle par défaut, sinon la première.
func (e *EmailProvider) VeridianProfileSender() string {
	if e == nil || len(e.Senders) == 0 {
		return ""
	}
	for _, s := range e.Senders {
		if s.IsDefault {
			return strings.ToLower(strings.TrimSpace(s.Email))
		}
	}
	return strings.ToLower(strings.TrimSpace(e.Senders[0].Email))
}

// VeridianProfileReplies dit si les réponses du profil sont lues, et la dernière lecture réussie de sa boîte (nil quand Mail reçoit lui-même).
// Dans l'ordre : une adresse que Mail reçoit, la boîte liée au profil, une boîte de l'espace à la même adresse. Dans le doute, jamais « read ».
func VeridianProfileReplies(provider *EmailProvider, linked *VeridianOverviewInbox, global []VeridianOverviewInbox, now time.Time) (string, *time.Time) {
	sender := provider.VeridianProfileSender()
	if veridianReceivesItself(sender) || provider.VeridianIsHubGmailProfile() && VeridianReplyDomain() != "" {
		return VeridianRepliesRead, nil
	}
	box := linked
	for i := range global {
		if box == nil && sender != "" && strings.EqualFold(strings.TrimSpace(global[i].Address), sender) {
			box = &global[i]
		}
	}
	if box == nil {
		return VeridianRepliesNone, nil
	}
	if box.Reading == nil {
		return VeridianRepliesChecking, nil
	}
	last := box.Reading.LastOKAt
	switch box.Reading.State {
	case VeridianInboxReadingRefused, VeridianInboxReadingFailing:
		return VeridianRepliesFailing, last
	case VeridianInboxReadingOK:
		// Sans erreur mais sans relève récente : la relève ne tourne plus (ou pas encore). Ce n'est pas une boîte lue.
		if last != nil && now.Sub(*last) < veridianInboxFailingAfter {
			return VeridianRepliesRead, last
		}
	}
	return VeridianRepliesChecking, last
}

// VeridianRepliesOf : le même état que la vue des profils (VeridianProfileReplies), pour un seul profil et sans la construire. syncs : la dernière
// relève de chaque boîte (VeridianInboxSyncReader).
func (w *Workspace) VeridianRepliesOf(profileID string, syncs map[string]VeridianInboxSync, now time.Time) string {
	profile := w.GetIntegrationByID(profileID)
	if profile == nil {
		return VeridianRepliesNone
	}
	liees := map[string]bool{}
	for _, in := range w.Integrations {
		if in.Type == IntegrationTypeEmail {
			liees[in.EmailProvider.VeridianReturnIMAPIntegrationID] = true
		}
	}
	var liee *VeridianOverviewInbox
	var libres []VeridianOverviewInbox
	for i := range w.Integrations {
		in := &w.Integrations[i]
		if in.Type != IntegrationTypeIMAP || in.IMAPSettings == nil {
			continue
		}
		var releve *VeridianInboxSync
		if s, ok := syncs[in.ID]; ok {
			releve = &s
		}
		boite := VeridianOverviewInbox{IntegrationID: in.ID, Address: in.IMAPSettings.Username, Reading: w.VeridianInboxReadingOf(in, releve, now)}
		if in.ID == profile.EmailProvider.VeridianReturnIMAPIntegrationID {
			liee = &boite
		} else if !liees[in.ID] {
			libres = append(libres, boite)
		}
	}
	etat, _ := VeridianProfileReplies(&profile.EmailProvider, liee, libres, now)
	return etat
}

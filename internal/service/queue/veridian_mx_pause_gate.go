package queue

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Pause d'un hébergeur destinataire, par ses MX (24/12/2026, fiche 116).
//
// Cas : l'hébergeur espagnol de mx.serviciodecorreo.es et mx.buzondecorreo.com ne répondait plus à l'IP du relais
// d'un espace client (13 mails bloqués jusqu'à 3 jours dans la file du relais), alors qu'il répondait à nos autres machines.
// Continuer d'envoyer remplit la file du relais et finit en rebonds. La pause REPORTE l'envoi commercial (séquence,
// campagne) vers un destinataire dont un MX finit par un suffixe en pause : rien n'est supprimé, aucun contact ne
// sort de sa séquence, l'envoi repart seul quand la pause est levée. Le transactionnel n'est jamais retenu.
//
// Évaluée dans la porte du relais (veridian_relay_blocklist_gate.go) : c'est notre relais qui est refusé.

// VeridianMXPauseChecker dit si l'hébergeur d'un domaine destinataire est en pause dans l'espace : le suffixe en
// pause et le MX qui l'a déclenché, ou "" si rien n'est en pause. Une lecture en échec rend une erreur.
type VeridianMXPauseChecker interface {
	PausedMX(ctx context.Context, workspaceID, recipientDomain string) (suffix, mx string, err error)
}

type mxPauseHolder struct{ c VeridianMXPauseChecker }

var mxPauseChecker atomic.Pointer[mxPauseHolder]

// SetVeridianMXPauseChecker branche (ou retire, avec nil) la pause par MX.
func SetVeridianMXPauseChecker(c VeridianMXPauseChecker) {
	if c == nil {
		mxPauseChecker.Store(nil)
		return
	}
	mxPauseChecker.Store(&mxPauseHolder{c: c})
}

const (
	veridianMXPauseRetry      = time.Hour        // une pause se relit toutes les heures
	veridianMXPauseErrorRetry = 5 * time.Minute // lecture en échec : rien ne part, nouvel essai
)

// veridianMXPauseVerdict : (verdict, true) si l'envoi doit attendre ; (_, false) sinon.
func (w *EmailQueueWorker) veridianMXPauseVerdict(workspace *domain.Workspace, entry *domain.EmailQueueEntry) (veridianGateVerdict, bool) {
	h := mxPauseChecker.Load()
	if h == nil || h.c == nil || workspace == nil || entry == nil {
		return veridianGateVerdict{}, false
	}
	email := strings.ToLower(strings.TrimSpace(entry.ContactEmail))
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return veridianGateVerdict{}, false
	}
	ctx := w.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	suffix, mx, err := h.c.PausedMX(ctx, workspace.ID, email[at+1:])
	if err != nil {
		return veridianGateVerdict{Gate: domain.VeridianGateRelay, Verdict: domain.VeridianVerdictBlock,
			Value: email[at+1:], Limit: "mx_pause", Delay: veridianMXPauseErrorRetry,
			Reason: domain.VeridianReasonMXPaused, Detail: veridianTrim("pause MX illisible : "+err.Error(), 120)}, true
	}
	if suffix == "" {
		return veridianGateVerdict{}, false
	}
	return veridianGateVerdict{Gate: domain.VeridianGateRelay, Verdict: domain.VeridianVerdictBlock,
		Value: mx, Limit: suffix, Delay: veridianMXPauseRetry,
		Reason: domain.VeridianReasonMXPaused, Detail: veridianTrim("hébergeur en pause : "+mx+" (suffixe "+suffix+")", 120)}, true
}

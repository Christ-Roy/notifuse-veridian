package queue

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Espace suspendu (fiche 138, 02/01/2027) : rien ne part, ni séquence, ni campagne, ni mail de service. Les routes d'envoi le refusaient déjà ;
// ce qui était en file ou déjà lancé passe aussi par ici. La file attend : aucune entrée perdue, aucun essai usé, reprise en moins de deux
// minutes. État illisible : on attend aussi.

// VeridianSuspensionReader dit si l'espace est suspendu (module internal/veridian/suspension).
type VeridianSuspensionReader interface {
	Suspended(ctx context.Context, workspaceID string) (bool, error)
}

type suspensionHolder struct{ r VeridianSuspensionReader }

var suspensionReader atomic.Pointer[suspensionHolder]

// SetVeridianSuspensionReader branche (ou retire, avec nil) le lecteur.
func SetVeridianSuspensionReader(r VeridianSuspensionReader) {
	if r == nil {
		suspensionReader.Store(nil)
		return
	}
	suspensionReader.Store(&suspensionHolder{r: r})
}

const veridianSuspensionRetry = 90 * time.Second

func (w *EmailQueueWorker) veridianSuspensionGate(workspace *domain.Workspace, entry *domain.EmailQueueEntry) bool {
	h := suspensionReader.Load()
	if h == nil || workspace == nil || entry == nil {
		return true
	}
	ctx := w.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	suspendu, err := h.r.Suspended(ctx, workspace.ID)
	if err == nil && !suspendu {
		return true
	}
	raison, detail := domain.VeridianReasonWorkspaceSuspended, ""
	if err != nil {
		raison, detail = domain.VeridianReasonGuardRetry, "suspension illisible : "+err.Error()
	}
	w.veridianDeferEntry(workspace, entry, veridianDeferral{Reason: raison, Detail: detail, Profile: entry.IntegrationID, Delay: veridianSuspensionRetry}, nil, func() error {
		return w.queueRepo.SetNextRetry(ctx, workspace.ID, entry.ID, time.Now().Add(veridianSuspensionRetry))
	})
	return false
}

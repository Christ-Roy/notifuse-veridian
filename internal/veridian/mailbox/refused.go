package mailbox

import (
	"context"
	"sync/atomic"

	"github.com/Notifuse/notifuse/internal/domain"
)

// RefusedHandler est appelé quand un serveur refuse l'identifiant d'une boîte, une fois le refus écrit. Il tourne dans le budget de la relève.
type RefusedHandler func(ctx context.Context, workspaceID, integrationID string)

var refusedHandler atomic.Pointer[RefusedHandler]

// SetRefusedHandler branche (ou retire, avec nil) ce qui répare une lecture refusée (module boxpassword, fiche 123).
func SetRefusedHandler(h RefusedHandler) {
	if h == nil {
		refusedHandler.Store(nil)
		return
	}
	refusedHandler.Store(&h)
}

func repairRefused(ctx context.Context, workspaceID, integrationID string) {
	if h := refusedHandler.Load(); h != nil {
		(*h)(ctx, workspaceID, integrationID)
	}
}

// BoxRefused écrit le refus constaté par la relève des rebonds et des réponses, sans présenter le mot de passe une seconde fois, puis lance la
// réparation. Le repère de lecture et la date de dernière lecture ne bougent pas.
func (s *Syncer) BoxRefused(ctx context.Context, ws *domain.Workspace, integ *domain.Integration, answer string) {
	if ws == nil || integ == nil || integ.IMAPSettings == nil {
		return
	}
	log := s.log.WithFields(map[string]interface{}{"workspace_id": ws.ID, "integration_id": integ.ID})
	folder := integ.IMAPSettings.GetFolder()
	var lastUID, validity uint32
	state, err := s.store.GetSync(ctx, ws.ID, integ.ID, folder)
	if err != nil {
		log.WithField("error", err.Error()).Warn("Mailbox: read sync state failed") // sans repère lu, l'écrire ferait tout relire
	} else {
		if state != nil {
			lastUID, validity = state.LastUID, state.UIDValidity
		}
		if err := s.store.SaveSync(context.WithoutCancel(ctx), ws.ID, integ.ID, folder, validity, lastUID, "", false, answer, 0); err != nil {
			log.WithField("error", err.Error()).Warn("Mailbox: save sync state failed")
		}
	}
	log.WithField("error", answer).Warn("Mailbox: sync failed")
	repairRefused(ctx, ws.ID, integ.ID)
}

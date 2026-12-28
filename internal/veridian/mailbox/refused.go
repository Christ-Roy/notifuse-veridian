package mailbox

import (
	"context"
	"sync/atomic"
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

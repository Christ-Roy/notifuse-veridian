package queue

import (
	"os"
	"strings"
	"sync"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Veridian — tourniquet de classe au dépilage (02/12/2026). Après le lot de VeridianSelectFairBatch, l'ordre
// d'envoi alterne les clés destinataires (classe, et éditeur pour les passerelles) à l'intérieur de chaque palier.
// Le dernier envoi de chaque espace est mémorisé d'un lot à l'autre : l'alternance tient aux frontières de lot.
// La clé d'une passerelle est « security_gateway/<éditeur> » ; les débits et plafonds restent ceux de la classe.
// Coupe-circuit : VERIDIAN_CLASS_ROTATION=off.

const veridianClassRotationWindow = 8

var veridianLastRotationKey sync.Map // workspaceID -> clé du dernier envoi (string)

func veridianClassRotationDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("VERIDIAN_CLASS_ROTATION"))) {
	case "off", "0", "false", "no":
		return true
	}
	return false
}

// veridianRecipientKey : clé d'alternance d'un destinataire (classe, ou classe/éditeur pour une passerelle).
func (w *EmailQueueWorker) veridianRecipientKey(entry *domain.EmailQueueEntry) string {
	class := w.veridianClassifyRecipient(entry)
	if class != domain.ProviderClassSecurityGateway || entry.Payload.VeridianProviderClass != "" || w.providerMXClassifier == nil {
		return class
	}
	_, editor := w.providerMXClassifier.ClassifyEmailEditor(w.ctx, entry.ContactEmail)
	if editor == "" {
		return class
	}
	return class + "/" + editor
}

// veridianRotateEntries réordonne le lot du dépilage (no-op si coupé ou lot trivial).
func (w *EmailQueueWorker) veridianRotateEntries(workspaceID string, entries []*domain.EmailQueueEntry) []*domain.EmailQueueEntry {
	if veridianClassRotationDisabled() || len(entries) < 2 {
		return entries
	}
	keys := make(map[*domain.EmailQueueEntry]string, len(entries))
	for _, e := range entries {
		keys[e] = w.veridianRecipientKey(e)
	}
	last := ""
	if v, ok := veridianLastRotationKey.Load(workspaceID); ok {
		last = v.(string)
	}
	out := domain.VeridianRotateByKey(entries, last, func(e *domain.EmailQueueEntry) string { return keys[e] }, veridianClassRotationWindow)
	if len(out) > 0 {
		veridianLastRotationKey.Store(workspaceID, keys[out[len(out)-1]])
	}
	return out
}

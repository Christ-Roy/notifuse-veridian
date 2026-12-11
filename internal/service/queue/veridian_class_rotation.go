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

var veridianLastRotationKey sync.Map // workspaceID -> clé du dernier envoi RÉELLEMENT PARTI (string)

// 11/12/2026 : la mémoire suit les envois partis, plus la fin du lot. Avant, la clé mémorisée était celle de la
// dernière entrée du lot réordonné, souvent une entrée bridée et replanifiée : trois envois de suite vers le même
// éditeur de passerelle le 03/12 (robertbrunon, 10:54-12:22). Le lot courant garde la clé de chacune de ses entrées
// (le worker traite un lot par espace, en séquence) ; l'envoi réussi (veridianObserveSent) la relit et la mémorise,
// globalement et par classe.
var (
	veridianBatchKeys       sync.Map // workspaceID -> map[entryID]clé (lot en cours)
	veridianLastSentByClass sync.Map // workspaceID -> *veridianClassMemory
)

type veridianClassMemory struct {
	mu   sync.Mutex
	last map[string]string // classe -> clé du dernier envoi parti de cette classe
}

func veridianClassOfKey(key string) string {
	if i := strings.IndexByte(key, '/'); i >= 0 {
		return key[:i]
	}
	return key
}

func veridianClassMemoryOf(workspaceID string) *veridianClassMemory {
	v, _ := veridianLastSentByClass.LoadOrStore(workspaceID, &veridianClassMemory{last: map[string]string{}})
	return v.(*veridianClassMemory)
}

// veridianRememberSent mémorise la clé d'un envoi réellement parti (appelé à l'envoi réussi). Entrée hors du lot
// courant (clé inconnue) : rien.
func veridianRememberSent(workspaceID, entryID string) {
	v, ok := veridianBatchKeys.Load(workspaceID)
	if !ok {
		return
	}
	key, ok := v.(map[string]string)[entryID]
	if !ok || key == "" {
		return
	}
	veridianLastRotationKey.Store(workspaceID, key)
	m := veridianClassMemoryOf(workspaceID)
	m.mu.Lock()
	m.last[veridianClassOfKey(key)] = key
	m.mu.Unlock()
}

// veridianEditorOfEntry : éditeur de passerelle d'une entrée du lot courant (« security_gateway/<éditeur> »), vide sinon.
// Porté par la trace de décision pour mesurer l'alternance côté serveur.
func veridianEditorOfEntry(workspaceID, entryID string) string {
	v, ok := veridianBatchKeys.Load(workspaceID)
	if !ok {
		return ""
	}
	key := v.(map[string]string)[entryID]
	if i := strings.IndexByte(key, '/'); i >= 0 && key[:i] == domain.ProviderClassSecurityGateway {
		return key[i+1:]
	}
	return ""
}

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
	return veridianOrderBatch(workspaceID, entries, keys)
}

// veridianOrderBatch : ordre d'envoi d'un lot dont les clés sont connues (chemin de prod, testable sans worker).
// Mémorise les clés du lot pour veridianRememberSent, puis alterne les clés (tourniquet) et écarte, en tête de chaque
// classe, la clé de son dernier envoi parti.
func veridianOrderBatch(workspaceID string, entries []*domain.EmailQueueEntry, keys map[*domain.EmailQueueEntry]string) []*domain.EmailQueueEntry {
	byID := make(map[string]string, len(entries))
	for _, e := range entries {
		byID[e.ID] = keys[e]
	}
	veridianBatchKeys.Store(workspaceID, byID)
	last := ""
	if v, ok := veridianLastRotationKey.Load(workspaceID); ok {
		last = v.(string)
	}
	keyOf := func(e *domain.EmailQueueEntry) string { return keys[e] }
	out := domain.VeridianRotateByKey(entries, last, keyOf, veridianClassRotationWindow)
	m := veridianClassMemoryOf(workspaceID)
	m.mu.Lock()
	lastByClass := make(map[string]string, len(m.last))
	for c, k := range m.last {
		lastByClass[c] = k
	}
	m.mu.Unlock()
	return domain.VeridianPreferOtherKeyPerClass(out, keyOf, func(e *domain.EmailQueueEntry) string { return veridianClassOfKey(keys[e]) }, lastByClass)
}

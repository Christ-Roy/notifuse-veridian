package queue

import (
	"context"
	"strings"
	"sync/atomic"
)

// Adresse morte ou plaignante, dans TOUT l'espace, juste avant l'envoi (24/12/2026).
//
// La garde finale ne lisait que le statut du contact dans la liste de l'envoi. Or un rebond dur n'est
// reporté que sur la ligne de liste du message rebondi (déclencheur de message_history), et une
// séquence sans liste passait sans contrôle. Relevé en décembre : 9 relances parties vers des adresses
// déjà en rebond dur (animalsd, greenbeamcraft, guilhemjacquet, nkierikillian). Le lecteur branché ici
// (internal/veridian/suppression) dit si l'adresse a un rebond dur ou une plainte connus dans l'espace,
// toutes listes et tous envois confondus.

// VeridianSuppressionChecker dit pourquoi une adresse ne doit plus recevoir de mail commercial
// (« bounced », « complained »), ou "" si rien ne s'y oppose.
type VeridianSuppressionChecker interface {
	Suppressed(ctx context.Context, workspaceID, email string) (string, error)
}

type suppressionHolder struct{ c VeridianSuppressionChecker }

var suppressionChecker atomic.Pointer[suppressionHolder]

// SetVeridianSuppressionChecker branche (ou retire, avec nil) le lecteur d'adresses mortes.
func SetVeridianSuppressionChecker(c VeridianSuppressionChecker) {
	if c == nil {
		suppressionChecker.Store(nil)
		return
	}
	suppressionChecker.Store(&suppressionHolder{c: c})
}

// veridianAddressSuppressed rend la raison de discard (« contact_bounced »…), "" si l'envoi peut
// partir. Sans lecteur branché : "" (comportement d'avant). Une erreur de lecture remonte :
// l'appelant réessaie plus tard, il n'envoie pas à l'aveugle vers une adresse peut-être morte.
func (w *EmailQueueWorker) veridianAddressSuppressed(workspaceID, email string) (string, error) {
	h := suppressionChecker.Load()
	if h == nil || h.c == nil {
		return "", nil
	}
	reason, err := h.c.Suppressed(w.ctx, workspaceID, strings.ToLower(strings.TrimSpace(email)))
	if err != nil || reason == "" {
		return "", err
	}
	return "contact_" + reason, nil
}

// veridianBlockReason nomme le blocage d'une personne qui a répondu ou qui est opposée. Le prédicat Bloque inclut
// l'opposition : le motif journalisé doit alors dire « contact_opposed », pas « contact_replied ». Une lecture en échec
// garde « contact_replied » (même effet : aucun envoi).
func (w *EmailQueueWorker) veridianBlockReason(workspaceID, email string) string {
	if reason, err := w.veridianAddressSuppressed(workspaceID, email); err == nil && reason == "contact_opposed" {
		return reason
	}
	return "contact_replied"
}

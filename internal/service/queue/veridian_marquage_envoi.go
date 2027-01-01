package queue

import (
	"context"
	"time"

	"github.com/Notifuse/notifuse/pkg/logger"
)

// Marquage après envoi. Le mail est parti : la ligne doit passer à « envoyé ». Sans cela, la reprise d'une ligne restée
// « processing » (deux minutes) la renverrait : un second mail. Ce marquage tient donc même si l'arrêt annule le contexte du
// worker (contexte détaché), et il essaie plusieurs fois avant de renoncer. Budget total au pire :
// veridianMarqueEssais × veridianMarqueDelaiEssai + attentes doublées (5 × 5 s + 1 + 2 + 4 + 8 s = 40 s), sous les deux
// minutes de la reprise. Les variables ne changent qu'en test.
var (
	veridianMarqueEssais     = 5
	veridianMarqueDelaiEssai = 5 * time.Second
	veridianMarqueAttente    = time.Second // doublée à chaque essai
)

// marqueurEnvoi : ce que le marquage demande à la file (EmailQueueRepository.MarkAsSent).
type marqueurEnvoi interface {
	MarkAsSent(ctx context.Context, workspaceID string, id string) error
}

// veridianMarquerEnvoye marque la ligne envoyée. Rend nil au premier succès. Si tout échoue : journal en erreur avec le champ
// marquage_apres_envoi=echec (une alerte peut le lire) et l'erreur rendue.
func veridianMarquerEnvoye(ctx context.Context, file marqueurEnvoi, workspaceID, entryID string, journal logger.Logger) error {
	detache := context.WithoutCancel(ctx)
	attente := veridianMarqueAttente
	var err error
	for essai := 1; essai <= veridianMarqueEssais; essai++ {
		c, annule := context.WithTimeout(detache, veridianMarqueDelaiEssai)
		err = file.MarkAsSent(c, workspaceID, entryID)
		annule()
		if err == nil {
			return nil
		}
		if essai < veridianMarqueEssais {
			time.Sleep(attente)
			attente *= 2
		}
	}
	journal.WithFields(map[string]interface{}{
		"entry_id":             entryID,
		"workspace_id":         workspaceID,
		"marquage_apres_envoi": "echec",
		"essais":               veridianMarqueEssais,
		"error":                err.Error(),
	}).Error("mail envoyé mais ligne non marquée envoyée : la reprise risque de le renvoyer")
	return err
}

package veridian

import "github.com/Notifuse/notifuse/internal/veridian/prospect/prospectsql"

// V103 (28/12/2026, fiche 105) : une publicité adressée au Gmail personnel d'un client n'est pas une réponse de prospect. La règle est
// corrigée à l'ingestion ; ceci recalcule les lignes déjà rangées. Rien n'est supprimé, la ligne passe « hors prospection ».
func init() {
	Register(Spec{Number: 103, Lot: "Prosp", Name: "publicites_hors_prospection", Workspace: prospectsql.Publicites})
}

package veridian

import "github.com/Notifuse/notifuse/internal/veridian/prospect/prospectsql"

// V96 (02/12/2026, fiche 105) : la règle ne retient que les envois commerciaux (campagne, automation) et les identités
// de profils commerciaux. Ce reclassement recalcule tous les entrants, dans les deux sens : un fournisseur ou une
// logistique classés « réponse à une campagne » sortent. Expand seulement (aucune colonne touchée, valeurs recalculées).
func init() {
	Register(Spec{Number: 96, Lot: "Prosp", Name: "reclassement_prospect", Workspace: prospectsql.Reclassement})
}

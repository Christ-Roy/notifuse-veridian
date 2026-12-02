package veridian

import "github.com/Notifuse/notifuse/internal/veridian/prospect/prospectsql"

// V94 (02/12/2026, fiche 105, v94) : la règle s'élargit (espaces insécables, identités de campagne tous espaces). Ce
// rattrapage recrée les fonctions et promeut en prospect les entrants qui le sont désormais. Il ne rétrograde jamais.
func init() {
	Register(Spec{Number: 94, Lot: "Prosp", Name: "rattrapage_prospect", Workspace: prospectsql.Rattrapage})
}

package veridian

import "github.com/Notifuse/notifuse/internal/veridian/prospect/prospectsql"

// V93 (02/12/2026, fiche 105) : entrant de prospect. Une colonne nullable, deux fonctions, un index, et le rattrapage
// de l'historique entrant par la règle unique (prospectsql.RuleSQL). Expand seulement : l'ancien binaire ignore la
// colonne ; une ligne NULL reste visible, jamais cachée.
func init() {
	Register(Spec{Number: 93, Lot: "Prosp", Name: "entrants_prospect", Workspace: prospectsql.Statements})
}

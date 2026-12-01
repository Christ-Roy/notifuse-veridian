package veridian

import "github.com/Notifuse/notifuse/internal/veridian/classifieur/classifsql"

// V92 (01/12/2026, fiche 104) : intérêt d'une réponse (classifieur veridian v1). Cinq colonnes et deux index sur
// veridian_mail_message. Expand seulement : rien n'est réécrit, l'ancien binaire ignore les colonnes neuves.
func init() {
	Register(Spec{Number: 92, Lot: "Classif", Name: "interet_reponses", Workspace: classifsql.Statements})
}

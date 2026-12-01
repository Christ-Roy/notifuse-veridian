package veridian

import "github.com/Notifuse/notifuse/internal/veridian/mailbox/draftsql"

// V91 (01/12/2026, fiche 84, brouillons IA) : origine des brouillons (humain ou IA, avec le message reçu auquel ils
// répondent) et consignes de rédaction par boîte, avec repli sur l'espace. Expand seulement : deux tables neuves.
func init() {
	Register(Spec{Number: 91, Lot: "DraftIA", Name: "brouillons_ia", Workspace: draftsql.AIStatements})
}

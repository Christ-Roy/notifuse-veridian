package veridian

import "github.com/Notifuse/notifuse/internal/veridian/mailbox/archivesql"

// V90 (01/12/2026, fiche 84) : dossiers Archive et Junk de la boîte IMAP. Une colonne neuve sur veridian_mail_box_flag
// (drapeau indésirable par boîte). Expand seulement.
func init() {
	Register(Spec{Number: 90, Lot: "Archive", Name: "archive_junk", Workspace: archivesql.Statements})
}

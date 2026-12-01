package veridian

import "github.com/Notifuse/notifuse/internal/veridian/mailbox/draftsql"

// V89 (01/12/2026, fiche 84) : le dossier « Drafts » de la boîte IMAP (SPECIAL-USE \Drafts). Apple Mail, iOS, Thunderbird et
// Outlook y rangent le brouillon en cours ; sans ce dossier ils visent la racine et le serveur répond « dossier inconnu ».
// Expand seulement : deux tables neuves (compteur d'UID par boîte, brouillons) ; aucune table existante n'est touchée.
func init() {
	Register(Spec{Number: 89, Lot: "Drafts", Name: "brouillons_boite", Workspace: draftsql.Statements})
}

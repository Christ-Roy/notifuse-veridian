package veridian

import "github.com/Notifuse/notifuse/internal/veridian/classement"

// V95 (02/12/2026, fiche 106) : la classe du fournisseur destinataire se pose à l'écriture d'un contact (trigger), et le
// worker MX complète les domaines d'entreprise. Expand seulement : tables et index IF NOT EXISTS, fonctions et trigger
// CREATE OR REPLACE, rattrapage UPDATE idempotent (aucun DROP, aucun NOT NULL).
func init() {
	Register(Spec{Number: 95, Lot: "Classe", Name: "classe_fournisseur", Workspace: append(classement.Schema(), classement.Rattrapage()...)})
}

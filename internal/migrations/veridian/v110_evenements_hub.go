package veridian

import "github.com/Notifuse/notifuse/internal/veridian/evenementshub"

// V110 (01/01/2027, fiche 129) : origine dans message.received, message.classified (éteint par défaut), rejeu administratif.
// Additive : une colonne (verdict d'expéditeur du port 25), un index partiel, des fonctions et deux déclencheurs. Remplace la
// fonction du déclencheur message.received (V77, V85) : même filtrage, charge utile partagée avec le rejeu.
func init() {
	Register(Spec{Number: 110, Lot: "EvHub", Name: "evenements_hub", Workspace: evenementshub.Statements})
}

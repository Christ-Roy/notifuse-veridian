// Package archivesql porte le SQL des dossiers Archive et Junk de la boîte IMAP (fiche 84). Paquet feuille, comme draftsql.
//
// Archive n'a pas de colonne : « archivé » = « traité » (handled_at, la même vérité que la console). Junk = drapeau
// par boîte, comme hidden (veridian_mail_box_flag) : un indésirable marqué par le client ne touche pas l'état partagé.
package archivesql

// Statements : une colonne neuve, nullable de fait (DEFAULT FALSE), aucune réécriture. Expand seulement.
var Statements = []string{
	`ALTER TABLE veridian_mail_box_flag ADD COLUMN IF NOT EXISTS junk BOOLEAN NOT NULL DEFAULT FALSE`,
}

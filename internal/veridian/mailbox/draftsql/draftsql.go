// Package draftsql porte le SQL du dossier « Drafts » de la boîte (fiche 84). Paquet feuille : la migration V89 l'importe
// sans tirer le paquet mailbox, comme dedupsql.
//
// Un brouillon n'est pas un message de la boîte unifiée : il vit à part, pour que rien d'un brouillon ne se confonde avec un
// envoi ou une réponse. Le corps brut est chiffré comme raw_eml (clé du workspace). Le numéro (uid) ne se réattribue jamais :
// veridian_mail_draft_box porte le prochain numéro, il ne redescend pas quand le dernier brouillon part.
package draftsql

// Statements : tables neuves seulement (Expand), sans rien toucher de l'existant.
var Statements = []string{
	`CREATE TABLE IF NOT EXISTS veridian_mail_draft_box (
		profile_id TEXT PRIMARY KEY,
		next_uid   BIGINT NOT NULL CHECK (next_uid > 0)
	)`,
	`CREATE TABLE IF NOT EXISTS veridian_mail_draft (
		profile_id  TEXT NOT NULL,
		uid         BIGINT NOT NULL CHECK (uid > 0),
		raw_eml     TEXT NOT NULL,
		size_bytes  BIGINT NOT NULL CHECK (size_bytes >= 0),
		flags       TEXT[] NOT NULL DEFAULT '{}',
		internal_at TIMESTAMPTZ NOT NULL,
		created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		PRIMARY KEY (profile_id, uid)
	)`,
}

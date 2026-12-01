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

// AIStatements : brouillons de réponse préparés par l'IA du client (fiche 84, Brique 1) et consignes de rédaction par boîte
// (Brique 2). V91, Expand seulement.
//
// Colonnes ajoutées à veridian_mail_draft : l'origine (humain, ia) et le message reçu auquel le brouillon répond. Un brouillon
// déposé par IMAP garde les valeurs par défaut (humain, aucun message). Effacer le brouillon efface tout : pas de table à part.
// veridian_mail_draft_rules : consignes de rédaction. profile_id vide : réglages de l'espace ; une ligne par boîte : sa propre
// version, qui remplace celle de l'espace en entier (pas de fusion champ à champ, lisible d'un coup d'oeil).
var AIStatements = []string{
	`ALTER TABLE veridian_mail_draft ADD COLUMN IF NOT EXISTS origin TEXT NOT NULL DEFAULT 'humain'`,
	`ALTER TABLE veridian_mail_draft ADD COLUMN IF NOT EXISTS source_message_id TEXT NOT NULL DEFAULT ''`,
	`CREATE INDEX IF NOT EXISTS veridian_mail_draft_source ON veridian_mail_draft (source_message_id)
		WHERE source_message_id <> ''`,
	`CREATE TABLE IF NOT EXISTS veridian_mail_draft_rules (
		profile_id              TEXT PRIMARY KEY,
		ton                     TEXT NOT NULL DEFAULT 'vous' CHECK (ton IN ('vous', 'tu')),
		longueur                TEXT NOT NULL DEFAULT 'moyen' CHECK (longueur IN ('court', 'moyen', 'long')),
		offre                   TEXT NOT NULL DEFAULT '' CHECK (char_length(offre) <= 500),
		signature               TEXT NOT NULL DEFAULT '' CHECK (char_length(signature) <= 1000),
		tiret_cadratin_interdit BOOLEAN NOT NULL DEFAULT TRUE,
		phrases_interdites      TEXT[] NOT NULL DEFAULT '{}',
		cas                     TEXT[] NOT NULL DEFAULT '{toutes}',
		consignes               TEXT NOT NULL DEFAULT '' CHECK (char_length(consignes) <= 4000),
		updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		updated_by              TEXT NOT NULL DEFAULT ''
	)`,
}
